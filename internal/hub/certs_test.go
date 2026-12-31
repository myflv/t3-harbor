package hub

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// handshakePeerDNSNames performs a real TLS handshake against cfg and returns
// the DNS names on the certificate the server presented.
func handshakePeerDNSNames(t *testing.T, cfg *tls.Config, serverName string) []string {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	go func() {
		s := tls.Server(serverConn, cfg)
		_ = s.Handshake()
	}()
	if err := clientConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	client := tls.Client(clientConn, &tls.Config{InsecureSkipVerify: true, ServerName: serverName})
	if err := client.Handshake(); err != nil {
		t.Fatalf("TLS handshake for %s: %v", serverName, err)
	}
	state := client.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		t.Fatal("server presented no certificate")
	}
	return state.PeerCertificates[0].DNSNames
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func TestSelfSignedCertificateAndMeta(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()

	me := h.get(admin, "/api/auth/me")
	if me.Status != http.StatusOK {
		t.Fatalf("me status = %d body=%s", me.Status, me.Body)
	}
	meta := me.mapField("meta")
	if meta["domain"] != testDomain || meta["scheme"] != "https" || meta["publicPort"] != float64(18443) {
		t.Fatalf("unexpected meta: %v", meta)
	}
	if meta["consoleUrl"] != "https://connect."+testDomain+":18443" || meta["envExample"] != "https://box1."+testDomain+":18443" {
		t.Fatalf("unexpected urls: %v", meta)
	}
	if meta["tlsMode"] != "selfsigned" || meta["hasDomain"] != true {
		t.Fatalf("unexpected tls meta: %v", meta)
	}

	state := h.srv.CertManager().State()
	if state.Mode != "selfsigned" || time.Until(state.NotAfter) < 80*24*time.Hour {
		t.Fatalf("unexpected tls state: mode=%s notAfter=%s", state.Mode, state.NotAfter)
	}
	for _, want := range []string{testDomain, "*." + testDomain, "connect." + testDomain, "localhost"} {
		if !containsString(state.Domains, want) {
			t.Fatalf("self-signed cert domains %v missing %q", state.Domains, want)
		}
	}

	tlsCfg := h.srv.CertManager().TLSConfig()
	found := false
	for _, proto := range tlsCfg.NextProtos {
		if proto == "http/1.1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("NextProtos = %v, want http/1.1", tlsCfg.NextProtos)
	}
	names := handshakePeerDNSNames(t, tlsCfg, "connect."+testDomain)
	if !containsString(names, "connect."+testDomain) || !containsString(names, "*."+testDomain) {
		t.Fatalf("presented cert names = %v", names)
	}

	// The old in-console domain settings API is gone.
	if r := h.get(admin, "/api/settings"); r.Status != http.StatusNotFound {
		t.Fatalf("settings endpoint should be removed, got %d %s", r.Status, r.Body)
	}
}

func TestSelfSignedReissuedWhenDomainChanges(t *testing.T) {
	dir := t.TempDir()
	open := func(domain string) *Server {
		t.Helper()
		srv, err := NewServer(Config{
			Addr:              "127.0.0.1:18443",
			DataDir:           dir,
			Domain:            domain,
			PublicPort:        18443,
			DisableBackground: true,
			Log:               log.New(io.Discard, "", 0),
		}, testAssets())
		if err != nil {
			t.Fatalf("NewServer(%s): %v", domain, err)
		}
		return srv
	}

	first := open("old.example.test")
	state := first.CertManager().State()
	if !containsString(state.Domains, "old.example.test") {
		t.Fatalf("first cert domains = %v", state.Domains)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second := open("Example.ORG.")
	defer second.Close()
	state = second.CertManager().State()
	for _, want := range []string{"example.org", "*.example.org", "connect.example.org"} {
		if !containsString(state.Domains, want) {
			t.Fatalf("reissued cert domains %v missing %q", state.Domains, want)
		}
	}
	if containsString(state.Domains, "old.example.test") {
		t.Fatalf("old domain still in reissued cert: %v", state.Domains)
	}
	if state.Mode != "selfsigned" {
		t.Fatalf("mode = %q", state.Mode)
	}
}

func TestHTTPModeSkipsCertificateIssuance(t *testing.T) {
	h := newTestHub(t, func(cfg *Config) {
		cfg.Scheme = "http"
		// Would try to reach an unreachable ACME endpoint if issuance ran.
		cfg.ACME = ACMEConfig{
			Provider:         "tencentcloud",
			DirectoryURL:     "http://127.0.0.1:1/directory",
			TencentSecretID:  "id",
			TencentSecretKey: "key",
		}
	})
	admin := h.admin()
	meta := h.get(admin, "/api/auth/me").mapField("meta")
	if meta["scheme"] != "http" || meta["consoleUrl"] != "http://connect."+testDomain+":18443" || meta["envExample"] != "http://box1."+testDomain+":18443" {
		t.Fatalf("unexpected http meta: %v", meta)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.srv.EnsureCertificate(ctx); err != nil {
		t.Fatalf("http mode should skip ACME issuance: %v", err)
	}
	if state := h.srv.CertManager().State(); state.Mode != "selfsigned" {
		t.Fatalf("tls mode = %q, want selfsigned", state.Mode)
	}
}

func TestEnsureCertificateConfigurationHandling(t *testing.T) {
	// No DNS provider: no-op.
	h := newTestHub(t, nil)
	if err := h.srv.EnsureCertificate(context.Background()); err != nil {
		t.Fatalf("no ACME config should be a no-op: %v", err)
	}

	// Provider configured without credentials: clear configuration error.
	h2 := newTestHub(t, func(cfg *Config) {
		cfg.ACME = ACMEConfig{Provider: "tencentcloud"}
	})
	err := h2.srv.EnsureCertificate(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ACME 配置不完整") || !strings.Contains(err.Error(), "腾讯云") {
		t.Fatalf("missing credentials error = %v", err)
	}

	// Hook provider without a command: clear configuration error.
	h3 := newTestHub(t, func(cfg *Config) {
		cfg.ACME = ACMEConfig{Provider: "hook"}
	})
	err = h3.srv.EnsureCertificate(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Hook") {
		t.Fatalf("missing hook command error = %v", err)
	}
}

func TestNoDomainBehaviour(t *testing.T) {
	h := newTestHub(t, func(cfg *Config) {
		cfg.Domain = ""
	})
	admin := h.admin()

	me := h.get(admin, "/api/auth/me").mapField("meta")
	if me["hasDomain"] != false || me["domain"] != "" || me["consoleUrl"] != "" || me["envExample"] != "" {
		t.Fatalf("unexpected meta without domain: %v", me)
	}

	hostResp := h.post(admin, "/api/hosts", map[string]any{"name": "Local"})
	hostID := hostResp.mapField("host")["id"].(string)
	envResp := h.post(admin, "/api/envs", map[string]any{"name": "box1", "hostId": hostID, "mode": "managed"})
	if envResp.Status != http.StatusCreated {
		t.Fatalf("create env without domain status = %d body=%s", envResp.Status, envResp.Body)
	}
	env := envResp.mapField("env")
	if env["url"] != nil || env["addr"] != nil {
		t.Fatalf("env should not have public url without domain: %v", env)
	}
	if r := h.post(admin, "/api/envs/"+env["id"].(string)+"/pair", map[string]any{}); r.Status != http.StatusConflict || !strings.Contains(r.errorText(), "域名") {
		t.Fatalf("pair without domain status=%d body=%s", r.Status, r.Body)
	}
}
