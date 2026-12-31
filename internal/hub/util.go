package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// newID returns a random 128-bit identifier with a short type prefix.
func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// randomToken returns n random bytes encoded as URL-safe base64 without padding.
func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashToken returns the hex SHA-256 of a secret. Only hashes are stored.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// nowUTC returns the current time truncated to milliseconds in UTC so that
// SQLite's RFC3339 strings sort lexicographically.
func nowUTC() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func fmtTimePtr(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func parseTimePtr(s string) *time.Time {
	if s == "" {
		return nil
	}
	t := parseTime(s)
	if t.IsZero() {
		return nil
	}
	return &t
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// writeJSON writes a JSON response with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, apiError{Error: msg})
}

// maxBodyBytes limits JSON request bodies.
const maxBodyBytes = 1 << 20

// readJSON decodes a JSON request body into dst. It rejects unknown content
// types (which also blocks simple cross-site form posts).
func readJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	ct := r.Header.Get("Content-Type")
	if ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return errors.New("请求需要 application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("请求体不能为空")
		}
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return errors.New("请求体过大")
		}
		return errors.New("请求格式不正确")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("请求体只能包含一个 JSON 对象")
	}
	return nil
}

// clientIP extracts the client address. Forwarded headers are only trusted
// when the direct peer is a loopback or private address (the common reverse
// proxy / LAN setup); otherwise the socket address is authoritative.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	trusted := ip != nil && (ip.IsLoopback() || ip.IsPrivate())
	if trusted {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if first := strings.TrimSpace(parts[0]); first != "" {
				if parsed := net.ParseIP(first); parsed != nil {
					return parsed.String()
				}
			}
		}
		if rip := strings.TrimSpace(r.Header.Get("X-Real-Ip")); rip != "" {
			if parsed := net.ParseIP(rip); parsed != nil {
				return parsed.String()
			}
		}
	}
	return host
}

var dnsLabelRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`)

// reservedEnvNames cannot be used as environment subdomains.
var reservedEnvNames = map[string]bool{
	"connect": true, "www": true, "api": true, "admin": true, "mail": true,
	"ns1": true, "ns2": true, "hub": true, "tunnel": true, "static": true,
	"assets": true, "status": true, "docs": true, "app": true, "auth": true,
	"login": true, "pair": true, "download": true, "downloads": true,
}

func validEnvName(name string) bool {
	return dnsLabelRE.MatchString(name) && !reservedEnvNames[name]
}

// normalizeDomain validates and lowercases a hub base domain. "localhost" is
// accepted for local evaluation, where every *.localhost name resolves to
// loopback in modern browsers.
func normalizeDomain(input string) (string, error) {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(input)), ".")
	if d == "" {
		return "", nil
	}
	if d == "localhost" {
		return d, nil
	}
	if len(d) > 253 {
		return "", errors.New("域名过长")
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return "", errors.New("请输入完整域名，例如 t3.example.com")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", errors.New("域名标签长度不合法")
		}
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", errors.New("域名标签不能以连字符开头或结尾")
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", errors.New("域名只能包含小写字母、数字和连字符")
			}
		}
	}
	if net.ParseIP(d) != nil {
		return "", errors.New("请输入域名而不是 IP 地址")
	}
	return d, nil
}

// normalizeUsername lowercases and validates a login name (email or simple handle).
func normalizeUsername(input string) (string, error) {
	u := strings.ToLower(strings.TrimSpace(input))
	if u == "" {
		return "", errors.New("请填写登录名")
	}
	if len(u) > 254 {
		return "", errors.New("登录名过长")
	}
	if strings.ContainsAny(u, " \t\r\n/\\") {
		return "", errors.New("登录名不能包含空白或斜杠")
	}
	return u, nil
}

func validPort(p int) bool { return p >= 1 && p <= 65535 }

func parsePortFromAddr(addr string) int {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(portStr)
	return p
}

// requestIsHTTPS reports whether the browser reached us over TLS, either
// directly or through a trusted reverse proxy.
func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// stripPort lowercases a Host header and removes any port and trailing dot.
func stripPort(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return strings.ToLower(strings.TrimSuffix(h, "."))
	}
	return strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
}

func fmtBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
