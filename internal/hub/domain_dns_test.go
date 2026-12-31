package hub

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDomainSchemeAndDNSApply(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()

	// Validation.
	bad := []map[string]any{
		{"domain": "t3.100172.xyz", "publicPort": 7443, "scheme": "ftp"},
		{"domain": "t3.100172.xyz", "publicPort": 7443, "ipv4": "999.1.1.1"},
		{"domain": "t3.100172.xyz", "publicPort": 7443, "ipv6": "203.0.113.10"},
	}
	for _, body := range bad {
		if r := h.put(admin, "/api/settings/domain", body); r.Status != http.StatusBadRequest {
			t.Fatalf("invalid domain settings %v = %d %s", body, r.Status, r.Body)
		}
	}

	// Save domain + scheme http + IPs.
	r := h.put(admin, "/api/settings/domain", map[string]any{
		"domain": "t3.100172.xyz", "publicPort": 7443, "scheme": "http",
		"ipv4": "203.0.113.10", "ipv6": "2001:db8::10",
	})
	if r.Status != http.StatusOK {
		t.Fatalf("save domain = %d %s", r.Status, r.Body)
	}
	sv := r.mapField("settings")
	if sv["domain"] != "t3.100172.xyz" || sv["scheme"] != "http" || sv["ipv4"] != "203.0.113.10" || sv["ipv6"] != "2001:db8::10" {
		t.Fatalf("settings = %s", r.Body)
	}
	if sv["consoleUrl"] != "http://connect.t3.100172.xyz:7443" || sv["envExample"] != "http://box1.t3.100172.xyz:7443" {
		t.Fatalf("http urls = %v / %v", sv["consoleUrl"], sv["envExample"])
	}
	me := h.get(admin, "/api/auth/me")
	if meta := me.mapField("meta"); meta["scheme"] != "http" || meta["consoleUrl"] != "http://connect.t3.100172.xyz:7443" {
		t.Fatalf("meta = %v", meta)
	}

	// Switching to https changes generated URLs; IPs persist across partial updates.
	if r := h.put(admin, "/api/settings/domain", map[string]any{"domain": "t3.100172.xyz", "publicPort": 7443, "scheme": "https"}); r.Status != http.StatusOK {
		t.Fatalf("switch scheme = %d %s", r.Status, r.Body)
	}
	if r := h.put(admin, "/api/settings/domain", map[string]any{"domain": "t3.100172.xyz", "publicPort": 7443}); r.Status != http.StatusOK {
		t.Fatalf("partial update = %d %s", r.Status, r.Body)
	}
	sv = h.get(admin, "/api/settings").mapField("settings")
	if sv["scheme"] != "https" || sv["ipv4"] != "203.0.113.10" || sv["ipv6"] != "2001:db8::10" || sv["consoleUrl"] != "https://connect.t3.100172.xyz:7443" {
		t.Fatalf("https settings = %v", sv)
	}

	// Applying DNS records needs a configured provider.
	if r := h.post(admin, "/api/settings/dns/apply", map[string]any{}); r.Status != http.StatusBadRequest || !strings.Contains(r.errorText(), "DNS 服务商") {
		t.Fatalf("apply without provider = %d %s", r.Status, r.Body)
	}

	// Configure the hook provider and apply all four records.
	dir := t.TempDir()
	logPath := filepath.Join(dir, "hook.log")
	scriptPath := filepath.Join(dir, "hook.sh")
	script := "#!/bin/sh\nprintf '%s|%s|%s|%s\\n' \"$T3HARBOR_DNS_ACTION\" \"$T3HARBOR_DNS_FQDN\" \"$T3HARBOR_DNS_VALUE\" \"$T3HARBOR_DNS_TYPE\" >> " + logPath + "\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	hookCmd := "sh " + scriptPath
	if r := h.put(admin, "/api/settings/acme", map[string]any{
		"provider": "hook", "email": "ops@example.test", "autoRenew": false, "hookCommand": hookCmd,
	}); r.Status != http.StatusOK {
		t.Fatalf("save acme = %d %s", r.Status, r.Body)
	}
	r = h.post(admin, "/api/settings/dns/apply", map[string]any{})
	if r.Status != http.StatusOK {
		t.Fatalf("apply = %d %s", r.Status, r.Body)
	}
	if r.JSON["ok"] != true {
		t.Fatalf("apply result = %s", r.Body)
	}
	records := r.sliceField("records")
	if len(records) != 4 {
		t.Fatalf("apply records = %s", r.Body)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"upsert|connect.t3.100172.xyz|203.0.113.10|A",
		"upsert|*.t3.100172.xyz|203.0.113.10|A",
		"upsert|connect.t3.100172.xyz|2001:db8::10|AAAA",
		"upsert|*.t3.100172.xyz|2001:db8::10|AAAA",
	}
	if len(got) != len(want) {
		t.Fatalf("hook calls = %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("hook call %d = %q, want %q", i, got[i], want[i])
		}
	}

	// Access check lists the expected records and the scheme.
	chk := h.post(admin, "/api/settings/check", map[string]any{})
	if chk.Status != http.StatusOK {
		t.Fatalf("check = %d %s", chk.Status, chk.Body)
	}
	check := chk.mapField("check")
	if check["scheme"] != "https" {
		t.Fatalf("check scheme = %v", check)
	}
	checkRecords, _ := check["records"].([]any)
	if len(checkRecords) != 4 {
		t.Fatalf("check records = %v", check["records"])
	}
	first, _ := checkRecords[0].(map[string]any)
	if first["fqdn"] != "connect.t3.100172.xyz" || first["type"] != "A" || first["value"] != "203.0.113.10" {
		t.Fatalf("first check record = %v", first)
	}

	// A failing provider reports per-record errors and audits a failure.
	if r := h.put(admin, "/api/settings/acme", map[string]any{
		"provider": "hook", "email": "ops@example.test", "hookCommand": "exit 1",
	}); r.Status != http.StatusOK {
		t.Fatalf("update acme = %d %s", r.Status, r.Body)
	}
	fail := h.post(admin, "/api/settings/dns/apply", map[string]any{})
	if fail.Status != http.StatusOK || fail.JSON["ok"] != false {
		t.Fatalf("failing apply = %d %s", fail.Status, fail.Body)
	}
	for _, raw := range fail.sliceField("records") {
		rec, _ := raw.(map[string]any)
		if rec["ok"] == true || rec["error"] == "" {
			t.Fatalf("record should fail: %v", rec)
		}
	}
	audit := h.get(admin, "/api/audit?limit=50")
	if !strings.Contains(string(audit.Body), "写入 DNS 解析记录") || !strings.Contains(string(audit.Body), "部分失败") {
		t.Fatalf("audit missing dns apply: %s", audit.Body)
	}

	// Members cannot touch domain/DNS settings.
	member := h.createUser(admin, "dnsmember", "DNS Member", "member-pass-123", RoleMember)
	_ = member
	mc := h.newClient()
	h.requireLogin(mc, "dnsmember", "member-pass-123")
	if r := h.post(mc, "/api/settings/dns/apply", map[string]any{}); r.Status != http.StatusForbidden {
		t.Fatalf("member apply = %d", r.Status)
	}
}
