package hub

import (
	"net/http"
	"strings"
	"testing"
)

func TestEnvValidationLifecycleAndAudit(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()

	hostResp := h.post(admin, "/api/hosts", map[string]any{"name": "Home Server"})
	if hostResp.Status != http.StatusCreated {
		t.Fatalf("create host: %d %s", hostResp.Status, hostResp.Body)
	}
	hostID := hostResp.mapField("host")["id"].(string)

	badCases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"missing name", map[string]any{"hostId": hostID, "mode": "managed"}, "请填写环境名称"},
		{"bad name", map[string]any{"name": "-bad", "hostId": hostID, "mode": "managed"}, "环境名称"},
		{"reserved name", map[string]any{"name": "connect", "hostId": hostID, "mode": "managed"}, "保留"},
		{"bad mode", map[string]any{"name": "box1", "hostId": hostID, "mode": "docker"}, "运行模式"},
		{"attach no port", map[string]any{"name": "box1", "hostId": hostID, "mode": "attach", "baseDir": "/tmp/x"}, "端口"},
		{"attach no baseDir", map[string]any{"name": "box1", "hostId": hostID, "mode": "attach", "port": 3773}, "base-dir"},
		{"managed bad port", map[string]any{"name": "box1", "hostId": hostID, "mode": "managed", "port": 70000}, "端口"},
		{"unknown host", map[string]any{"name": "box1", "hostId": "hst_missing", "mode": "managed"}, "主机"},
	}
	for _, tc := range badCases {
		r := h.post(admin, "/api/envs", tc.body)
		if r.Status != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body=%s", tc.name, r.Status, r.Body)
		}
		if !strings.Contains(r.errorText(), tc.want) {
			t.Fatalf("%s: error = %q, want substring %q", tc.name, r.errorText(), tc.want)
		}
	}

	created := h.post(admin, "/api/envs", map[string]any{"name": "box1", "hostId": hostID, "mode": "managed"})
	if created.Status != http.StatusCreated {
		t.Fatalf("create env: %d %s", created.Status, created.Body)
	}
	env := created.mapField("env")
	envID := env["id"].(string)
	if env["url"] != "https://box1."+testDomain+":18443" || env["addr"] != "box1."+testDomain {
		t.Fatalf("unexpected env addressing: %v", env)
	}
	if env["desiredRunning"] != true || env["online"] != false || env["running"] != false || env["hostOnline"] != false {
		t.Fatalf("unexpected env state: %v", env)
	}

	if r := h.post(admin, "/api/envs", map[string]any{"name": "box1", "hostId": hostID, "mode": "managed"}); r.Status != http.StatusConflict {
		t.Fatalf("duplicate env status = %d body=%s", r.Status, r.Body)
	}

	attach := h.post(admin, "/api/envs", map[string]any{"name": "box2", "hostId": hostID, "mode": "attach", "baseDir": "/tmp/t3", "port": 3773})
	if attach.Status != http.StatusCreated {
		t.Fatalf("create attach env: %d %s", attach.Status, attach.Body)
	}
	if attach.mapField("env")["mode"] != "attach" {
		t.Fatalf("attach env = %v", attach.mapField("env"))
	}
	envs := h.get(admin, "/api/envs").sliceField("envs")
	if len(envs) != 2 {
		t.Fatalf("envs len = %d, want 2", len(envs))
	}

	// Pairing is refused while the host has no tunnel.
	pair := h.post(admin, "/api/envs/"+envID+"/pair", map[string]any{"label": "Phone"})
	if pair.Status != http.StatusConflict || !strings.Contains(pair.errorText(), "主机离线") {
		t.Fatalf("pair offline status=%d body=%s", pair.Status, pair.Body)
	}

	// Overview counts and alerts for the offline host.
	ov := h.get(admin, "/api/overview").mapField("overview")
	counts := ov["counts"].(map[string]any)
	if counts["envs"] != float64(2) || counts["hosts"] != float64(1) || counts["envsOnline"] != float64(0) || counts["hostsOnline"] != float64(0) {
		t.Fatalf("overview counts = %v", counts)
	}
	alerts := ov["alerts"].([]any)
	foundHostAlert := false
	for _, raw := range alerts {
		a := raw.(map[string]any)
		if a["tone"] == "warn" && strings.Contains(a["title"].(string), "主机离线：Home Server") {
			foundHostAlert = true
		}
	}
	if !foundHostAlert {
		t.Fatalf("expected offline host alert, got %v", alerts)
	}

	// Start/stop desired state.
	if r := h.patch(admin, "/api/envs/"+envID, map[string]any{}); r.Status != http.StatusBadRequest {
		t.Fatalf("patch without desiredRunning status = %d", r.Status)
	}
	stop := h.patch(admin, "/api/envs/"+envID, map[string]any{"desiredRunning": false})
	if stop.Status != http.StatusOK || stop.mapField("env")["desiredRunning"] != false {
		t.Fatalf("stop env status=%d body=%s", stop.Status, stop.Body)
	}
	start := h.patch(admin, "/api/envs/"+envID, map[string]any{"desiredRunning": true})
	if start.Status != http.StatusOK || start.mapField("env")["desiredRunning"] != true {
		t.Fatalf("start env status=%d body=%s", start.Status, start.Body)
	}

	// Update runs on another host are not possible; unknown ids 404.
	if r := h.patch(admin, "/api/envs/env_missing", map[string]any{"desiredRunning": true}); r.Status != http.StatusNotFound {
		t.Fatalf("unknown env patch status = %d", r.Status)
	}

	// Remove one env, then confirm it is gone and the rest remain.
	if r := h.del(admin, "/api/envs/"+envID); r.Status != http.StatusOK {
		t.Fatalf("delete env status = %d body=%s", r.Status, r.Body)
	}
	envs = h.get(admin, "/api/envs").sliceField("envs")
	if len(envs) != 1 || envs[0].(map[string]any)["name"] != "box2" {
		t.Fatalf("envs after delete = %v", envs)
	}
	if r := h.post(admin, "/api/envs/"+envID+"/pair", map[string]any{}); r.Status != http.StatusNotFound {
		t.Fatalf("pair deleted env status = %d", r.Status)
	}

	// Removing the host cascades its remaining environments.
	if r := h.del(admin, "/api/hosts/"+hostID); r.Status != http.StatusOK {
		t.Fatalf("delete host status = %d body=%s", r.Status, r.Body)
	}
	if envs = h.get(admin, "/api/envs").sliceField("envs"); len(envs) != 0 {
		t.Fatalf("envs survived host deletion: %v", envs)
	}

	// Audit trail contains lifecycle entries.
	audit := h.get(admin, "/api/audit?limit=200")
	body := string(audit.Body)
	for _, want := range []string{"创建环境", "停止环境", "启动环境", "移除环境"} {
		if !strings.Contains(body, want) {
			t.Fatalf("audit missing %q: %s", want, body)
		}
	}
}

func TestDeviceRevokeUnknownAndOffline(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()
	hostResp := h.post(admin, "/api/hosts", map[string]any{"name": "Box"})
	hostID := hostResp.mapField("host")["id"].(string)
	envResp := h.post(admin, "/api/envs", map[string]any{"name": "box1", "hostId": hostID, "mode": "managed"})
	envID := envResp.mapField("env")["id"].(string)

	if r := h.post(admin, "/api/envs/"+envID+"/devices/sess-1/revoke", nil); r.Status != http.StatusConflict {
		t.Fatalf("revoke with offline host status = %d body=%s", r.Status, r.Body)
	}
	if r := h.get(admin, "/api/devices"); r.Status != http.StatusOK || len(r.sliceField("devices")) != 0 {
		t.Fatalf("devices status=%d body=%s", r.Status, r.Body)
	}
}
