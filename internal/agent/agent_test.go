package agent

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/myflv/t3-harbor/internal/protocol"
)

func TestValidSessionID(t *testing.T) {
	good := []string{"sess-1", "ABC_123", "550e8400-e29b-41d4-a716-446655440000", "a"}
	for _, id := range good {
		if !validSessionID(id) {
			t.Errorf("validSessionID(%q) = false, want true", id)
		}
	}
	bad := []string{"", "-leading", "has space", "semi;colon", "abc$", strings.Repeat("a", 65), "../x"}
	for _, id := range bad {
		if validSessionID(id) {
			t.Errorf("validSessionID(%q) = true, want false", id)
		}
	}
}

func TestParseT3Time(t *testing.T) {
	if got := parseT3Time("2025-01-02T03:04:05.123456789Z"); got.IsZero() || got.Year() != 2025 || got.Location() != time.UTC {
		t.Fatalf("parse RFC3339Nano = %v", got)
	}
	if got := parseT3Time("2025-06-01T12:00:00+08:00"); got.IsZero() || got.Location() != time.UTC || got.Hour() != 4 {
		t.Fatalf("parse offset time = %v (want 04:00 UTC)", got)
	}
	for _, v := range []string{"", "not-a-time", "123"} {
		if got := parseT3Time(v); !got.IsZero() {
			t.Errorf("parseT3Time(%q) = %v, want zero", v, got)
		}
	}
}

func TestBackoffDelayBounds(t *testing.T) {
	a := &Agent{}
	prev := time.Duration(0)
	for failures := 1; failures <= 12; failures++ {
		d := a.backoffDelay(failures)
		if d < 2*time.Second || d > 30*time.Second {
			t.Fatalf("backoffDelay(%d) = %s out of bounds", failures, d)
		}
		if d < prev {
			t.Fatalf("backoffDelay not monotonic: %s < %s", d, prev)
		}
		prev = d
	}
	if d := a.backoffDelay(100); d != 30*time.Second {
		t.Fatalf("backoffDelay(100) = %s, want 30s", d)
	}
}

func TestTunnelURL(t *testing.T) {
	a, err := New(Config{HubURL: "https://connect.example.com:18443/", Token: "t3h_x", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	u, err := a.tunnelURL()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "wss://connect.example.com:18443/tunnel?") || !strings.Contains(u, "version="+Version) || !strings.Contains(u, "platform=") {
		t.Fatalf("https tunnel url = %q", u)
	}
	if strings.Contains(u, "//tunnel") {
		t.Fatalf("double slash in %q", u)
	}

	b, err := New(Config{HubURL: "http://127.0.0.1:18443", Token: "t3h_x", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	u, err = b.tunnelURL()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "ws://127.0.0.1:18443/tunnel?") {
		t.Fatalf("http tunnel url = %q", u)
	}

	c, err := New(Config{HubURL: "connect.example.com", Token: "t3h_x", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.tunnelURL(); err == nil {
		t.Fatal("expected error for hub URL without scheme")
	}
}

func TestNewValidatesConfigAndCreatesDirs(t *testing.T) {
	if _, err := New(Config{HubURL: "", Token: "t3h_x", DataDir: t.TempDir()}); err == nil {
		t.Fatal("expected error for missing hub url")
	}
	if _, err := New(Config{HubURL: "https://x.test", Token: "", DataDir: t.TempDir()}); err == nil {
		t.Fatal("expected error for missing token")
	}
	dir := filepath.Join(t.TempDir(), "nested", "agent")
	a, err := New(Config{HubURL: "https://x.test", Token: "t3h_x", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"", "logs", "run", "t3"} {
		info, err := os.Stat(filepath.Join(dir, sub))
		if err != nil || !info.IsDir() {
			t.Fatalf("data dir %q not created: %v", sub, err)
		}
	}
	if a.cfg.T3Path != "t3" {
		t.Fatalf("default t3 path = %q", a.cfg.T3Path)
	}
	if a.cfg.ReconnectMin != time.Second || a.cfg.ReconnectMax != 30*time.Second || a.cfg.SupervisorInterval != 2*time.Second {
		t.Fatalf("unexpected default timings: %+v", a.cfg)
	}
}

func TestAttachModeStatusProbing(t *testing.T) {
	a, err := New(Config{HubURL: "http://127.0.0.1:1", Token: "t3h_x", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	base := t.TempDir()

	specs := []protocol.EnvSpec{{
		Name:           "attach1",
		BaseDir:        base,
		Mode:           protocol.ModeAttach,
		Port:           port,
		DesiredRunning: true,
	}}
	statuses := a.applySpecs(specs)
	if len(statuses) != 1 || statuses[0].Name != "attach1" || !statuses[0].Running {
		t.Fatalf("expected attach env running on live port, got %+v", statuses)
	}

	specs[0].DesiredRunning = false
	statuses = a.applySpecs(specs)
	if len(statuses) != 1 || statuses[0].Running || statuses[0].LastError != "" {
		t.Fatalf("stopped attach env should report idle, got %+v", statuses)
	}

	// Stopping an attach env must not touch the external listener.
	conn, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("external listener was closed: %v", err)
	}
	_ = conn.Close()

	// Removing the env drops it from the agent's view.
	statuses = a.applySpecs(nil)
	if len(statuses) != 0 {
		t.Fatalf("expected no envs after removal, got %+v", statuses)
	}
}
