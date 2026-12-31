package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/myflv/t3-harbor/internal/protocol"
)

type fakeBackend struct {
	label  string
	server *httptest.Server

	mu       sync.Mutex
	lastHost string
	lastXFH  string
	lastXFP  string
	lastXFF  string
	lastPath string
}

func newFakeBackend(t *testing.T, label string) *fakeBackend {
	fb := &fakeBackend{label: label}
	fb.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fb.mu.Lock()
		fb.lastHost = r.Host
		fb.lastXFH = r.Header.Get("X-Forwarded-Host")
		fb.lastXFP = r.Header.Get("X-Forwarded-Proto")
		fb.lastXFF = r.Header.Get("X-Forwarded-For")
		fb.lastPath = r.URL.Path
		fb.mu.Unlock()
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://127.0.0.1:65530/landing?x=1", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "fake-t3 label=%s host=%s path=%s", fb.label, r.Host, r.URL.Path)
	}))
	t.Cleanup(fb.server.Close)
	return fb
}

func (fb *fakeBackend) target() string {
	u := strings.TrimPrefix(fb.server.URL, "http://")
	return u
}

// fakeAgent speaks the hub-side tunnel protocol in-process: it answers sync,
// pair, device list and revoke requests and bridges HTTP streams to fake
// t3code backends.
type fakeAgent struct {
	hostID string
	token  string
	wsURL  string

	ws   *websocket.Conn
	conn net.Conn
	sess *yamux.Session

	mu       sync.Mutex
	running  map[string]bool
	backends map[string]string
	pairReqs []protocol.PairRequest
	revoked  []string
	sessions map[string][]protocol.DeviceSession
	closed   bool
}

func connectFakeAgent(t *testing.T, h *testHub, token string, backends map[string]*fakeBackend) *fakeAgent {
	t.Helper()
	fa := &fakeAgent{
		token:    token,
		wsURL:    "ws" + strings.TrimPrefix(h.ts.URL, "http") + "/tunnel?version=test&platform=linux",
		running:  map[string]bool{},
		backends: map[string]string{},
		sessions: map[string][]protocol.DeviceSession{},
	}
	for env, fb := range backends {
		fa.backends[env] = fb.target()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, fa.wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("fake agent dial: %v", err)
	}
	conn := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	sess, err := yamux.Client(conn, yamuxConfig())
	if err != nil {
		_ = conn.Close()
		_ = ws.Close(websocket.StatusInternalError, "yamux")
		t.Fatalf("fake agent yamux: %v", err)
	}
	fa.ws, fa.conn, fa.sess = ws, conn, sess
	go fa.acceptLoop()
	t.Cleanup(fa.close)
	return fa
}

func (fa *fakeAgent) close() {
	fa.mu.Lock()
	if fa.closed {
		fa.mu.Unlock()
		return
	}
	fa.closed = true
	fa.mu.Unlock()
	_ = fa.sess.Close()
	_ = fa.conn.Close()
	_ = fa.ws.Close(websocket.StatusNormalClosure, "bye")
}

func (fa *fakeAgent) acceptLoop() {
	for {
		stream, err := fa.sess.AcceptStream()
		if err != nil {
			return
		}
		go fa.handleStream(stream)
	}
}

func (fa *fakeAgent) handleStream(stream net.Conn) {
	rd := bufio.NewReader(stream)
	line, err := rd.ReadBytes('\n')
	if err != nil {
		_ = stream.Close()
		return
	}
	var frame protocol.Frame
	if err := json.Unmarshal(line, &frame); err != nil {
		_ = stream.Close()
		return
	}
	switch frame.Type {
	case protocol.TypeCtl:
		fa.handleCtl(stream, frame)
		_ = stream.Close()
	case protocol.TypeHTTP:
		fa.handleHTTP(stream, rd, frame)
	default:
		_ = stream.Close()
	}
}

func (fa *fakeAgent) handleHTTP(stream net.Conn, rd *bufio.Reader, frame protocol.Frame) {
	fa.mu.Lock()
	target, ok := fa.backends[frame.Env]
	fa.mu.Unlock()
	if !ok {
		_ = stream.Close()
		return
	}
	backend, err := net.DialTimeout("tcp", target, 3*time.Second)
	if err != nil {
		_ = stream.Close()
		return
	}
	if n := rd.Buffered(); n > 0 {
		buf := make([]byte, n)
		if _, err := io.ReadFull(rd, buf); err != nil {
			_ = backend.Close()
			_ = stream.Close()
			return
		}
		if _, err := backend.Write(buf); err != nil {
			_ = backend.Close()
			_ = stream.Close()
			return
		}
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(backend, rd)
		if tc, ok := backend.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		close(done)
	}()
	_, _ = io.Copy(stream, backend)
	_ = stream.Close()
	_ = backend.Close()
	<-done
}

func (fa *fakeAgent) handleCtl(stream net.Conn, frame protocol.Frame) {
	resp := protocol.Response{}
	fail := func(msg string) { resp = protocol.Response{OK: false, Error: msg} }
	ok := func(v any) {
		data, err := json.Marshal(v)
		if err != nil {
			fail(err.Error())
			return
		}
		resp = protocol.Response{OK: true, Data: data}
	}
	switch frame.Op {
	case protocol.OpSync:
		var req protocol.SyncRequest
		if len(frame.Data) > 0 {
			if err := json.Unmarshal(frame.Data, &req); err != nil {
				fail(err.Error())
				break
			}
		}
		statuses := make([]protocol.EnvStatus, 0, len(req.Envs))
		fa.mu.Lock()
		for i, spec := range req.Envs {
			port := spec.Port
			if port == 0 {
				port = 3780 + i
			}
			fa.running[spec.Name] = spec.DesiredRunning
			statuses = append(statuses, protocol.EnvStatus{
				Name:    spec.Name,
				Running: spec.DesiredRunning,
				Port:    port,
				BaseDir: spec.BaseDir,
				Mode:    spec.Mode,
			})
		}
		fa.mu.Unlock()
		ok(protocol.SyncResponse{Envs: statuses})
	case protocol.OpPair:
		var req protocol.PairRequest
		if err := json.Unmarshal(frame.Data, &req); err != nil {
			fail(err.Error())
			break
		}
		fa.mu.Lock()
		fa.pairReqs = append(fa.pairReqs, req)
		running := fa.running[req.Env]
		seq := len(fa.pairReqs)
		fa.mu.Unlock()
		if !running {
			fail("环境未运行")
			break
		}
		ttl := req.TTLSeconds
		if ttl <= 0 {
			ttl = 300
		}
		token := fmt.Sprintf("tok-%d", seq)
		ok(protocol.PairResponse{
			URL:       "http://127.0.0.1:9/pair#token=" + token,
			Token:     token,
			ExpiresAt: time.Now().UTC().Add(time.Duration(ttl) * time.Second).Truncate(time.Second),
		})
	case protocol.OpDevicesList:
		var req protocol.DevicesRequest
		if len(frame.Data) > 0 {
			if err := json.Unmarshal(frame.Data, &req); err != nil {
				fail(err.Error())
				break
			}
		}
		fa.mu.Lock()
		list := append([]protocol.DeviceSession(nil), fa.sessions[req.Env]...)
		fa.mu.Unlock()
		if list == nil {
			list = []protocol.DeviceSession{}
		}
		ok(protocol.DevicesResponse{Sessions: list})
	case protocol.OpDeviceRevoke:
		var req protocol.RevokeRequest
		if err := json.Unmarshal(frame.Data, &req); err != nil {
			fail(err.Error())
			break
		}
		fa.mu.Lock()
		fa.revoked = append(fa.revoked, req.SessionID)
		list := fa.sessions[req.Env]
		found := false
		kept := make([]protocol.DeviceSession, 0, len(list))
		for _, s := range list {
			if s.SessionID == req.SessionID {
				found = true
				continue
			}
			kept = append(kept, s)
		}
		fa.sessions[req.Env] = kept
		fa.mu.Unlock()
		if !found {
			fail("No active session found for " + req.SessionID)
			break
		}
		ok(protocol.RevokeResponse{Revoked: true})
	default:
		fail("unsupported op " + frame.Op)
	}
	line, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = stream.Write(append(line, '\n'))
}

func (h *testHub) waitHostOnline(t *testing.T, c *http.Client, hostID string, want bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		hosts := h.get(c, "/api/hosts").sliceField("hosts")
		for _, raw := range hosts {
			hm := raw.(map[string]any)
			if hm["id"] == hostID && hm["online"] == want {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("host %s online != %v within timeout", hostID, want)
}

func (h *testHub) waitEnv(t *testing.T, c *http.Client, envID string, check func(map[string]any) bool, desc string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last map[string]any
	for time.Now().Before(deadline) {
		for _, raw := range h.get(c, "/api/envs").sliceField("envs") {
			em := raw.(map[string]any)
			if em["id"] == envID {
				last = em
				if check(em) {
					return em
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("env %s did not reach %s; last=%v", envID, desc, last)
	return nil
}

func newProxyClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func proxyRequest(t *testing.T, c *http.Client, baseURL, method, path, host, accept string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, baseURL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("proxy request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read proxy response: %v", err)
	}
	return resp, string(body)
}

func TestTunnelEndToEnd(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()

	hostResp := h.post(admin, "/api/hosts", map[string]any{"name": "Lab"})
	if hostResp.Status != http.StatusCreated {
		t.Fatalf("create host: %d %s", hostResp.Status, hostResp.Body)
	}
	hostID := hostResp.mapField("host")["id"].(string)
	token, _ := hostResp.JSON["token"].(string)

	box1 := newFakeBackend(t, "box1")
	fa := connectFakeAgent(t, h, token, map[string]*fakeBackend{"box1": box1})
	h.waitHostOnline(t, admin, hostID, true)

	// Host metadata from the tunnel query string is recorded.
	hosts := h.get(admin, "/api/hosts").sliceField("hosts")
	hm := hosts[0].(map[string]any)
	if hm["agentVersion"] != "test" || hm["platform"] != "linux" || hm["lastSeenAt"] == nil {
		t.Fatalf("host tunnel metadata not stored: %v", hm)
	}

	// Creating an env triggers an immediate sync; the fake agent reports it
	// running so the API response already reflects the online state.
	envResp := h.post(admin, "/api/envs", map[string]any{"name": "box1", "hostId": hostID, "mode": "managed"})
	if envResp.Status != http.StatusCreated {
		t.Fatalf("create env: %d %s", envResp.Status, envResp.Body)
	}
	env := envResp.mapField("env")
	envID := env["id"].(string)
	if env["running"] != true || env["online"] != true || env["hostOnline"] != true {
		t.Fatalf("env not online after sync: %v", env)
	}

	// Reverse proxy through the tunnel.
	pc := newProxyClient()
	resp, body := proxyRequest(t, pc, h.ts.URL, http.MethodGet, "/hello?x=1", "box1."+testDomain, "*/*",
		map[string]string{"X-Forwarded-For": "203.0.113.9"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status = %d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "fake-t3 label=box1 host=box1."+testDomain+" path=/hello") {
		t.Fatalf("unexpected proxy body: %q", body)
	}
	box1.mu.Lock()
	if box1.lastXFH != "box1."+testDomain || box1.lastXFP != "http" || box1.lastHost != "box1."+testDomain {
		t.Fatalf("forwarding headers wrong: host=%q xfh=%q xfp=%q", box1.lastHost, box1.lastXFH, box1.lastXFP)
	}
	if box1.lastXFF != "" {
		t.Fatalf("spoofed X-Forwarded-For was forwarded: %q", box1.lastXFF)
	}
	box1.mu.Unlock()

	// Redirects to the agent-local address are rewritten to the public host.
	redir, _ := proxyRequest(t, pc, h.ts.URL, http.MethodGet, "/redirect", "box1."+testDomain, "*/*", nil)
	if redir.StatusCode != http.StatusFound {
		t.Fatalf("redirect status = %d", redir.StatusCode)
	}
	if loc := redir.Header.Get("Location"); loc != "http://box1."+testDomain+"/landing?x=1" {
		t.Fatalf("rewritten Location = %q", loc)
	}

	// Pairing: the agent's local pairing URL is rewritten to the public origin.
	pair := h.post(admin, "/api/envs/"+envID+"/pair", map[string]any{"label": "My Phone", "ttlSeconds": 300})
	if pair.Status != http.StatusOK {
		t.Fatalf("pair status = %d body=%s", pair.Status, pair.Body)
	}
	pv := pair.mapField("pair")
	if pv["url"] != "https://box1."+testDomain+":18443/pair#token=tok-1" {
		t.Fatalf("pair url = %v", pv["url"])
	}
	if pv["envName"] != "box1" || pv["label"] != "My Phone" {
		t.Fatalf("pair view = %v", pv)
	}
	fa.mu.Lock()
	if len(fa.pairReqs) != 1 || fa.pairReqs[0].Label != "My Phone" || fa.pairReqs[0].TTLSeconds != 300 || fa.pairReqs[0].Env != "box1" {
		t.Fatalf("pair request sent to agent = %+v", fa.pairReqs)
	}
	fa.mu.Unlock()
	expiresAt, _ := time.Parse(time.RFC3339, pv["expiresAt"].(string))
	if d := time.Until(expiresAt); d < 4*time.Minute || d > 6*time.Minute {
		t.Fatalf("pair expiry out of range: %v", expiresAt)
	}

	// TTL is clamped and an empty label gets a default before reaching the agent.
	if r := h.post(admin, "/api/envs/"+envID+"/pair", map[string]any{"ttlSeconds": 5}); r.Status != http.StatusOK {
		t.Fatalf("pair clamp status = %d body=%s", r.Status, r.Body)
	}
	fa.mu.Lock()
	lastPair := fa.pairReqs[len(fa.pairReqs)-1]
	fa.mu.Unlock()
	if lastPair.TTLSeconds != 60 || lastPair.Label != "T3 Harbor 设备" {
		t.Fatalf("pair defaults not applied: %+v", lastPair)
	}

	// Latest pair grant shows up on the overview (without the secret URL).
	ov := h.get(admin, "/api/overview").mapField("overview")
	last := ov["lastPair"].(map[string]any)
	if last["envName"] != "box1" || last["url"] != "" {
		t.Fatalf("overview lastPair = %v", last)
	}

	// Devices list comes from the agent's session data.
	issued := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	expires := time.Now().UTC().Add(30 * 24 * time.Hour).Truncate(time.Second)
	fa.mu.Lock()
	fa.sessions["box1"] = []protocol.DeviceSession{
		{SessionID: "sess-1", Label: "Test Phone", OS: "iOS", Browser: "Safari", DeviceType: "mobile", Connected: true, IssuedAt: issued, ExpiresAt: expires},
		{SessionID: "sess-2", Label: "Old Laptop", OS: "macOS", Connected: false, IssuedAt: issued, ExpiresAt: expires},
	}
	fa.mu.Unlock()

	devResp := h.get(admin, "/api/devices")
	if devResp.Status != http.StatusOK {
		t.Fatalf("devices status = %d body=%s", devResp.Status, devResp.Body)
	}
	devices := devResp.sliceField("devices")
	if len(devices) != 2 {
		t.Fatalf("devices len = %d: %v", len(devices), devices)
	}
	byID := map[string]map[string]any{}
	for _, raw := range devices {
		dm := raw.(map[string]any)
		byID[dm["id"].(string)] = dm
	}
	phone := byID["sess-1"]
	if phone == nil || phone["label"] != "Test Phone" || phone["envName"] != "box1" || phone["online"] != true || phone["hostOnline"] != true || phone["connected"] != true || phone["stale"] != nil {
		t.Fatalf("unexpected phone device: %v", phone)
	}
	if byID["sess-2"]["online"] != false {
		t.Fatalf("disconnected device marked online: %v", byID["sess-2"])
	}

	// Revoking a session removes it from the agent and the cache.
	rev := h.post(admin, "/api/envs/"+envID+"/devices/sess-1/revoke", nil)
	if rev.Status != http.StatusOK || rev.JSON["revoked"] != true || rev.JSON["ok"] != true {
		t.Fatalf("revoke status=%d body=%s", rev.Status, rev.Body)
	}
	devices = h.get(admin, "/api/devices").sliceField("devices")
	if len(devices) != 1 || devices[0].(map[string]any)["id"] != "sess-2" {
		t.Fatalf("devices after revoke = %v", devices)
	}
	// Revoking an already-gone session is reported as not revoked, not an error.
	again := h.post(admin, "/api/envs/"+envID+"/devices/sess-1/revoke", nil)
	if again.Status != http.StatusOK || again.JSON["revoked"] != false {
		t.Fatalf("revoke gone status=%d body=%s", again.Status, again.Body)
	}

	// Stopping an env updates desired state and blocks pairing.
	stop := h.patch(admin, "/api/envs/"+envID, map[string]any{"desiredRunning": false})
	if stop.Status != http.StatusOK {
		t.Fatalf("stop env status = %d body=%s", stop.Status, stop.Body)
	}
	h.waitEnv(t, admin, envID, func(m map[string]any) bool { return m["running"] == false && m["online"] == false }, "stopped")
	if r := h.post(admin, "/api/envs/"+envID+"/pair", map[string]any{}); r.Status != http.StatusConflict || !strings.Contains(r.errorText(), "未运行") {
		t.Fatalf("pair stopped env status=%d body=%s", r.Status, r.Body)
	}
	if r := h.patch(admin, "/api/envs/"+envID, map[string]any{"desiredRunning": true}); r.Status != http.StatusOK {
		t.Fatalf("start env status = %d body=%s", r.Status, r.Body)
	}
	h.waitEnv(t, admin, envID, func(m map[string]any) bool { return m["running"] == true && m["online"] == true }, "running again")

	// Disconnecting the host flips env and device state to offline and serves
	// the retry page / JSON error.
	fa.close()
	h.waitHostOnline(t, admin, hostID, false)
	h.waitEnv(t, admin, envID, func(m map[string]any) bool { return m["online"] == false && m["hostOnline"] == false }, "host offline")
	if r := h.post(admin, "/api/envs/"+envID+"/pair", map[string]any{}); r.Status != http.StatusConflict || !strings.Contains(r.errorText(), "主机离线") {
		t.Fatalf("pair offline host status=%d body=%s", r.Status, r.Body)
	}
	if r := h.post(admin, "/api/envs/"+envID+"/devices/sess-2/revoke", nil); r.Status != http.StatusConflict {
		t.Fatalf("revoke offline host status=%d body=%s", r.Status, r.Body)
	}
	page, pageBody := proxyRequest(t, pc, h.ts.URL, http.MethodGet, "/", "box1."+testDomain, "text/html", nil)
	if page.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("offline page status = %d body=%s", page.StatusCode, pageBody)
	}
	if page.Header.Get("Retry-After") != "5" || !strings.Contains(pageBody, "主机当前离线") || !strings.Contains(pageBody, `http-equiv="refresh"`) {
		t.Fatalf("unexpected offline page: headers=%v body=%s", page.Header, pageBody)
	}
	apiResp, apiBody := proxyRequest(t, pc, h.ts.URL, http.MethodGet, "/api/x", "box1."+testDomain, "application/json", nil)
	if apiResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(apiBody, `"error"`) {
		t.Fatalf("offline api status=%d body=%s", apiResp.StatusCode, apiBody)
	}

	// Reconnecting with the same token restores service (and syncs status).
	fa2 := connectFakeAgent(t, h, token, map[string]*fakeBackend{"box1": box1})
	h.waitHostOnline(t, admin, hostID, true)
	h.waitEnv(t, admin, envID, func(m map[string]any) bool { return m["online"] == true && m["running"] == true }, "online after reconnect")
	resp, body = proxyRequest(t, pc, h.ts.URL, http.MethodGet, "/after-reconnect", "box1."+testDomain, "*/*", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "fake-t3 label=box1") {
		t.Fatalf("proxy after reconnect status=%d body=%s", resp.StatusCode, body)
	}
	_ = fa2
}

func TestTunnelAuthAndTokenRotation(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()

	hostResp := h.post(admin, "/api/hosts", map[string]any{"name": "Rotate"})
	hostID := hostResp.mapField("host")["id"].(string)
	oldToken, _ := hostResp.JSON["token"].(string)

	// Missing/invalid tokens are rejected before the websocket upgrade.
	c := h.newClient()
	if r := h.get(c, "/tunnel?version=x"); r.Status != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d body=%s", r.Status, r.Body)
	}
	if r := h.do(c, http.MethodGet, "/tunnel?version=x", nil, map[string]string{"Authorization": "Bearer t3h_invalid"}); r.Status != http.StatusUnauthorized {
		t.Fatalf("invalid token status = %d body=%s", r.Status, r.Body)
	}
	// A valid token without an Upgrade header gets the upgrade error, proving
	// the token was accepted.
	if r := h.do(c, http.MethodGet, "/tunnel?version=x", nil, map[string]string{"Authorization": "Bearer " + oldToken}); r.Status != http.StatusBadRequest {
		t.Fatalf("valid token without upgrade status = %d body=%s", r.Status, r.Body)
	}

	fa := connectFakeAgent(t, h, oldToken, nil)
	h.waitHostOnline(t, admin, hostID, true)

	rotated := h.post(admin, "/api/hosts/"+hostID+"/token", map[string]any{})
	if rotated.Status != http.StatusOK {
		t.Fatalf("rotate token status = %d body=%s", rotated.Status, rotated.Body)
	}
	newToken, _ := rotated.JSON["token"].(string)
	if newToken == "" || newToken == oldToken {
		t.Fatalf("unexpected new token %q", newToken)
	}
	if strings.Contains(string(rotated.Body), "tokenHash") {
		t.Fatalf("token hash leaked: %s", rotated.Body)
	}
	// The live tunnel using the old token is kicked.
	h.waitHostOnline(t, admin, hostID, false)
	// Old token is rejected; new token passes authentication.
	if r := h.do(c, http.MethodGet, "/tunnel?version=x", nil, map[string]string{"Authorization": "Bearer " + oldToken}); r.Status != http.StatusUnauthorized {
		t.Fatalf("old token after rotation status = %d body=%s", r.Status, r.Body)
	}
	if r := h.do(c, http.MethodGet, "/tunnel?version=x", nil, map[string]string{"Authorization": "Bearer " + newToken}); r.Status != http.StatusBadRequest {
		t.Fatalf("new token without upgrade status = %d body=%s", r.Status, r.Body)
	}

	fa.close()
	connectFakeAgent(t, h, newToken, nil)
	h.waitHostOnline(t, admin, hostID, true)
}

func TestTunnelReplacesStaleConnectionForSameHost(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()
	hostResp := h.post(admin, "/api/hosts", map[string]any{"name": "Dup"})
	hostID := hostResp.mapField("host")["id"].(string)
	token, _ := hostResp.JSON["token"].(string)

	fa1 := connectFakeAgent(t, h, token, nil)
	h.waitHostOnline(t, admin, hostID, true)
	fa2 := connectFakeAgent(t, h, token, nil)
	h.waitHostOnline(t, admin, hostID, true)

	// The first connection is closed by the hub when the second registers.
	deadline := time.Now().Add(3 * time.Second)
	closed := false
	for time.Now().Before(deadline) {
		select {
		case <-fa1.sess.CloseChan():
			closed = true
		default:
		}
		if closed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !closed {
		t.Fatal("first tunnel was not closed when the host reconnected")
	}
	h.waitHostOnline(t, admin, hostID, true)
	fa2.close()
	h.waitHostOnline(t, admin, hostID, false)
}
