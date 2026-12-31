package hub

import (
	"net/http"
	"strings"
	"testing"
)

func TestFirstRunSetupWizard(t *testing.T) {
	h := newTestHub(t, func(c *Config) { c.AdminPassword = "" })
	anon := h.newClient()

	if !h.srv.SetupRequired() {
		t.Fatal("fresh hub without --admin-password should require setup")
	}
	r := h.get(anon, "/api/setup")
	if r.Status != http.StatusOK || r.JSON["required"] != true {
		t.Fatalf("GET /api/setup = %d %s", r.Status, r.Body)
	}
	if r := h.get(anon, "/api/auth/me"); r.Status != http.StatusUnauthorized {
		t.Fatalf("me before setup = %d", r.Status)
	}
	if r := h.get(anon, "/api/hosts"); r.Status != http.StatusUnauthorized {
		t.Fatalf("hosts before setup = %d", r.Status)
	}

	// Validation errors.
	cases := []map[string]any{
		{"username": "ab", "password": "root-pass-1234"},
		{"username": "Root User", "password": "root-pass-1234"},
		{"username": "root", "password": "short"},
	}
	for _, body := range cases {
		if r := h.post(anon, "/api/setup", body); r.Status != http.StatusBadRequest {
			t.Fatalf("invalid setup %v = %d %s", body, r.Status, r.Body)
		}
	}

	admin := h.newClient()
	r = h.post(admin, "/api/setup", map[string]any{
		"name":     "Root Admin",
		"username": "Root",
		"password": "root-pass-1234",
	})
	if r.Status != http.StatusOK {
		t.Fatalf("setup = %d %s", r.Status, r.Body)
	}
	user := r.mapField("user")
	if user == nil || user["username"] != "root" || user["role"] != "admin" || user["name"] != "Root Admin" {
		t.Fatalf("setup user = %s", r.Body)
	}
	if r.mapField("meta") == nil {
		t.Fatalf("setup meta missing: %s", r.Body)
	}
	// The setup call signs the new admin in.
	me := h.get(admin, "/api/auth/me")
	if me.Status != http.StatusOK || me.mapField("user")["username"] != "root" {
		t.Fatalf("me after setup = %d %s", me.Status, me.Body)
	}
	// Admin APIs work immediately.
	if r := h.get(admin, "/api/settings"); r.Status != http.StatusOK {
		t.Fatalf("settings after setup = %d %s", r.Status, r.Body)
	}

	// Setup is closed once an account exists.
	if h.srv.SetupRequired() {
		t.Fatal("setup should be complete after creating admin")
	}
	if r := h.get(h.newClient(), "/api/setup"); r.Status != http.StatusOK || r.JSON["required"] != false {
		t.Fatalf("setup status after init = %d %s", r.Status, r.Body)
	}
	if r := h.post(h.newClient(), "/api/setup", map[string]any{"username": "other", "password": "other-pass-1234"}); r.Status != http.StatusConflict {
		t.Fatalf("second setup = %d %s", r.Status, r.Body)
	}

	// Normal login works with the account created by the wizard.
	other := h.newClient()
	h.requireLogin(other, "root", "root-pass-1234")

	// Audit trail records the initialization.
	audit := h.get(admin, "/api/audit?limit=50")
	if !strings.Contains(string(audit.Body), "初始化管理员账号") {
		t.Fatalf("audit missing setup entry: %s", audit.Body)
	}
}

func TestExplicitAdminPasswordSkipsSetup(t *testing.T) {
	h := newTestHub(t, nil)
	if h.srv.SetupRequired() {
		t.Fatal("hub with --admin-password should already be initialized")
	}
	r := h.get(h.newClient(), "/api/setup")
	if r.Status != http.StatusOK || r.JSON["required"] != false {
		t.Fatalf("setup status = %d %s", r.Status, r.Body)
	}
	if r := h.post(h.newClient(), "/api/setup", map[string]any{"username": "root", "password": "root-pass-1234"}); r.Status != http.StatusConflict {
		t.Fatalf("setup on initialized hub = %d %s", r.Status, r.Body)
	}
	h.requireLogin(h.newClient(), testAdminUser, testAdminPass)
}
