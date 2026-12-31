package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"
)

const (
	testDomain    = "example.test"
	testAdminUser = "admin"
	testAdminPass = "admin-pass-1234"
)

func testAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<!doctype html><div id=app>harbor</div>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log('ok')")},
	}
}

type testHub struct {
	t   *testing.T
	srv *Server
	ts  *httptest.Server
}

// newBareTestHub starts a fresh server without any accounts, as in production
// before the first-run setup wizard is completed.
func newBareTestHub(t *testing.T, mutate func(*Config)) *testHub {
	t.Helper()
	cfg := Config{
		Addr:              "127.0.0.1:18443",
		DataDir:           t.TempDir(),
		Domain:            testDomain,
		PublicPort:        18443,
		DisableBackground: true,
		Log:               log.New(io.Discard, "", 0),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := NewServer(cfg, testAssets())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
	})
	return &testHub{t: t, srv: srv, ts: ts}
}

// newTestHub starts a server with a pre-created admin account for tests that
// focus on everything after initialization.
func newTestHub(t *testing.T, mutate func(*Config)) *testHub {
	t.Helper()
	h := newBareTestHub(t, mutate)
	h.seedAdmin()
	return h
}

func (h *testHub) seedAdmin() {
	h.t.Helper()
	hash, err := HashPassword(testAdminPass)
	if err != nil {
		h.t.Fatalf("hash admin password: %v", err)
	}
	u := &User{
		ID:           newID("usr"),
		Username:     testAdminUser,
		Name:         "管理员",
		PasswordHash: hash,
		Role:         RoleAdmin,
		CreatedAt:    nowUTC(),
	}
	if err := h.srv.Store().CreateUser(u); err != nil {
		h.t.Fatalf("seed admin: %v", err)
	}
}

func (h *testHub) newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 15 * time.Second}
}

type apiResponse struct {
	Status int
	Header http.Header
	Body   []byte
	JSON   map[string]any
}

func (r *apiResponse) errorText() string {
	if r.JSON == nil {
		return ""
	}
	s, _ := r.JSON["error"].(string)
	return s
}

func (r *apiResponse) mapField(key string) map[string]any {
	m, _ := r.JSON[key].(map[string]any)
	return m
}

func (r *apiResponse) sliceField(key string) []any {
	s, _ := r.JSON[key].([]any)
	return s
}

func (h *testHub) do(c *http.Client, method, path string, body any, headers map[string]string) *apiResponse {
	h.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	url := path
	if len(url) < 4 || url[:4] != "http" {
		url = h.ts.URL + path
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatalf("read body: %v", err)
	}
	out := &apiResponse{Status: resp.StatusCode, Header: resp.Header, Body: data}
	if len(data) > 0 && bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		var parsed map[string]any
		if err := json.Unmarshal(data, &parsed); err == nil {
			out.JSON = parsed
		}
	}
	return out
}

func (h *testHub) get(c *http.Client, path string) *apiResponse {
	return h.do(c, http.MethodGet, path, nil, nil)
}
func (h *testHub) post(c *http.Client, path string, body any) *apiResponse {
	return h.do(c, http.MethodPost, path, body, nil)
}
func (h *testHub) put(c *http.Client, path string, body any) *apiResponse {
	return h.do(c, http.MethodPut, path, body, nil)
}
func (h *testHub) patch(c *http.Client, path string, body any) *apiResponse {
	return h.do(c, http.MethodPatch, path, body, nil)
}
func (h *testHub) del(c *http.Client, path string) *apiResponse {
	return h.do(c, http.MethodDelete, path, nil, nil)
}

func (h *testHub) login(c *http.Client, username, password string) *apiResponse {
	h.t.Helper()
	return h.post(c, "/api/auth/login", map[string]any{"username": username, "password": password})
}

func (h *testHub) requireLogin(c *http.Client, username, password string) *apiResponse {
	h.t.Helper()
	r := h.login(c, username, password)
	if r.Status != http.StatusOK {
		h.t.Fatalf("login %s: status=%d body=%s", username, r.Status, r.Body)
	}
	return r
}

func (h *testHub) admin() *http.Client {
	h.t.Helper()
	c := h.newClient()
	h.requireLogin(c, testAdminUser, testAdminPass)
	return c
}

// raw sends a request with an explicit Host header and arbitrary Accept header
// so console-vs-env routing can be exercised without DNS.
func (h *testHub) raw(c *http.Client, method, path, host, accept string) *apiResponse {
	h.t.Helper()
	req, err := http.NewRequest(method, h.ts.URL+path, nil)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	if host != "" {
		req.Host = host
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.Do(req)
	if err != nil {
		h.t.Fatalf("raw %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatalf("read body: %v", err)
	}
	out := &apiResponse{Status: resp.StatusCode, Header: resp.Header, Body: data}
	if len(data) > 0 && bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		var parsed map[string]any
		if err := json.Unmarshal(data, &parsed); err == nil {
			out.JSON = parsed
		}
	}
	return out
}

func (h *testHub) createUser(admin *http.Client, username, name, password, role string) map[string]any {
	h.t.Helper()
	r := h.post(admin, "/api/users", map[string]any{
		"username": username,
		"name":     name,
		"password": password,
		"role":     role,
	})
	if r.Status != http.StatusCreated {
		h.t.Fatalf("create user %s: status=%d body=%s", username, r.Status, r.Body)
	}
	u := r.mapField("user")
	if u == nil {
		h.t.Fatalf("create user %s: missing user in %s", username, r.Body)
	}
	return u
}

func farFuture() time.Time { return time.Now().UTC().Add(90 * 24 * time.Hour) }
