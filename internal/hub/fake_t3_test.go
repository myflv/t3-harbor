package hub

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain lets the hub test binary double as a fake t3 CLI when it is copied
// to a file named "t3" (see fakeT3Binary in agent_test.go). This keeps the
// agent integration test hermetic: the agent launches a real subprocess, runs
// real `t3 pair` / `t3 auth session ...` parsing and real HTTP bridging, but
// nothing touches the network outside the test.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "t3" || os.Getenv("T3HARBOR_FAKE_T3") == "1" {
		fakeT3Main(os.Args[1:])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeT3Client struct {
	Label      string `json:"label"`
	IPAddress  string `json:"ipAddress,omitempty"`
	UserAgent  string `json:"userAgent,omitempty"`
	DeviceType string `json:"deviceType,omitempty"`
	OS         string `json:"os,omitempty"`
	Browser    string `json:"browser,omitempty"`
}

type fakeT3Session struct {
	SessionID       string       `json:"sessionId"`
	Method          string       `json:"method"`
	Subject         string       `json:"subject,omitempty"`
	Connected       bool         `json:"connected"`
	IssuedAt        string       `json:"issuedAt"`
	ExpiresAt       string       `json:"expiresAt"`
	LastConnectedAt string       `json:"lastConnectedAt,omitempty"`
	Client          fakeT3Client `json:"client"`
}

func parseFakeArgs(args []string) (pos []string, flags map[string]string) {
	flags = map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "--") {
			name := strings.TrimPrefix(a, "--")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				flags[name[:eq]] = name[eq+1:]
				continue
			}
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				flags[name] = args[i+1]
				i++
			} else {
				flags[name] = "true"
			}
			continue
		}
		pos = append(pos, a)
	}
	return pos, flags
}

func fakeT3Main(args []string) {
	pos, flags := parseFakeArgs(args)
	if len(pos) == 0 {
		fmt.Fprintln(os.Stderr, "fake t3: missing command")
		os.Exit(2)
	}
	switch pos[0] {
	case "serve":
		fakeT3Serve(flags)
	case "pair":
		fakeT3Pair(flags)
	case "auth":
		fakeT3Auth(pos, flags)
	default:
		fmt.Fprintf(os.Stderr, "fake t3: unknown command %q\n", pos[0])
		os.Exit(2)
	}
}

func fakeT3SessionsPath(baseDir string) string {
	return filepath.Join(baseDir, "fake-sessions.json")
}

func readFakeSessions(path string) []fakeT3Session {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var list []fakeT3Session
	if err := json.Unmarshal(data, &list); err != nil {
		return nil
	}
	return list
}

func writeFakeSessions(path string, list []fakeT3Session) error {
	if list == nil {
		list = []fakeT3Session{}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func fakeT3Serve(flags map[string]string) {
	host := flags["host"]
	if host == "" {
		host = "127.0.0.1"
	}
	port := flags["port"]
	baseDir := flags["base-dir"]
	if port == "" || baseDir == "" {
		fmt.Fprintln(os.Stderr, "fake t3 serve: --port and --base-dir are required")
		os.Exit(2)
	}
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "fake t3 serve: mkdir: %v\n", err)
		os.Exit(1)
	}
	sessionsPath := fakeT3SessionsPath(baseDir)
	if _, err := os.Stat(sessionsPath); os.IsNotExist(err) {
		now := time.Now().UTC()
		defaults := []fakeT3Session{
			{
				SessionID: "sess-phone",
				Method:    "browser-session",
				Connected: true,
				IssuedAt:  now.Add(-1 * time.Hour).Format(time.RFC3339),
				ExpiresAt: now.Add(30 * 24 * time.Hour).Format(time.RFC3339),
				Client: fakeT3Client{
					Label:      "Fake Phone",
					IPAddress:  "203.0.113.20",
					UserAgent:  "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari",
					DeviceType: "mobile",
					OS:         "iOS",
					Browser:    "Safari",
				},
			},
			{
				SessionID: "sess-old",
				Method:    "browser-session",
				Connected: false,
				IssuedAt:  now.Add(-48 * time.Hour).Format(time.RFC3339),
				ExpiresAt: now.Add(29 * 24 * time.Hour).Format(time.RFC3339),
				Client: fakeT3Client{
					Label:      "Old Laptop",
					IPAddress:  "198.51.100.5",
					UserAgent:  "Mozilla/5.0 (Macintosh; Intel Mac OS X) Chrome",
					DeviceType: "desktop",
					OS:         "macOS",
					Browser:    "Chrome",
				},
			},
		}
		if err := writeFakeSessions(sessionsPath, defaults); err != nil {
			fmt.Fprintf(os.Stderr, "fake t3 serve: sessions: %v\n", err)
			os.Exit(1)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/t3/environment", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"environmentId":"fake-%s","name":"fake-t3"}`, port)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "fake-t3-serve port=%s base=%s path=%s", port, baseDir, r.URL.Path)
	})

	ln, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake t3 serve: listen: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("fake t3 listening on %s (base-dir %s)\n", ln.Addr(), baseDir)
	if err := http.Serve(ln, mux); err != nil {
		fmt.Fprintf(os.Stderr, "fake t3 serve: %v\n", err)
		os.Exit(1)
	}
}

func fakeT3Pair(flags map[string]string) {
	ttl := 300 * time.Second
	if raw := flags["ttl"]; raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			ttl = d
		}
	}
	label := flags["label"]
	if label == "" {
		label = "fake device"
	}
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	token := "FAKE-" + hex.EncodeToString(buf[:])
	expires := time.Now().UTC().Add(ttl).Truncate(time.Second)
	fmt.Printf("Pairing URL: http://127.0.0.1:3773/pair#token=%s\n", token)
	fmt.Printf("Token: %s\n", token)
	fmt.Printf("Expires: %s\n", expires.Format(time.RFC3339))
	fmt.Printf("Label: %s\n", label)
}

func fakeT3Auth(pos []string, flags map[string]string) {
	if len(pos) < 3 || pos[1] != "session" {
		fmt.Fprintln(os.Stderr, "fake t3 auth: expected `auth session list|revoke`")
		os.Exit(2)
	}
	baseDir := flags["base-dir"]
	if baseDir == "" {
		fmt.Fprintln(os.Stderr, "fake t3 auth: --base-dir is required")
		os.Exit(2)
	}
	sessionsPath := fakeT3SessionsPath(baseDir)
	switch pos[2] {
	case "list":
		list := readFakeSessions(sessionsPath)
		if list == nil {
			list = []fakeT3Session{}
		}
		data, err := json.Marshal(list)
		if err != nil {
			os.Exit(1)
		}
		fmt.Println(string(data))
	case "revoke":
		if len(pos) < 4 {
			fmt.Fprintln(os.Stderr, "fake t3 auth: missing session id")
			os.Exit(2)
		}
		id := pos[3]
		list := readFakeSessions(sessionsPath)
		found := false
		kept := make([]fakeT3Session, 0, len(list))
		for _, s := range list {
			if s.SessionID == id {
				found = true
				continue
			}
			kept = append(kept, s)
		}
		if found {
			if err := writeFakeSessions(sessionsPath, kept); err != nil {
				os.Exit(1)
			}
			fmt.Printf("Revoked session %s.\n", id)
		} else {
			fmt.Printf("No active session found for %s.\n", id)
		}
	default:
		fmt.Fprintf(os.Stderr, "fake t3 auth: unknown subcommand %q\n", pos[2])
		os.Exit(2)
	}
}

// fakeT3Binary copies the current test binary to <tmp>/t3 so TestMain can
// serve as a fake t3 CLI for the agent integration test.
func fakeT3Binary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatalf("open test binary: %v", err)
	}
	defer src.Close()
	dstPath := filepath.Join(t.TempDir(), "t3")
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatalf("create fake t3: %v", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		t.Fatalf("copy test binary: %v", err)
	}
	if err := dst.Close(); err != nil {
		t.Fatalf("close fake t3: %v", err)
	}
	return dstPath
}
