package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestLoginSessionAndPasswordChange(t *testing.T) {
	h := newTestHub(t, nil)
	c := h.newClient()

	if r := h.get(c, "/api/auth/me"); r.Status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated me status = %d", r.Status)
	}

	bad := h.login(c, testAdminUser, "wrong-password")
	if bad.Status != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d body=%s", bad.Status, bad.Body)
	}
	if !strings.Contains(bad.errorText(), "账号或密码不正确") {
		t.Fatalf("unexpected error: %q", bad.errorText())
	}

	ok := h.login(c, testAdminUser, testAdminPass)
	if ok.Status != http.StatusOK {
		t.Fatalf("login status = %d body=%s", ok.Status, ok.Body)
	}
	user := ok.mapField("user")
	if user["username"] != testAdminUser || user["role"] != RoleAdmin || user["self"] != true {
		t.Fatalf("unexpected user: %v", user)
	}
	if _, leaked := user["passwordHash"]; leaked {
		t.Fatalf("password hash leaked: %v", user)
	}
	meta := ok.mapField("meta")
	if meta["domain"] != testDomain || meta["tlsMode"] != "selfsigned" {
		t.Fatalf("unexpected meta: %v", meta)
	}
	if meta["consoleUrl"] != "https://connect."+testDomain+":18443" {
		t.Fatalf("consoleUrl = %v", meta["consoleUrl"])
	}
	if meta["envExample"] != "https://box1."+testDomain+":18443" || meta["hasDomain"] != true {
		t.Fatalf("envExample/hasDomain = %v/%v", meta["envExample"], meta["hasDomain"])
	}

	cookies := ok.Header.Values("Set-Cookie")
	var sessionCookie string
	for _, ck := range cookies {
		if strings.HasPrefix(ck, sessionCookieName+"=") {
			sessionCookie = ck
		}
	}
	if sessionCookie == "" {
		t.Fatalf("missing session cookie in %v", cookies)
	}
	if !strings.Contains(sessionCookie, "HttpOnly") || !strings.Contains(sessionCookie, "SameSite=Lax") || !strings.Contains(sessionCookie, "Max-Age=2592000") {
		t.Fatalf("unexpected cookie attributes: %q", sessionCookie)
	}
	if strings.Contains(sessionCookie, "Secure") {
		t.Fatalf("plain HTTP request must not set Secure cookie: %q", sessionCookie)
	}

	me := h.get(c, "/api/auth/me")
	if me.Status != http.StatusOK || me.mapField("user")["username"] != testAdminUser {
		t.Fatalf("me status=%d body=%s", me.Status, me.Body)
	}

	// A second login creates another independent session.
	c2 := h.newClient()
	h.requireLogin(c2, testAdminUser, testAdminPass)
	if r := h.get(c2, "/api/auth/me"); r.Status != http.StatusOK {
		t.Fatalf("second client me status = %d", r.Status)
	}

	if r := h.post(c, "/api/auth/password", map[string]any{"currentPassword": "nope", "newPassword": "new-admin-pass-1"}); r.Status != http.StatusForbidden {
		t.Fatalf("wrong current password status = %d body=%s", r.Status, r.Body)
	}
	if r := h.post(c, "/api/auth/password", map[string]any{"currentPassword": testAdminPass, "newPassword": "short"}); r.Status != http.StatusBadRequest {
		t.Fatalf("weak password status = %d body=%s", r.Status, r.Body)
	}
	if r := h.post(c, "/api/auth/password", map[string]any{"currentPassword": testAdminPass, "newPassword": testAdminPass}); r.Status != http.StatusBadRequest {
		t.Fatalf("same password status = %d body=%s", r.Status, r.Body)
	}
	if r := h.post(c, "/api/auth/password", map[string]any{"currentPassword": testAdminPass, "newPassword": "new-admin-pass-1"}); r.Status != http.StatusOK {
		t.Fatalf("change password status = %d body=%s", r.Status, r.Body)
	}

	// The session that changed the password stays valid; the other one is revoked.
	if r := h.get(c, "/api/auth/me"); r.Status != http.StatusOK {
		t.Fatalf("current session invalidated: %d", r.Status)
	}
	if r := h.get(c2, "/api/auth/me"); r.Status != http.StatusUnauthorized {
		t.Fatalf("other session survived password change: %d", r.Status)
	}
	if r := h.login(h.newClient(), testAdminUser, testAdminPass); r.Status != http.StatusUnauthorized {
		t.Fatalf("old password still works: %d", r.Status)
	}
	c3 := h.newClient()
	h.requireLogin(c3, testAdminUser, "new-admin-pass-1")

	// Logout invalidates the session cookie server-side.
	if r := h.post(c, "/api/auth/logout", map[string]any{}); r.Status != http.StatusOK {
		t.Fatalf("logout status = %d body=%s", r.Status, r.Body)
	}
	if r := h.get(c, "/api/auth/me"); r.Status != http.StatusUnauthorized {
		t.Fatalf("session valid after logout: %d", r.Status)
	}
	if r := h.get(c3, "/api/auth/me"); r.Status != http.StatusOK {
		t.Fatalf("unrelated session affected by logout: %d", r.Status)
	}
}

func TestAccountLockoutAndDisabledLogin(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()
	h.createUser(admin, "locky", "Locky", "locky-pass-123", RoleMember)

	client := h.newClient()
	headers := map[string]string{"X-Forwarded-For": "198.51.100.7"}
	for i := 0; i < maxFailedLogins; i++ {
		r := h.do(client, http.MethodPost, "/api/auth/login",
			map[string]any{"username": "locky", "password": "bad-password"}, headers)
		if r.Status != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d body=%s", i+1, r.Status, r.Body)
		}
	}
	locked := h.do(client, http.MethodPost, "/api/auth/login",
		map[string]any{"username": "locky", "password": "locky-pass-123"}, headers)
	if locked.Status != http.StatusTooManyRequests {
		t.Fatalf("locked login status = %d body=%s", locked.Status, locked.Body)
	}
	if !strings.Contains(locked.errorText(), "锁定") {
		t.Fatalf("unexpected lock error: %q", locked.errorText())
	}

	// Clear the lock the way an admin/time passing would, then verify the
	// account and the disabled check.
	u, err := h.srv.Store().GetUserByUsername("locky")
	if err != nil {
		t.Fatal(err)
	}
	u.FailedLogins = 0
	u.LockedUntil = nil
	if err := h.srv.Store().UpdateUser(u); err != nil {
		t.Fatal(err)
	}
	if r := h.do(client, http.MethodPost, "/api/auth/login",
		map[string]any{"username": "locky", "password": "locky-pass-123"}, headers); r.Status != http.StatusOK {
		t.Fatalf("login after unlock status = %d body=%s", r.Status, r.Body)
	}

	dis := h.patch(admin, "/api/users/"+u.ID, map[string]any{"disabled": true})
	if dis.Status != http.StatusOK || dis.mapField("user")["disabled"] != true {
		t.Fatalf("disable status=%d body=%s", dis.Status, dis.Body)
	}
	blocked := h.do(h.newClient(), http.MethodPost, "/api/auth/login",
		map[string]any{"username": "locky", "password": "locky-pass-123"},
		map[string]string{"X-Forwarded-For": "198.51.100.8"})
	if blocked.Status != http.StatusForbidden {
		t.Fatalf("disabled login status = %d body=%s", blocked.Status, blocked.Body)
	}
	if !strings.Contains(blocked.errorText(), "停用") {
		t.Fatalf("unexpected disabled error: %q", blocked.errorText())
	}
}

func TestLoginRateLimitPerIP(t *testing.T) {
	h := newTestHub(t, nil)
	c := h.newClient()
	headers := map[string]string{"X-Forwarded-For": "203.0.113.50"}
	var last *apiResponse
	for i := 0; i < 30; i++ {
		last = h.do(c, http.MethodPost, "/api/auth/login",
			map[string]any{"username": "nobody", "password": "whatever"}, headers)
		if last.Status != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d body=%s", i+1, last.Status, last.Body)
		}
	}
	blocked := h.do(c, http.MethodPost, "/api/auth/login",
		map[string]any{"username": "nobody", "password": "whatever"}, headers)
	if blocked.Status != http.StatusTooManyRequests {
		t.Fatalf("rate limited status = %d body=%s", blocked.Status, blocked.Body)
	}
	// A different client IP is unaffected.
	other := h.do(c, http.MethodPost, "/api/auth/login",
		map[string]any{"username": "nobody", "password": "whatever"},
		map[string]string{"X-Forwarded-For": "203.0.113.51"})
	if other.Status != http.StatusUnauthorized {
		t.Fatalf("other ip status = %d", other.Status)
	}
}

func TestUserManagementAndTenancy(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()

	// Validation.
	if r := h.post(admin, "/api/users", map[string]any{"username": "x", "name": "X", "password": "valid-pass-123", "role": "member"}); r.Status != http.StatusBadRequest {
		t.Fatalf("short username status = %d body=%s", r.Status, r.Body)
	}
	if r := h.post(admin, "/api/users", map[string]any{"username": "alice", "name": "Alice", "password": "short", "role": "member"}); r.Status != http.StatusBadRequest {
		t.Fatalf("short password status = %d body=%s", r.Status, r.Body)
	}
	if r := h.post(admin, "/api/users", map[string]any{"username": "alice", "name": "Alice", "password": "alice-pass-1", "role": "owner"}); r.Status != http.StatusBadRequest {
		t.Fatalf("bad role status = %d body=%s", r.Status, r.Body)
	}

	alice := h.createUser(admin, "alice", "Alice", "alice-pass-1", RoleMember)
	bob := h.createUser(admin, "bob", "Bob", "bob-pass-123", RoleMember)
	if alice["role"] != RoleMember {
		t.Fatalf("unexpected alice: %v", alice)
	}
	if self, ok := alice["self"]; ok && self != false {
		t.Fatalf("new user marked as self: %v", alice)
	}
	if r := h.post(admin, "/api/users", map[string]any{"username": "alice", "name": "Alice2", "password": "alice-pass-2", "role": "member"}); r.Status != http.StatusConflict {
		t.Fatalf("duplicate username status = %d body=%s", r.Status, r.Body)
	}

	// Self-protection rules for the signed-in admin.
	self := h.get(admin, "/api/auth/me").mapField("user")
	adminID := self["id"].(string)
	if r := h.patch(admin, "/api/users/"+adminID, map[string]any{"disabled": true}); r.Status != http.StatusBadRequest {
		t.Fatalf("disable self status = %d body=%s", r.Status, r.Body)
	}
	if r := h.patch(admin, "/api/users/"+adminID, map[string]any{"role": RoleMember}); r.Status != http.StatusBadRequest {
		t.Fatalf("demote self status = %d body=%s", r.Status, r.Body)
	}
	if r := h.del(admin, "/api/users/"+adminID); r.Status != http.StatusBadRequest {
		t.Fatalf("delete self status = %d body=%s", r.Status, r.Body)
	}
	if r := h.post(admin, "/api/users/"+adminID+"/password", map[string]any{}); r.Status != http.StatusBadRequest {
		t.Fatalf("reset own password status = %d body=%s", r.Status, r.Body)
	}

	// A second admin can be demoted by the first one; last-admin guard holds
	// when only one active admin remains (covered by self-protection above).
	admin2 := h.createUser(admin, "admin2", "Second Admin", "second-admin-1", RoleAdmin)
	demoted := h.patch(admin, "/api/users/"+admin2["id"].(string), map[string]any{"role": RoleMember})
	if demoted.Status != http.StatusOK || demoted.mapField("user")["role"] != RoleMember {
		t.Fatalf("demote second admin status=%d body=%s", demoted.Status, demoted.Body)
	}

	// Alice (member) can manage hosts/environments but not admin-only APIs.
	aliceClient := h.newClient()
	h.requireLogin(aliceClient, "alice", "alice-pass-1")
	for _, path := range []string{"/api/users", "/api/settings"} {
		if r := h.get(aliceClient, path); r.Status != http.StatusForbidden {
			t.Fatalf("member GET %s status = %d body=%s", path, r.Status, r.Body)
		}
	}
	if r := h.put(aliceClient, "/api/settings/domain", map[string]any{"domain": "evil.test"}); r.Status != http.StatusForbidden {
		t.Fatalf("member domain update status = %d", r.Status)
	}

	hostResp := h.post(aliceClient, "/api/hosts", map[string]any{"name": "Alice Laptop"})
	if hostResp.Status != http.StatusCreated {
		t.Fatalf("alice create host status = %d body=%s", hostResp.Status, hostResp.Body)
	}
	hostToken, _ := hostResp.JSON["token"].(string)
	if !strings.HasPrefix(hostToken, "t3h_") || len(hostToken) < 20 {
		t.Fatalf("unexpected host token: %q", hostToken)
	}
	host := hostResp.mapField("host")
	hostID := host["id"].(string)
	if host["ownerId"] != alice["id"] {
		t.Fatalf("host owner = %v, want %v", host["ownerId"], alice["id"])
	}

	envResp := h.post(aliceClient, "/api/envs", map[string]any{"name": "alicebox", "hostId": hostID, "mode": "managed"})
	if envResp.Status != http.StatusCreated {
		t.Fatalf("alice create env status = %d body=%s", envResp.Status, envResp.Body)
	}
	aliceEnv := envResp.mapField("env")
	envID := aliceEnv["id"].(string)
	if aliceEnv["ownerId"] != alice["id"] || aliceEnv["url"] != "https://alicebox."+testDomain+":18443" {
		t.Fatalf("unexpected env: %v", aliceEnv)
	}

	// The token is only returned once; listings expose just the prefix.
	hostsList := h.get(aliceClient, "/api/hosts")
	if strings.Contains(string(hostsList.Body), hostToken) {
		t.Fatalf("host token leaked in listing: %s", hostsList.Body)
	}
	listedHost := hostsList.sliceField("hosts")[0].(map[string]any)
	if listedHost["tokenPrefix"] == "" {
		t.Fatalf("missing tokenPrefix: %v", listedHost)
	}
	if _, ok := listedHost["tokenHash"]; ok {
		t.Fatalf("token hash leaked: %v", listedHost)
	}

	// Bob must not see or touch Alice's resources.
	bobClient := h.newClient()
	h.requireLogin(bobClient, "bob", "bob-pass-123")
	if n := len(h.get(bobClient, "/api/hosts").sliceField("hosts")); n != 0 {
		t.Fatalf("bob sees %d hosts", n)
	}
	if n := len(h.get(bobClient, "/api/envs").sliceField("envs")); n != 0 {
		t.Fatalf("bob sees %d envs", n)
	}
	if n := len(h.get(bobClient, "/api/devices").sliceField("devices")); n != 0 {
		t.Fatalf("bob sees %d devices", n)
	}
	// Empty lists must serialize as [] (never null) so API clients can iterate blindly.
	for path, key := range map[string]string{"/api/hosts": "hosts", "/api/envs": "envs", "/api/devices": "devices"} {
		if body := string(h.get(bobClient, path).Body); !strings.Contains(body, `"`+key+`":[]`) {
			t.Fatalf("%s empty list should be [] not null: %s", path, body)
		}
	}
	bobOverview := h.get(bobClient, "/api/overview").mapField("overview")
	bobCounts, _ := bobOverview["counts"].(map[string]any)
	if bobCounts == nil || bobCounts["envs"] != float64(0) || bobCounts["hosts"] != float64(0) {
		t.Fatalf("bob overview counts = %v", bobOverview)
	}
	if r := h.post(bobClient, "/api/envs/"+envID+"/pair", map[string]any{}); r.Status != http.StatusNotFound {
		t.Fatalf("bob pair alice env status = %d body=%s", r.Status, r.Body)
	}
	if r := h.patch(bobClient, "/api/envs/"+envID, map[string]any{"desiredRunning": false}); r.Status != http.StatusNotFound {
		t.Fatalf("bob patch alice env status = %d", r.Status)
	}
	if r := h.del(bobClient, "/api/envs/"+envID); r.Status != http.StatusNotFound {
		t.Fatalf("bob delete alice env status = %d", r.Status)
	}
	if r := h.del(bobClient, "/api/hosts/"+hostID); r.Status != http.StatusNotFound {
		t.Fatalf("bob delete alice host status = %d", r.Status)
	}
	if r := h.post(bobClient, "/api/hosts/"+hostID+"/token", map[string]any{}); r.Status != http.StatusNotFound {
		t.Fatalf("bob rotate alice host token status = %d", r.Status)
	}
	if r := h.post(bobClient, "/api/envs", map[string]any{"name": "bobbox", "hostId": hostID, "mode": "managed"}); r.Status != http.StatusBadRequest {
		t.Fatalf("bob env on alice host status = %d body=%s", r.Status, r.Body)
	}
	bobAudit := h.get(bobClient, "/api/audit?limit=200")
	if strings.Contains(string(bobAudit.Body), "alicebox") || strings.Contains(string(bobAudit.Body), "Alice Laptop") {
		t.Fatalf("bob audit leaks alice actions: %s", bobAudit.Body)
	}

	// Admin sees everything with owner names.
	adminHosts := h.get(admin, "/api/hosts").sliceField("hosts")
	if len(adminHosts) != 1 {
		t.Fatalf("admin sees %d hosts, want 1", len(adminHosts))
	}
	if adminHosts[0].(map[string]any)["ownerName"] != "Alice" {
		t.Fatalf("admin host ownerName = %v", adminHosts[0].(map[string]any)["ownerName"])
	}
	adminEnvs := h.get(admin, "/api/envs").sliceField("envs")
	if len(adminEnvs) != 1 || adminEnvs[0].(map[string]any)["ownerName"] != "Alice" {
		t.Fatalf("admin envs = %v", adminEnvs)
	}

	// Password reset revokes sessions and returns the generated password once.
	reset := h.post(admin, "/api/users/"+alice["id"].(string)+"/password", map[string]any{})
	if reset.Status != http.StatusOK {
		t.Fatalf("reset status = %d body=%s", reset.Status, reset.Body)
	}
	newPassword, _ := reset.JSON["password"].(string)
	if len(newPassword) != 12 {
		t.Fatalf("generated password = %q", newPassword)
	}
	if r := h.get(aliceClient, "/api/auth/me"); r.Status != http.StatusUnauthorized {
		t.Fatalf("alice session survived reset: %d", r.Status)
	}
	h.requireLogin(h.newClient(), "alice", newPassword)

	// Delete Alice: her host and env transfer to the acting admin and her
	// login no longer works.
	if r := h.del(admin, "/api/users/"+alice["id"].(string)); r.Status != http.StatusOK {
		t.Fatalf("delete alice status = %d body=%s", r.Status, r.Body)
	}
	if r := h.login(h.newClient(), "alice", newPassword); r.Status != http.StatusUnauthorized {
		t.Fatalf("deleted user login status = %d", r.Status)
	}
	adminHosts = h.get(admin, "/api/hosts").sliceField("hosts")
	if len(adminHosts) != 1 || adminHosts[0].(map[string]any)["ownerId"] != adminID {
		t.Fatalf("host not transferred: %v", adminHosts)
	}
	adminEnvs = h.get(admin, "/api/envs").sliceField("envs")
	if len(adminEnvs) != 1 || adminEnvs[0].(map[string]any)["ownerId"] != adminID {
		t.Fatalf("env not transferred: %v", adminEnvs)
	}

	// Audit log: newest first, limit is honoured, key actions are recorded.
	audit := h.get(admin, "/api/audit?limit=200")
	entries := audit.sliceField("entries")
	if len(entries) < 8 {
		t.Fatalf("expected several audit entries, got %d", len(entries))
	}
	var sawDelete, sawCreateUser bool
	for _, raw := range entries {
		e := raw.(map[string]any)
		if e["action"] == "删除用户" && e["target"] == "alice" {
			sawDelete = true
		}
		if e["action"] == "添加用户" && e["target"] == "alice" {
			sawCreateUser = true
		}
	}
	if !sawDelete || !sawCreateUser {
		t.Fatalf("audit missing expected entries (delete=%v create=%v)", sawDelete, sawCreateUser)
	}
	limited := h.get(admin, "/api/audit?limit=3")
	if len(limited.sliceField("entries")) != 3 {
		t.Fatalf("limit not honoured: %d", len(limited.sliceField("entries")))
	}
	_ = bob
	_ = time.Now
}
