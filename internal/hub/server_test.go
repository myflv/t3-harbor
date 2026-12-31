package hub

import (
	"crypto/tls"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHealth(t *testing.T) {
	h := newTestHub(t, nil)
	c := h.newClient()
	r := h.get(c, "/api/health")
	if r.Status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", r.Status, r.Body)
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	if r.JSON["status"] != "ok" || r.JSON["service"] != "t3harbor" {
		t.Fatalf("unexpected body: %v", r.JSON)
	}
	if r.JSON["version"] != Version {
		t.Fatalf("version = %v, want %s", r.JSON["version"], Version)
	}
}

func TestSPAFallbackAndSecurityHeaders(t *testing.T) {
	h := newTestHub(t, nil)
	c := h.newClient()

	r := h.get(c, "/envs/box1")
	if r.Status != http.StatusOK {
		t.Fatalf("status = %d", r.Status)
	}
	if !strings.Contains(string(r.Body), "harbor") {
		t.Fatalf("expected index.html, got %q", r.Body)
	}
	csp := r.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
	if r.Header.Get("X-Frame-Options") != "DENY" || r.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", r.Header)
	}
	if r.Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("referrer policy = %q", r.Header.Get("Referrer-Policy"))
	}

	asset := h.get(c, "/assets/app.js")
	if asset.Status != http.StatusOK || !strings.Contains(string(asset.Body), "console.log") {
		t.Fatalf("asset status = %d body=%q", asset.Status, asset.Body)
	}
	if cc := asset.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("asset cache-control = %q", cc)
	}

	// Missing static files must 404 instead of falling back to index.html.
	missing := h.get(c, "/assets/missing.js")
	if missing.Status != http.StatusNotFound {
		t.Fatalf("missing asset status = %d", missing.Status)
	}
}

func TestUnknownAPIReturnsJSON404(t *testing.T) {
	h := newTestHub(t, nil)
	r := h.get(h.newClient(), "/api/nope")
	if r.Status != http.StatusNotFound {
		t.Fatalf("status = %d", r.Status)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("content-type = %q", ct)
	}
	if r.errorText() == "" {
		t.Fatalf("expected error message, got %s", r.Body)
	}
}

func TestCSRFWriteProtection(t *testing.T) {
	h := newTestHub(t, nil)
	c := h.newClient()

	// Cross-origin writes are rejected before reaching the handler.
	bad := h.do(c, http.MethodPost, "/api/auth/login",
		map[string]any{"username": testAdminUser, "password": testAdminPass},
		map[string]string{"Origin": "https://evil.example"})
	if bad.Status != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, body = %s", bad.Status, bad.Body)
	}
	if !strings.Contains(bad.errorText(), "跨站") {
		t.Fatalf("unexpected error: %q", bad.errorText())
	}

	// Same-origin writes pass the CSRF check (and fail auth normally).
	same := h.do(c, http.MethodPost, "/api/auth/login",
		map[string]any{"username": testAdminUser, "password": "wrong-password"},
		map[string]string{"Origin": h.ts.URL})
	if same.Status != http.StatusUnauthorized {
		t.Fatalf("same-origin status = %d, body = %s", same.Status, same.Body)
	}

	// Reads are not subject to the Origin check.
	me := h.do(c, http.MethodGet, "/api/auth/me", nil, map[string]string{"Origin": "https://evil.example"})
	if me.Status != http.StatusUnauthorized {
		t.Fatalf("GET with foreign origin status = %d", me.Status)
	}

	// After login, a cross-origin write is still blocked.
	admin := h.admin()
	blocked := h.do(admin, http.MethodPost, "/api/hosts", map[string]any{"name": "x"},
		map[string]string{"Origin": "http://127.0.0.1:1"})
	if blocked.Status != http.StatusForbidden {
		t.Fatalf("cross-origin authenticated write status = %d body=%s", blocked.Status, blocked.Body)
	}
}

func TestHostRoutingConsoleAndMissingEnv(t *testing.T) {
	h := newTestHub(t, nil)
	c := h.newClient()

	// connect.<domain> always serves the console API.
	r := h.raw(c, http.MethodGet, "/api/health", "connect."+testDomain, "application/json")
	if r.Status != http.StatusOK || r.JSON["status"] != "ok" {
		t.Fatalf("connect host health: status=%d body=%s", r.Status, r.Body)
	}

	// Unknown environment yields a human page for browsers...
	page := h.raw(c, http.MethodGet, "/", "ghost."+testDomain, "text/html")
	if page.Status != http.StatusNotFound {
		t.Fatalf("missing env page status = %d", page.Status)
	}
	if ct := page.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content-type = %q", ct)
	}
	if !strings.Contains(string(page.Body), "环境不存在") || !strings.Contains(string(page.Body), "没有名为 ghost 的环境") {
		t.Fatalf("unexpected error page: %s", page.Body)
	}
	if page.Header.Get("Retry-After") != "" {
		t.Fatalf("404 page must not retry, got Retry-After=%q", page.Header.Get("Retry-After"))
	}

	// ...and JSON for programmatic clients.
	api := h.raw(c, http.MethodGet, "/api/anything", "ghost."+testDomain, "application/json")
	if api.Status != http.StatusNotFound {
		t.Fatalf("missing env api status = %d", api.Status)
	}
	if ct := api.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("api content-type = %q", ct)
	}
	if !strings.Contains(api.errorText(), "环境不存在") {
		t.Fatalf("api error = %q", api.errorText())
	}

	// Deep subdomains are not environment labels and fall back to the console.
	deep := h.raw(c, http.MethodGet, "/api/health", "a.b."+testDomain, "application/json")
	if deep.Status != http.StatusOK {
		t.Fatalf("deep host status = %d", deep.Status)
	}
}

func TestWrapListenerServesHTTPAndHTTPSOnSamePort(t *testing.T) {
	h := newTestHub(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h.srv.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(h.srv.WrapListener(ln)) }()
	t.Cleanup(func() { _ = srv.Close() })

	// Plain HTTP request on the shared port.
	resp, err := http.Get("http://" + ln.Addr().String() + "/api/health")
	if err != nil {
		t.Fatalf("http request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("http status = %d", resp.StatusCode)
	}

	// TLS request on the same port using the hub's self-signed certificate.
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp2, err := client.Get("https://" + ln.Addr().String() + "/api/health")
	if err != nil {
		t.Fatalf("https request: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || resp2.TLS == nil {
		t.Fatalf("https status = %d tls=%v", resp2.StatusCode, resp2.TLS)
	}
}
