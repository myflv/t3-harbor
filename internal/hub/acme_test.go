package hub

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeACME implements the small subset of RFC 8555 that the hub's ACME client
// uses for a DNS-01 order: account registration, order creation, dns-01
// challenges, finalization and certificate download. Every challenge is
// accepted immediately; DNS propagation itself is covered by the hook log
// assertions in the tests.
type fakeACME struct {
	t        *testing.T
	srv      *httptest.Server
	validity time.Duration

	mu         sync.Mutex
	nonceSeq   int
	orderSeq   int
	authzSeq   int
	chalSeq    int
	certSeq    int
	orders     map[string]*fakeOrder
	authzs     map[string]*fakeAuthz
	chals      map[string]*fakeChal
	certs      map[string][]byte
	orderCount int

	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
}

type fakeOrder struct {
	id       string
	status   string
	authzIDs []string
	certID   string
}

type fakeAuthz struct {
	id       string
	value    string
	wildcard bool
	token    string
	chalID   string
	status   string
}

type fakeChal struct {
	id      string
	authzID string
	status  string
}

func newFakeACME(t *testing.T, validity time.Duration) *fakeACME {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatalf("generate serial: %v", err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Fake ACME CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(5, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	f := &fakeACME{
		t:        t,
		validity: validity,
		orders:   map[string]*fakeOrder{},
		authzs:   map[string]*fakeAuthz{},
		chals:    map[string]*fakeChal{},
		caCert:   caCert,
		caKey:    caKey,
	}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeACME) directoryURL() string { return f.srv.URL + "/directory" }

func (f *fakeACME) ordersCreated() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.orderCount
}

func (f *fakeACME) nextNonce() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nonceSeq++
	return fmt.Sprintf("nonce-%d", f.nonceSeq)
}

func (f *fakeACME) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Replay-Nonce", f.nextNonce())
	w.Header().Set("Cache-Control", "no-store")
	base := "http://" + r.Host
	switch {
	case r.URL.Path == "/directory":
		writeFakeJSON(w, http.StatusOK, map[string]any{
			"newNonce":   base + "/new-nonce",
			"newAccount": base + "/new-account",
			"newOrder":   base + "/new-order",
			"revokeCert": base + "/revoke-cert",
			"keyChange":  base + "/key-change",
			"meta":       map[string]any{"termsOfService": base + "/terms"},
		})
	case r.URL.Path == "/new-nonce":
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/new-account":
		w.Header().Set("Location", base+"/acct/1")
		writeFakeJSON(w, http.StatusCreated, map[string]any{"status": "valid"})
	case r.URL.Path == "/new-order":
		f.handleNewOrder(w, r, base)
	case strings.HasPrefix(r.URL.Path, "/authz/"):
		f.handleAuthz(w, r, base)
	case strings.HasPrefix(r.URL.Path, "/chal/"):
		f.handleChallenge(w, r, base)
	case strings.HasPrefix(r.URL.Path, "/finalize/"):
		f.handleFinalize(w, r, base)
	case strings.HasPrefix(r.URL.Path, "/cert/"):
		f.handleCert(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeFakeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeACME) handleNewOrder(w http.ResponseWriter, r *http.Request, base string) {
	f.mu.Lock()
	f.orderSeq++
	f.orderCount++
	order := &fakeOrder{id: strconv.Itoa(f.orderSeq), status: "pending"}
	for i := 0; i < 2; i++ {
		f.authzSeq++
		f.chalSeq++
		authzID := strconv.Itoa(f.authzSeq)
		chalID := strconv.Itoa(f.chalSeq)
		f.authzs[authzID] = &fakeAuthz{
			id:       authzID,
			value:    testDomain,
			wildcard: i == 1,
			token:    fmt.Sprintf("token-%s", authzID),
			chalID:   chalID,
			status:   "pending",
		}
		f.chals[chalID] = &fakeChal{id: chalID, authzID: authzID, status: "pending"}
		order.authzIDs = append(order.authzIDs, authzID)
	}
	f.orders[order.id] = order
	body := f.orderJSONLocked(order, base)
	f.mu.Unlock()

	w.Header().Set("Location", base+"/order/"+order.id)
	writeFakeJSON(w, http.StatusCreated, body)
}

func (f *fakeACME) orderJSONLocked(o *fakeOrder, base string) map[string]any {
	authzURLs := make([]string, 0, len(o.authzIDs))
	for _, id := range o.authzIDs {
		authzURLs = append(authzURLs, base+"/authz/"+id)
	}
	out := map[string]any{
		"status":         o.status,
		"expires":        time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339),
		"identifiers":    []map[string]string{{"type": "dns", "value": testDomain}, {"type": "dns", "value": "*." + testDomain}},
		"authorizations": authzURLs,
		"finalize":       base + "/finalize/" + o.id,
	}
	if o.certID != "" {
		out["certificate"] = base + "/cert/" + o.certID
	}
	return out
}

func (f *fakeACME) handleAuthz(w http.ResponseWriter, r *http.Request, base string) {
	id := strings.TrimPrefix(r.URL.Path, "/authz/")
	f.mu.Lock()
	authz := f.authzs[id]
	if authz == nil {
		f.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	chal := f.chals[authz.chalID]
	body := map[string]any{
		"status":     authz.status,
		"expires":    time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339),
		"identifier": map[string]string{"type": "dns", "value": authz.value},
		"challenges": []map[string]any{{
			"type":   "dns-01",
			"url":    base + "/chal/" + authz.chalID,
			"token":  authz.token,
			"status": chal.status,
		}},
	}
	if authz.wildcard {
		body["wildcard"] = true
	}
	f.mu.Unlock()
	writeFakeJSON(w, http.StatusOK, body)
}

func (f *fakeACME) handleChallenge(w http.ResponseWriter, r *http.Request, base string) {
	id := strings.TrimPrefix(r.URL.Path, "/chal/")
	f.mu.Lock()
	chal := f.chals[id]
	if chal == nil {
		f.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	chal.status = "valid"
	authz := f.authzs[chal.authzID]
	authz.status = "valid"
	body := map[string]any{
		"type":   "dns-01",
		"url":    base + "/chal/" + chal.id,
		"token":  authz.token,
		"status": chal.status,
	}
	f.mu.Unlock()
	writeFakeJSON(w, http.StatusOK, body)
}

func (f *fakeACME) handleFinalize(w http.ResponseWriter, r *http.Request, base string) {
	orderID := strings.TrimPrefix(r.URL.Path, "/finalize/")
	var env struct {
		Payload string `json:"payload"`
	}
	if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
		http.Error(w, "bad JWS: "+err.Error(), http.StatusBadRequest)
		return
	}
	payload, err := base64.RawURLEncoding.DecodeString(env.Payload)
	if err != nil {
		http.Error(w, "bad payload: "+err.Error(), http.StatusBadRequest)
		return
	}
	var req struct {
		CSR string `json:"csr"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		http.Error(w, "bad finalize body: "+err.Error(), http.StatusBadRequest)
		return
	}
	csrDER, err := base64.RawURLEncoding.DecodeString(req.CSR)
	if err != nil {
		http.Error(w, "bad csr: "+err.Error(), http.StatusBadRequest)
		return
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		http.Error(w, "parse csr: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := csr.CheckSignature(); err != nil {
		http.Error(w, "bad csr signature: "+err.Error(), http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	leafTmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: csr.Subject.CommonName},
		DNSNames:              csr.DNSNames,
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(f.validity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, leafTmpl, f.caCert, csr.PublicKey, f.caKey)
	if err != nil {
		http.Error(w, "sign certificate: "+err.Error(), http.StatusInternalServerError)
		return
	}
	chain := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.caCert.Raw})...)

	f.mu.Lock()
	order := f.orders[orderID]
	if order == nil {
		f.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	f.certSeq++
	order.certID = strconv.Itoa(f.certSeq)
	order.status = "valid"
	if f.certs == nil {
		f.certs = map[string][]byte{}
	}
	f.certs[order.certID] = chain
	body := f.orderJSONLocked(order, base)
	f.mu.Unlock()

	w.Header().Set("Location", base+"/order/"+order.id)
	writeFakeJSON(w, http.StatusOK, body)
}

func (f *fakeACME) handleCert(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/cert/")
	f.mu.Lock()
	chain := f.certs[id]
	f.mu.Unlock()
	if len(chain) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/pem-certificate-chain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(chain)
}

func testHookLog(t *testing.T) (command, logPath string) {
	t.Helper()
	logPath = filepath.Join(t.TempDir(), "dns.log")
	command = fmt.Sprintf(
		`printf '%%s %%s %%s\n' "$T3HARBOR_DNS_ACTION" "$T3HARBOR_DNS_FQDN" "$T3HARBOR_DNS_VALUE" >> '%s'`,
		logPath,
	)
	return command, logPath
}

func TestEnsureCertificateIssuesViaDNS01AndReuses(t *testing.T) {
	fake := newFakeACME(t, 90*24*time.Hour)
	hookCmd, hookLog := testHookLog(t)

	h := newBareTestHub(t, func(cfg *Config) {
		cfg.Scheme = "https"
		cfg.ACME = ACMEConfig{
			Provider:     "hook",
			Email:        "ops@example.test",
			DirectoryURL: fake.directoryURL(),
			AutoRenew:    true,
			HookCommand:  hookCmd,
		}
	})
	h.srv.acmePropagationDelay = 0

	if err := h.srv.EnsureCertificate(context.Background()); err != nil {
		t.Fatalf("EnsureCertificate: %v", err)
	}

	state := h.srv.certs.State()
	if state.Mode != "acme" {
		t.Fatalf("certificate mode = %q, want acme", state.Mode)
	}
	if state.Issuer != "Fake ACME CA" {
		t.Fatalf("issuer = %q, want Fake ACME CA", state.Issuer)
	}
	if !hasString(state.Domains, testDomain) || !hasString(state.Domains, "*."+testDomain) {
		t.Fatalf("domains = %v, want %s and *.%s", state.Domains, testDomain, testDomain)
	}
	if remaining := time.Until(state.NotAfter); remaining < 80*24*time.Hour {
		t.Fatalf("certificate expires too soon: %s left", remaining)
	}
	if got := fake.ordersCreated(); got != 1 {
		t.Fatalf("orders created = %d, want 1", got)
	}

	raw, err := os.ReadFile(hookLog)
	if err != nil {
		t.Fatalf("read hook log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	presents, cleanups := 0, 0
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			t.Fatalf("unexpected hook log line %q", line)
		}
		action, fqdn, value := fields[0], fields[1], fields[2]
		if fqdn != "_acme-challenge."+testDomain {
			t.Fatalf("hook fqdn = %q, want _acme-challenge.%s", fqdn, testDomain)
		}
		if value == "" {
			t.Fatalf("hook value is empty for %s", action)
		}
		switch action {
		case "present":
			presents++
		case "cleanup":
			cleanups++
		default:
			t.Fatalf("unexpected hook action %q", action)
		}
	}
	if presents != 2 || cleanups != 2 {
		t.Fatalf("hook calls present=%d cleanup=%d, want 2 each", presents, cleanups)
	}

	// A fresh certificate covering the configured domain must be reused.
	if err := h.srv.EnsureCertificate(context.Background()); err != nil {
		t.Fatalf("second EnsureCertificate: %v", err)
	}
	if got := fake.ordersCreated(); got != 1 {
		t.Fatalf("orders after reuse = %d, want 1", got)
	}

	// The background renewal loop must leave a valid certificate alone.
	h.srv.maybeAutoRenew()
	if got := fake.ordersCreated(); got != 1 {
		t.Fatalf("orders after maybeAutoRenew = %d, want 1", got)
	}
}

func TestAutoRenewReissuesExpiringCertificate(t *testing.T) {
	fake := newFakeACME(t, 10*24*time.Hour)
	hookCmd, _ := testHookLog(t)

	h := newBareTestHub(t, func(cfg *Config) {
		cfg.Scheme = "https"
		cfg.ACME = ACMEConfig{
			Provider:     "hook",
			DirectoryURL: fake.directoryURL(),
			AutoRenew:    true,
			HookCommand:  hookCmd,
		}
	})
	h.srv.acmePropagationDelay = 0

	if err := h.srv.EnsureCertificate(context.Background()); err != nil {
		t.Fatalf("EnsureCertificate: %v", err)
	}
	if got := fake.ordersCreated(); got != 1 {
		t.Fatalf("orders after initial issue = %d, want 1", got)
	}

	// Certificates expiring within 30 days are renewed by the background loop.
	h.srv.maybeAutoRenew()
	if got := fake.ordersCreated(); got != 2 {
		t.Fatalf("orders after renewal = %d, want 2", got)
	}
}

func hasString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
