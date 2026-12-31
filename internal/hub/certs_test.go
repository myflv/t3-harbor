package hub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// makeTestCert builds a self-signed certificate for CN and the given DNS names.
func makeTestCert(t *testing.T, cn string, dnsNames []string, notBefore, notAfter time.Time) (certPEM, keyPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"Test CA"}},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              dnsNames,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM
}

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

func TestSettingsAndSelfSignedDomainChange(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()

	r := h.get(admin, "/api/settings")
	if r.Status != http.StatusOK {
		t.Fatalf("settings status = %d body=%s", r.Status, r.Body)
	}
	settings := r.mapField("settings")
	if settings["domain"] != testDomain || settings["publicPort"] != float64(18443) || settings["port"] != float64(18443) {
		t.Fatalf("unexpected settings: %v", settings)
	}
	if settings["consoleUrl"] != "https://connect."+testDomain+":18443" || settings["envExample"] != "https://box1."+testDomain+":18443" {
		t.Fatalf("unexpected urls: %v", settings)
	}
	tlsView := settings["tls"].(map[string]any)
	if tlsView["mode"] != "selfsigned" || tlsView["daysLeft"].(float64) < 80 {
		t.Fatalf("unexpected tls view: %v", tlsView)
	}
	domains := toStrings(tlsView["domains"])
	for _, want := range []string{testDomain, "*." + testDomain, "connect." + testDomain, "localhost"} {
		if !containsString(domains, want) {
			t.Fatalf("self-signed cert domains %v missing %q", domains, want)
		}
	}
	if strings.Contains(tlsView["issuer"].(string), "begin") {
		t.Fatalf("unexpected issuer: %v", tlsView["issuer"])
	}
	acmeCfg := settings["acme"].(map[string]any)
	if acmeCfg["provider"] != "" {
		t.Fatalf("unexpected default acme provider: %v", acmeCfg["provider"])
	}
	configured := settings["acmeConfigured"].(map[string]any)
	for _, key := range []string{"cloudflareToken", "tencentSecretKey", "hookCommand"} {
		if configured[key] != false {
			t.Fatalf("expected %s unconfigured, got %v", key, configured[key])
		}
	}

	for _, bad := range []string{"singlelabel", "1.2.3.4", "bad_dom.example.test", "-x.example.test"} {
		resp := h.put(admin, "/api/settings/domain", map[string]any{"domain": bad, "publicPort": 18443})
		if resp.Status != http.StatusBadRequest {
			t.Fatalf("invalid domain %q status = %d body=%s", bad, resp.Status, resp.Body)
		}
	}
	if resp := h.put(admin, "/api/settings/domain", map[string]any{"domain": "", "publicPort": 70000}); resp.Status != http.StatusBadRequest {
		t.Fatalf("invalid port status = %d body=%s", resp.Status, resp.Body)
	}

	// Changing the domain reissues the self-signed certificate for the new names.
	updated := h.put(admin, "/api/settings/domain", map[string]any{"domain": "Example.ORG.", "publicPort": 443})
	if updated.Status != http.StatusOK {
		t.Fatalf("save domain status = %d body=%s", updated.Status, updated.Body)
	}
	settings = updated.mapField("settings")
	if settings["domain"] != "example.org" || settings["consoleUrl"] != "https://connect.example.org" || settings["envExample"] != "https://box1.example.org" {
		t.Fatalf("unexpected updated settings: %v", settings)
	}
	if settings["port"] != float64(443) || settings["publicPort"] != float64(443) {
		t.Fatalf("port not applied from settings: %v", settings)
	}
	tlsView = settings["tls"].(map[string]any)
	domains = toStrings(tlsView["domains"])
	for _, want := range []string{"example.org", "*.example.org", "connect.example.org"} {
		if !containsString(domains, want) {
			t.Fatalf("reissued cert domains %v missing %q", domains, want)
		}
	}
	if containsString(domains, testDomain) {
		t.Fatalf("old domain still in reissued cert: %v", domains)
	}
	if tlsView["mode"] != "selfsigned" {
		t.Fatalf("mode = %v", tlsView["mode"])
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
	names := handshakePeerDNSNames(t, tlsCfg, "connect.example.org")
	if !containsString(names, "connect.example.org") || !containsString(names, "*.example.org") {
		t.Fatalf("presented cert names = %v", names)
	}

	// Public port 0 falls back to the listen port.
	zero := h.put(admin, "/api/settings/domain", map[string]any{"domain": "example.org", "publicPort": 0})
	if zero.Status != http.StatusOK {
		t.Fatalf("zero port status = %d body=%s", zero.Status, zero.Body)
	}
	if got := zero.mapField("settings")["consoleUrl"]; got != "https://connect.example.org:18443" {
		t.Fatalf("consoleUrl with port 0 = %v", got)
	}

	// Clearing the domain is allowed.
	cleared := h.put(admin, "/api/settings/domain", map[string]any{"domain": "", "publicPort": 443})
	if cleared.Status != http.StatusOK || cleared.mapField("settings")["domain"] != "" || cleared.mapField("settings")["consoleUrl"] != "" {
		t.Fatalf("clear domain status=%d body=%s", cleared.Status, cleared.Body)
	}
}

func toStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func TestTLSUploadAndRegenerate(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()
	now := time.Now().UTC()

	if r := h.post(admin, "/api/settings/tls/upload", map[string]any{"certPem": "nope", "keyPem": "nope"}); r.Status != http.StatusBadRequest {
		t.Fatalf("garbage upload status = %d body=%s", r.Status, r.Body)
	}

	// A certificate for another domain is rejected.
	otherCert, otherKey := makeTestCert(t, "other", []string{"connect.other.test", "*.other.test"}, now.Add(-time.Hour), now.Add(30*24*time.Hour))
	if r := h.post(admin, "/api/settings/tls/upload", map[string]any{"certPem": otherCert, "keyPem": otherKey}); r.Status != http.StatusBadRequest || !strings.Contains(r.errorText(), "证书不包含") {
		t.Fatalf("wrong-domain upload status=%d body=%s", r.Status, r.Body)
	}

	// An expired certificate is rejected.
	expiredCert, expiredKey := makeTestCert(t, "connect."+testDomain, []string{"connect." + testDomain, "*." + testDomain}, now.Add(-48*time.Hour), now.Add(-time.Hour))
	if r := h.post(admin, "/api/settings/tls/upload", map[string]any{"certPem": expiredCert, "keyPem": expiredKey}); r.Status != http.StatusBadRequest || !strings.Contains(r.errorText(), "过期") {
		t.Fatalf("expired upload status=%d body=%s", r.Status, r.Body)
	}

	// Key/cert mismatch is rejected.
	validCert, validKey := makeTestCert(t, "Custom CA", []string{"connect." + testDomain, "*." + testDomain}, now.Add(-time.Hour), now.Add(60*24*time.Hour))
	_, wrongKey := makeTestCert(t, "other", []string{"connect." + testDomain}, now.Add(-time.Hour), now.Add(10*24*time.Hour))
	if r := h.post(admin, "/api/settings/tls/upload", map[string]any{"certPem": validCert, "keyPem": wrongKey}); r.Status != http.StatusBadRequest {
		t.Fatalf("mismatched key upload status = %d body=%s", r.Status, r.Body)
	}

	uploaded := h.post(admin, "/api/settings/tls/upload", map[string]any{"certPem": validCert, "keyPem": validKey})
	if uploaded.Status != http.StatusOK {
		t.Fatalf("valid upload status = %d body=%s", uploaded.Status, uploaded.Body)
	}
	body := string(uploaded.Body)
	if strings.Contains(body, "PRIVATE KEY") || strings.Contains(body, "BEGIN CERTIFICATE") {
		t.Fatalf("upload response leaked certificate material: %s", body)
	}
	tlsView := uploaded.mapField("settings")["tls"].(map[string]any)
	if tlsView["mode"] != "custom" {
		t.Fatalf("tls mode = %v", tlsView["mode"])
	}
	if tlsView["issuer"] != "Custom CA" {
		t.Fatalf("issuer = %v", tlsView["issuer"])
	}
	domains := toStrings(tlsView["domains"])
	if !containsString(domains, "connect."+testDomain) || !containsString(domains, "*."+testDomain) {
		t.Fatalf("uploaded domains = %v", domains)
	}
	if days := tlsView["daysLeft"].(float64); days < 58 || days > 61 {
		t.Fatalf("daysLeft = %v", days)
	}
	names := handshakePeerDNSNames(t, h.srv.CertManager().TLSConfig(), "box1."+testDomain)
	if !containsString(names, "*."+testDomain) || !containsString(names, "connect."+testDomain) {
		t.Fatalf("presented cert names after upload = %v", names)
	}

	// Regenerate self-signed switches back and covers the domain again.
	regen := h.post(admin, "/api/settings/tls/self-signed", map[string]any{})
	if regen.Status != http.StatusOK {
		t.Fatalf("regenerate status = %d body=%s", regen.Status, regen.Body)
	}
	tlsView = regen.mapField("settings")["tls"].(map[string]any)
	if tlsView["mode"] != "selfsigned" {
		t.Fatalf("mode after regenerate = %v", tlsView["mode"])
	}
	domains = toStrings(tlsView["domains"])
	if !containsString(domains, "*.example.test") || !containsString(domains, "connect.example.test") {
		t.Fatalf("regenerated domains = %v", domains)
	}
	if tlsView["lastError"] != nil && tlsView["lastError"] != "" {
		t.Fatalf("unexpected lastError: %v", tlsView["lastError"])
	}
}

func TestACMESettingsSecretsHandling(t *testing.T) {
	h := newTestHub(t, nil)
	admin := h.admin()

	if r := h.put(admin, "/api/settings/acme", map[string]any{"provider": "bogus"}); r.Status != http.StatusBadRequest {
		t.Fatalf("bad provider status = %d body=%s", r.Status, r.Body)
	}
	if r := h.put(admin, "/api/settings/acme", map[string]any{"provider": "cloudflare", "email": "not-an-email"}); r.Status != http.StatusBadRequest {
		t.Fatalf("bad email status = %d body=%s", r.Status, r.Body)
	}
	if r := h.put(admin, "/api/settings/acme", map[string]any{"provider": "cloudflare", "directoryUrl": "ftp://example.test/dir"}); r.Status != http.StatusBadRequest {
		t.Fatalf("bad directory status = %d body=%s", r.Status, r.Body)
	}

	const cfSecret = "cf-super-secret-token"
	saved := h.put(admin, "/api/settings/acme", map[string]any{
		"provider":        "cloudflare",
		"email":           "ops@example.test",
		"directoryUrl":    "",
		"autoRenew":       true,
		"cloudflareToken": cfSecret,
	})
	if saved.Status != http.StatusOK {
		t.Fatalf("save acme status = %d body=%s", saved.Status, saved.Body)
	}
	if strings.Contains(string(saved.Body), cfSecret) {
		t.Fatalf("secret leaked in response: %s", saved.Body)
	}
	settings := saved.mapField("settings")
	acmeCfg := settings["acme"].(map[string]any)
	if acmeCfg["provider"] != "cloudflare" || acmeCfg["email"] != "ops@example.test" || acmeCfg["autoRenew"] != true {
		t.Fatalf("unexpected acme config: %v", acmeCfg)
	}
	if acmeCfg["directoryUrl"] == "" || !strings.Contains(acmeCfg["directoryUrl"].(string), "letsencrypt.org") {
		t.Fatalf("default directory url = %v", acmeCfg["directoryUrl"])
	}
	if v, ok := acmeCfg["cloudflareToken"]; ok && v != "" {
		t.Fatalf("redacted token present: %v", v)
	}
	configured := settings["acmeConfigured"].(map[string]any)
	if configured["cloudflareToken"] != true {
		t.Fatalf("cloudflareToken not marked configured: %v", configured)
	}

	// Leaving the secret empty keeps the stored value.
	keep := h.put(admin, "/api/settings/acme", map[string]any{
		"provider":  "cloudflare",
		"email":     "ops2@example.test",
		"autoRenew": false,
	})
	if keep.Status != http.StatusOK {
		t.Fatalf("update acme status = %d body=%s", keep.Status, keep.Body)
	}
	settings = keep.mapField("settings")
	if settings["acmeConfigured"].(map[string]any)["cloudflareToken"] != true {
		t.Fatalf("secret lost after empty update: %v", settings["acmeConfigured"])
	}
	if settings["acme"].(map[string]any)["email"] != "ops2@example.test" || settings["acme"].(map[string]any)["autoRenew"] != false {
		t.Fatalf("non-secret fields not updated: %v", settings["acme"])
	}

	// Explicit sentinel clears the secret.
	cleared := h.put(admin, "/api/settings/acme", map[string]any{
		"provider":        "cloudflare",
		"cloudflareToken": "__clear__",
	})
	if cleared.Status != http.StatusOK {
		t.Fatalf("clear secret status = %d body=%s", cleared.Status, cleared.Body)
	}
	if cleared.mapField("settings")["acmeConfigured"].(map[string]any)["cloudflareToken"] != false {
		t.Fatalf("secret not cleared: %v", cleared.mapField("settings")["acmeConfigured"])
	}

	// Route 53 fills in the default region and round-trips non-secret config.
	r53 := h.put(admin, "/api/settings/acme", map[string]any{
		"provider":         "route53",
		"route53AccessKey": "AKIAEXAMPLE",
		"route53SecretKey": "aws-secret-value",
		"route53Region":    "",
		"email":            "ops@example.test",
	})
	if r53.Status != http.StatusOK {
		t.Fatalf("route53 save status = %d body=%s", r53.Status, r53.Body)
	}
	cfg := r53.mapField("settings")["acme"].(map[string]any)
	if cfg["route53Region"] != "us-east-1" {
		t.Fatalf("route53 region = %v", cfg["route53Region"])
	}
	has := r53.mapField("settings")["acmeConfigured"].(map[string]any)
	if has["route53AccessKey"] != true || has["route53SecretKey"] != true {
		t.Fatalf("route53 secrets not marked configured: %v", has)
	}
	if strings.Contains(string(r53.Body), "aws-secret-value") || strings.Contains(string(r53.Body), "AKIAEXAMPLE") {
		t.Fatalf("route53 secrets leaked: %s", r53.Body)
	}

	// Huawei Cloud stores an optional project id (non-secret) and masks keys.
	hw := h.put(admin, "/api/settings/acme", map[string]any{
		"provider":        "huawei",
		"huaweiAccessKey": "HW-AK",
		"huaweiSecretKey": "HW-SK",
		"huaweiProjectId": "proj-123",
	})
	if hw.Status != http.StatusOK {
		t.Fatalf("huawei save status = %d body=%s", hw.Status, hw.Body)
	}
	if strings.Contains(string(hw.Body), "HW-SK") || strings.Contains(string(hw.Body), "HW-AK") {
		t.Fatalf("huawei secrets leaked: %s", hw.Body)
	}
	hwCfg := hw.mapField("settings")["acme"].(map[string]any)
	if hwCfg["huaweiProjectId"] != "proj-123" {
		t.Fatalf("huawei project id = %v", hwCfg["huaweiProjectId"])
	}
	hwHas := hw.mapField("settings")["acmeConfigured"].(map[string]any)
	if hwHas["huaweiAccessKey"] != true || hwHas["huaweiSecretKey"] != true {
		t.Fatalf("huawei secrets not marked configured: %v", hwHas)
	}

	// Hook command is stored as a secret too.
	hook := h.put(admin, "/api/settings/acme", map[string]any{
		"provider":    "hook",
		"hookCommand": "/usr/local/bin/dns-hook.sh",
	})
	if hook.Status != http.StatusOK {
		t.Fatalf("hook save status = %d body=%s", hook.Status, hook.Body)
	}
	if strings.Contains(string(hook.Body), "dns-hook.sh") {
		t.Fatalf("hook command leaked: %s", hook.Body)
	}
	if hook.mapField("settings")["acmeConfigured"].(map[string]any)["hookCommand"] != true {
		t.Fatalf("hook command not marked configured")
	}

	// Disabling ACME provider is allowed.
	off := h.put(admin, "/api/settings/acme", map[string]any{"provider": ""})
	if off.Status != http.StatusOK || off.mapField("settings")["acme"].(map[string]any)["provider"] != "" {
		t.Fatalf("disable acme status=%d body=%s", off.Status, off.Body)
	}
}

func TestNoDomainBehaviour(t *testing.T) {
	h := newTestHub(t, func(cfg *Config) {
		cfg.Domain = ""
	})
	admin := h.admin()

	settings := h.get(admin, "/api/settings").mapField("settings")
	if settings["domain"] != "" || settings["consoleUrl"] != "" || settings["envExample"] != "" {
		t.Fatalf("unexpected settings without domain: %v", settings)
	}
	if r := h.post(admin, "/api/settings/check", map[string]any{}); r.Status != http.StatusConflict {
		t.Fatalf("access check without domain status = %d body=%s", r.Status, r.Body)
	}
	me := h.get(admin, "/api/auth/me").mapField("meta")
	if me["hasDomain"] != false || me["consoleUrl"] != "" || me["envExample"] != "" {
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
