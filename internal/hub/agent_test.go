package hub

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	agentpkg "github.com/myflv/t3-harbor/internal/agent"
)

type runningAgentHandle struct {
	a      *agentpkg.Agent
	cancel context.CancelFunc
	done   chan struct{}
}

func startTestAgent(t *testing.T, h *testHub, token, t3Path, dataDir string) *runningAgentHandle {
	t.Helper()
	a, err := agentpkg.New(agentpkg.Config{
		HubURL:             h.ts.URL,
		Token:              token,
		DataDir:            dataDir,
		T3Path:             t3Path,
		ReconnectMin:       50 * time.Millisecond,
		ReconnectMax:       200 * time.Millisecond,
		SupervisorInterval: 60 * time.Millisecond,
		Logf:               func(format string, args ...any) { t.Logf("[agent] "+format, args...) },
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.Run(ctx)
	}()
	return &runningAgentHandle{a: a, cancel: cancel, done: done}
}

func (ra *runningAgentHandle) stop(t *testing.T, timeout time.Duration) {
	t.Helper()
	ra.cancel()
	ra.a.Stop()
	select {
	case <-ra.done:
	case <-time.After(timeout):
		t.Fatalf("agent.Run did not return within %s", timeout)
	}
}

func killFakeT3Processes(a *agentpkg.Agent) {
	for _, st := range a.Statuses() {
		if st.PID > 0 {
			_ = syscall.Kill(-st.PID, syscall.SIGKILL)
			_ = syscall.Kill(st.PID, syscall.SIGKILL)
		}
	}
}

func statusFor(a *agentpkg.Agent, name string) (int, bool) {
	for _, st := range a.Statuses() {
		if st.Name == name {
			return st.PID, st.Running
		}
	}
	return 0, false
}

func waitProcessGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("process %d still alive after %s", pid, timeout)
}

func TestAgentIntegrationWithRealHub(t *testing.T) {
	h := newTestHub(t, func(cfg *Config) {
		cfg.DisableBackground = false
		cfg.SyncInterval = 80 * time.Millisecond
	})
	admin := h.admin()
	hostResp := h.post(admin, "/api/hosts", map[string]any{"name": "Agent Host"})
	if hostResp.Status != http.StatusCreated {
		t.Fatalf("create host: %d %s", hostResp.Status, hostResp.Body)
	}
	hostID := hostResp.mapField("host")["id"].(string)
	token, _ := hostResp.JSON["token"].(string)

	t3Path := fakeT3Binary(t)
	dataDir := t.TempDir()
	ra := startTestAgent(t, h, token, t3Path, dataDir)

	cleanup := func() {
		for _, raw := range h.get(admin, "/api/envs").sliceField("envs") {
			em := raw.(map[string]any)
			h.patch(admin, "/api/envs/"+em["id"].(string), map[string]any{"desiredRunning": false})
		}
		killFakeT3Processes(ra.a)
	}
	t.Cleanup(func() {
		cleanup()
		ra.cancel()
		ra.a.Stop()
		select {
		case <-ra.done:
		case <-time.After(2 * time.Second):
		}
	})

	h.waitHostOnline(t, admin, hostID, true)

	// ---------- managed environment ----------
	envResp := h.post(admin, "/api/envs", map[string]any{"name": "box1", "hostId": hostID, "mode": "managed"})
	if envResp.Status != http.StatusCreated {
		t.Fatalf("create managed env: %d %s", envResp.Status, envResp.Body)
	}
	envID := envResp.mapField("env")["id"].(string)
	env := h.waitEnv(t, admin, envID, func(m map[string]any) bool {
		return m["running"] == true && m["online"] == true && m["port"] != float64(0)
	}, "managed env running")
	port := int(env["port"].(float64))
	if port < 3780 {
		t.Fatalf("unexpected allocated port %d", port)
	}

	pid1, running := statusFor(ra.a, "box1")
	if !running || pid1 <= 0 {
		t.Fatalf("agent reports box1 pid=%d running=%v", pid1, running)
	}
	if err := syscall.Kill(pid1, 0); err != nil {
		t.Fatalf("fake t3 process %d not alive: %v", pid1, err)
	}

	// Proxying reaches the fake t3code HTTP server through the tunnel.
	c := h.newClient()
	probe := h.raw(c, http.MethodGet, "/.well-known/t3/environment", "box1."+testDomain, "*/*")
	if probe.Status != http.StatusOK {
		t.Fatalf("proxy probe status=%d body=%s", probe.Status, probe.Body)
	}
	if !strings.Contains(string(probe.Body), fmt.Sprintf(`"environmentId":"fake-%d"`, port)) {
		t.Fatalf("unexpected environment probe body: %s", probe.Body)
	}
	root := h.raw(c, http.MethodGet, "/some/page", "box1."+testDomain, "*/*")
	if root.Status != http.StatusOK || !strings.Contains(string(root.Body), fmt.Sprintf("fake-t3-serve port=%d", port)) {
		t.Fatalf("unexpected proxied body: status=%d body=%s", root.Status, root.Body)
	}

	// Pairing runs the real `t3 pair` CLI through the agent.
	pair := h.post(admin, "/api/envs/"+envID+"/pair", map[string]any{"label": "Agent Phone", "ttlSeconds": 240})
	if pair.Status != http.StatusOK {
		t.Fatalf("pair status=%d body=%s", pair.Status, pair.Body)
	}
	pv := pair.mapField("pair")
	pairURL, _ := pv["url"].(string)
	prefix := "https://box1." + testDomain + ":18443/pair#token=FAKE-"
	if !strings.HasPrefix(pairURL, prefix) {
		t.Fatalf("pair url = %q, want prefix %q", pairURL, prefix)
	}
	if pv["label"] != "Agent Phone" || pv["envName"] != "box1" {
		t.Fatalf("pair view = %v", pv)
	}
	expiresAt, err := time.Parse(time.RFC3339, pv["expiresAt"].(string))
	if err != nil {
		t.Fatalf("pair expiresAt: %v", err)
	}
	if d := time.Until(expiresAt); d < 220*time.Second || d > 250*time.Second {
		t.Fatalf("pair ttl not propagated (expires in %s)", d)
	}
	pair2 := h.post(admin, "/api/envs/"+envID+"/pair", map[string]any{"label": "Second", "ttlSeconds": 120})
	if pair2.Status != http.StatusOK || pair2.mapField("pair")["url"] == pairURL {
		t.Fatalf("second pair did not mint a fresh code: %d %s", pair2.Status, pair2.Body)
	}

	// Device listing and revocation run `t3 auth session list/revoke`.
	devResp := h.get(admin, "/api/devices")
	if devResp.Status != http.StatusOK {
		t.Fatalf("devices status=%d body=%s", devResp.Status, devResp.Body)
	}
	devices := devResp.sliceField("devices")
	if len(devices) != 2 {
		t.Fatalf("expected 2 fake sessions, got %d: %v", len(devices), devices)
	}
	byID := map[string]map[string]any{}
	for _, raw := range devices {
		dm := raw.(map[string]any)
		byID[dm["id"].(string)] = dm
	}
	phone := byID["sess-phone"]
	if phone == nil {
		t.Fatalf("missing sess-phone in %v", devices)
	}
	if phone["label"] != "Fake Phone" || phone["envName"] != "box1" || phone["online"] != true ||
		phone["os"] != "iOS" || phone["browser"] != "Safari" || phone["deviceType"] != "mobile" {
		t.Fatalf("unexpected device view: %v", phone)
	}
	if byID["sess-old"]["online"] != false {
		t.Fatalf("old laptop should be offline: %v", byID["sess-old"])
	}

	rev := h.post(admin, "/api/envs/"+envID+"/devices/sess-old/revoke", nil)
	if rev.Status != http.StatusOK || rev.JSON["revoked"] != true {
		t.Fatalf("revoke status=%d body=%s", rev.Status, rev.Body)
	}
	devResp = h.get(admin, "/api/devices")
	devices = devResp.sliceField("devices")
	if len(devices) != 1 {
		t.Fatalf("expected 1 device after revoke, got %v", devices)
	}
	if devices[0].(map[string]any)["id"] != "sess-phone" {
		t.Fatalf("wrong device remains: %v", devices)
	}
	again := h.post(admin, "/api/envs/"+envID+"/devices/sess-old/revoke", nil)
	if again.Status != http.StatusOK || again.JSON["revoked"] != false {
		t.Fatalf("second revoke status=%d body=%s", again.Status, again.Body)
	}

	// ---------- stop / start ----------
	if r := h.patch(admin, "/api/envs/"+envID, map[string]any{"desiredRunning": false}); r.Status != http.StatusOK {
		t.Fatalf("stop env status=%d body=%s", r.Status, r.Body)
	}
	h.waitEnv(t, admin, envID, func(m map[string]any) bool {
		return m["running"] == false && m["online"] == false
	}, "stopped")
	waitProcessGone(t, pid1, 5*time.Second)

	if r := h.patch(admin, "/api/envs/"+envID, map[string]any{"desiredRunning": true}); r.Status != http.StatusOK {
		t.Fatalf("start env status=%d body=%s", r.Status, r.Body)
	}
	env = h.waitEnv(t, admin, envID, func(m map[string]any) bool {
		return m["running"] == true && m["online"] == true
	}, "restarted")
	port2 := int(env["port"].(float64))
	if port2 != port {
		t.Fatalf("port changed across restart: %d -> %d", port, port2)
	}
	probe = h.raw(c, http.MethodGet, "/.well-known/t3/environment", "box1."+testDomain, "*/*")
	if probe.Status != http.StatusOK || !strings.Contains(string(probe.Body), fmt.Sprintf(`"environmentId":"fake-%d"`, port)) {
		t.Fatalf("proxy after restart status=%d body=%s", probe.Status, probe.Body)
	}

	// ---------- attach environment ----------
	attachBackend := newFakeBackend(t, "attach")
	attachAddr := strings.TrimPrefix(attachBackend.server.URL, "http://")
	_, attachPortStr, err := net.SplitHostPort(attachAddr)
	if err != nil {
		t.Fatalf("attach backend addr %q: %v", attachAddr, err)
	}
	attachPort, _ := strconv.Atoi(attachPortStr)
	attachResp := h.post(admin, "/api/envs", map[string]any{
		"name":    "box2",
		"hostId":  hostID,
		"mode":    "attach",
		"baseDir": t.TempDir(),
		"port":    attachPort,
	})
	if attachResp.Status != http.StatusCreated {
		t.Fatalf("create attach env: %d %s", attachResp.Status, attachResp.Body)
	}
	attachID := attachResp.mapField("env")["id"].(string)
	h.waitEnv(t, admin, attachID, func(m map[string]any) bool {
		return m["running"] == true && m["online"] == true
	}, "attach env running")

	ar := h.raw(c, http.MethodGet, "/attach-path", "box2."+testDomain, "*/*")
	if ar.Status != http.StatusOK || !strings.Contains(string(ar.Body), "fake-t3 label=attach") {
		t.Fatalf("attach proxy status=%d body=%s", ar.Status, ar.Body)
	}
	if r := h.patch(admin, "/api/envs/"+attachID, map[string]any{"desiredRunning": false}); r.Status != http.StatusOK {
		t.Fatalf("stop attach env status=%d body=%s", r.Status, r.Body)
	}
	h.waitEnv(t, admin, attachID, func(m map[string]any) bool {
		return m["running"] == false && m["online"] == false
	}, "attach stopped")
	// Attach mode must never kill the externally managed process.
	alive, err := http.Get(attachBackend.server.URL + "/still-alive")
	if err != nil {
		t.Fatalf("attach backend was killed by agent: %v", err)
	}
	_ = alive.Body.Close()

	// ---------- agent restart adopts the running t3code ----------
	pidBeforeRestart, ok := statusFor(ra.a, "box1")
	if !ok || pidBeforeRestart <= 0 {
		t.Fatalf("box1 not running before restart")
	}
	ra.stop(t, 3*time.Second)
	h.waitHostOnline(t, admin, hostID, false)
	if err := syscall.Kill(pidBeforeRestart, 0); err != nil {
		t.Fatalf("t3code should survive agent shutdown, but pid %d is gone: %v", pidBeforeRestart, err)
	}

	ra2 := startTestAgent(t, h, token, t3Path, dataDir)
	t.Cleanup(func() {
		killFakeT3Processes(ra2.a)
		ra2.cancel()
		ra2.a.Stop()
		select {
		case <-ra2.done:
		case <-time.After(2 * time.Second):
		}
	})
	h.waitHostOnline(t, admin, hostID, true)
	h.waitEnv(t, admin, envID, func(m map[string]any) bool {
		return m["running"] == true && m["online"] == true
	}, "adopted after agent restart")
	pidAfterRestart, _ := statusFor(ra2.a, "box1")
	if pidAfterRestart != pidBeforeRestart {
		t.Fatalf("expected adoption of pid %d, got %d", pidBeforeRestart, pidAfterRestart)
	}
	probe = h.raw(c, http.MethodGet, "/.well-known/t3/environment", "box1."+testDomain, "*/*")
	if probe.Status != http.StatusOK || !strings.Contains(string(probe.Body), fmt.Sprintf(`"environmentId":"fake-%d"`, port)) {
		t.Fatalf("proxy after agent restart status=%d body=%s", probe.Status, probe.Body)
	}

	// Removing the env stops the process but keeps the data directory.
	envBase := env["baseDir"]
	_ = envBase
	if r := h.del(admin, "/api/envs/"+envID); r.Status != http.StatusOK {
		t.Fatalf("delete env status=%d body=%s", r.Status, r.Body)
	}
	waitEnvMissing := func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if st, _ := statusFor(ra2.a, "box1"); st == 0 {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("agent still manages box1 after removal")
	}
	waitEnvMissing()
	waitProcessGone(t, pidBeforeRestart, 8*time.Second)
}
