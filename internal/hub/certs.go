package hub

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/myflv/t3-harbor/internal/protocol"
)

// CertManager owns the active TLS certificate. Certificates and keys are
// persisted in the settings table and hot-swapped in memory, so uploading or
// renewing a certificate takes effect without restarting the hub.
type CertManager struct {
	s *Server

	mu    sync.RWMutex
	cert  *tls.Certificate
	state TLSState
}

func newCertManager(s *Server) (*CertManager, error) {
	cm := &CertManager{s: s}
	raw, ok, err := s.store.GetSetting("tls")
	if err != nil {
		return nil, err
	}
	if ok {
		var st TLSState
		if err := jsonUnmarshal(raw, &st); err == nil && st.CertPEM != "" && st.KeyPEM != "" {
			if c, leaf, err := parseCertificate(st.CertPEM, st.KeyPEM); err == nil {
				st.Domains = certDomains(leaf)
				st.Issuer = certIssuer(leaf)
				st.NotBefore = leaf.NotBefore.UTC()
				st.NotAfter = leaf.NotAfter.UTC()
				cm.cert = c
				cm.state = st
			}
		}
	}
	if cm.cert == nil {
		if err := cm.RegenerateSelfSigned(); err != nil {
			return nil, err
		}
		return cm, nil
	}
	// A self-signed certificate must cover the current domain; if the domain
	// was changed while the hub was stopped, reissue it.
	if cm.state.Mode == "selfsigned" && !cm.coversDomain() {
		if err := cm.RegenerateSelfSigned(); err != nil {
			return nil, err
		}
	}
	return cm, nil
}

// TLSConfig returns the tls.Config used by the listener. HTTP/1.1 is offered
// exclusively because environment traffic tunnels WebSocket upgrades that
// browsers only perform over HTTP/1.1.
func (cm *CertManager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		NextProtos:     []string{"http/1.1"},
		GetCertificate: cm.getCertificate,
	}
}

func (cm *CertManager) getCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	if cm.cert == nil {
		return nil, errors.New("no certificate loaded")
	}
	return cm.cert, nil
}

// Current returns the active certificate (for TLS listeners and tests).
func (cm *CertManager) Current() *tls.Certificate {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.cert
}

// State returns a copy of the stored TLS state including PEM material.
func (cm *CertManager) State() TLSState {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.state
}

// View returns the API-safe certificate summary.
func (cm *CertManager) View() TLSView {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	v := TLSView{
		Mode:      cm.state.Mode,
		Domains:   append([]string(nil), cm.state.Domains...),
		Issuer:    cm.state.Issuer,
		NotBefore: cm.state.NotBefore,
		NotAfter:  cm.state.NotAfter,
		UpdatedAt: cm.state.UpdatedAt,
		LastError: cm.state.LastError,
	}
	if !cm.state.NotAfter.IsZero() {
		v.DaysLeft = int(time.Until(cm.state.NotAfter).Hours() / 24)
		if v.DaysLeft < 0 {
			v.DaysLeft = 0
		}
	}
	return v
}

// desiredDomains lists the names the hub's certificate should cover.
func (cm *CertManager) desiredDomains() []string {
	ds := cm.s.domainSettings()
	var out []string
	if ds.Domain != "" {
		out = append(out, ds.Domain, "*."+ds.Domain, "connect."+ds.Domain)
	}
	out = append(out, "localhost")
	return out
}

func (cm *CertManager) coversDomain() bool {
	cm.mu.RLock()
	state := cm.state
	cm.mu.RUnlock()
	ds := cm.s.domainSettings()
	if ds.Domain == "" {
		return true
	}
	cert, _, err := parseCertificate(state.CertPEM, state.KeyPEM)
	if err != nil {
		return false
	}
	_ = cert
	leaf, err := leafFromPEM(state.CertPEM)
	if err != nil {
		return false
	}
	if err := leaf.VerifyHostname("connect." + ds.Domain); err != nil {
		return false
	}
	if err := leaf.VerifyHostname("probe." + ds.Domain); err != nil {
		return false
	}
	return leaf.NotAfter.After(time.Now().Add(7 * 24 * time.Hour))
}

// RegenerateSelfSigned creates a fresh self-signed certificate for the current
// domain and activates it.
func (cm *CertManager) RegenerateSelfSigned() error {
	ds := cm.s.domainSettings()
	cn := "t3harbor"
	if ds.Domain != "" {
		cn = "connect." + ds.Domain
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"T3 Harbor"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              cm.desiredDomains(),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return cm.activate("selfsigned", certPEM, keyPEM, "")
}

// Upload validates and activates an uploaded certificate chain and key.
func (cm *CertManager) Upload(certPEM, keyPEM string) error {
	cert, leaf, err := parseCertificate(certPEM, keyPEM)
	if err != nil {
		return fmt.Errorf("证书或私钥无效：%v", err)
	}
	if !leaf.NotAfter.After(time.Now()) {
		return errors.New("证书已过期")
	}
	ds := cm.s.domainSettings()
	if ds.Domain != "" {
		if err := leaf.VerifyHostname("connect." + ds.Domain); err != nil {
			return fmt.Errorf("证书不包含 connect.%s：%v", ds.Domain, err)
		}
		if err := leaf.VerifyHostname("probe." + ds.Domain); err != nil {
			return fmt.Errorf("证书需要覆盖 *.%s（泛域名），才能用于环境子域名：%v", ds.Domain, err)
		}
	}
	_ = cert
	return cm.activate("custom", strings.TrimSpace(certPEM)+"\n", strings.TrimSpace(keyPEM)+"\n", "")
}

// ActivateACME activates a certificate obtained via ACME DNS-01.
func (cm *CertManager) ActivateACME(certPEM, keyPEM string) error {
	if _, _, err := parseCertificate(certPEM, keyPEM); err != nil {
		return fmt.Errorf("ACME 证书无效：%v", err)
	}
	return cm.activate("acme", certPEM, keyPEM, "")
}

func (cm *CertManager) activate(mode, certPEM, keyPEM, lastErr string) error {
	cert, leaf, err := parseCertificate(certPEM, keyPEM)
	if err != nil {
		return err
	}
	now := nowUTC()
	state := TLSState{
		Mode:      mode,
		CertPEM:   certPEM,
		KeyPEM:    keyPEM,
		Domains:   certDomains(leaf),
		Issuer:    certIssuer(leaf),
		NotBefore: leaf.NotBefore.UTC(),
		NotAfter:  leaf.NotAfter.UTC(),
		UpdatedAt: now,
		LastError: lastErr,
	}
	cm.mu.Lock()
	cm.cert = cert
	cm.state = state
	cm.mu.Unlock()
	if err := cm.s.store.SetSetting("tls", mustJSON(state)); err != nil {
		return err
	}
	cm.s.logf("tls certificate active: mode=%s issuer=%q not_after=%s domains=%v",
		state.Mode, state.Issuer, state.NotAfter.Format(time.RFC3339), state.Domains)
	return nil
}

func (cm *CertManager) setLastError(msg string) {
	cm.mu.Lock()
	cm.state.LastError = msg
	state := cm.state
	cm.mu.Unlock()
	_ = cm.s.store.SetSetting("tls", mustJSON(state))
}

func parseCertificate(certPEM, keyPEM string) (*tls.Certificate, *x509.Certificate, error) {
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, nil, err
	}
	if len(cert.Certificate) == 0 {
		return nil, nil, errors.New("证书链为空")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, nil, err
	}
	cert.Leaf = leaf
	return &cert, leaf, nil
}

func leafFromPEM(certPEM string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return nil, errors.New("证书 PEM 无法解析")
	}
	return x509.ParseCertificate(block.Bytes)
}

func certDomains(leaf *x509.Certificate) []string {
	out := append([]string(nil), leaf.DNSNames...)
	for _, ip := range leaf.IPAddresses {
		out = append(out, ip.String())
	}
	if len(out) == 0 && leaf.Subject.CommonName != "" {
		out = []string{leaf.Subject.CommonName}
	}
	return out
}

func certIssuer(leaf *x509.Certificate) string {
	if leaf.Issuer.CommonName != "" {
		return leaf.Issuer.CommonName
	}
	return leaf.Issuer.String()
}

// startBackground launches periodic sync, housekeeping and certificate renewal
// loops. Callers must cancel bgCtx to stop them.
func (s *Server) startBackground() {
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		syncTicker := time.NewTicker(s.cfg.SyncInterval)
		renewTicker := time.NewTicker(10 * time.Minute)
		houseTicker := time.NewTicker(time.Hour)
		defer syncTicker.Stop()
		defer renewTicker.Stop()
		defer houseTicker.Stop()

		// First renewal check shortly after boot.
		bootRenew := time.NewTimer(15 * time.Second)
		defer bootRenew.Stop()

		for {
			select {
			case <-s.bgCtx.Done():
				return
			case <-syncTicker.C:
				s.syncOnlineHosts()
			case <-bootRenew.C:
				s.maybeAutoRenew()
			case <-renewTicker.C:
				s.maybeAutoRenew()
			case <-houseTicker.C:
				s.housekeeping()
			}
		}
	}()
}

func (s *Server) housekeeping() {
	now := time.Now().UTC()
	if err := s.store.PruneSessions(now.Add(-7 * 24 * time.Hour)); err != nil {
		s.logf("prune sessions: %v", err)
	}
	if err := s.store.PruneAudit(now.AddDate(0, 0, -90)); err != nil {
		s.logf("prune audit: %v", err)
	}
}

// syncHost pushes the desired environment specs of one host to its agent and
// stores the reported status. Calls for the same host are serialized.
func (s *Server) syncHost(ctx context.Context, hostID string) error {
	muIface, _ := s.syncMu.LoadOrStore(hostID, &sync.Mutex{})
	mu := muIface.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()

	if !s.tunnels.Online(hostID) {
		return ErrHostOffline
	}
	envs, err := s.store.ListEnvsByHost(hostID)
	if err != nil {
		return err
	}
	req := protocol.SyncRequest{Envs: make([]protocol.EnvSpec, 0, len(envs))}
	for _, e := range envs {
		req.Envs = append(req.Envs, protocol.EnvSpec{
			Name:           e.Name,
			BaseDir:        e.BaseDir,
			Mode:           e.Mode,
			Port:           e.Port,
			DesiredRunning: e.DesiredRunning,
		})
	}
	var out protocol.SyncResponse
	if err := s.tunnels.Call(ctx, hostID, protocol.OpSync, "", req, &out); err != nil {
		return err
	}
	if err := s.store.UpdateEnvStatus(hostID, out.Envs, nowUTC()); err != nil {
		return err
	}
	return nil
}

// syncOnlineHosts polls every connected host with bounded concurrency.
func (s *Server) syncOnlineHosts() {
	ids := s.tunnels.OnlineHosts()
	if len(ids) == 0 {
		return
	}
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for id := range ids {
		wg.Add(1)
		go func(hostID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(s.bgCtx, 20*time.Second)
			defer cancel()
			if err := s.syncHost(ctx, hostID); err != nil && !errors.Is(err, ErrHostOffline) {
				s.logf("sync host %s: %v", hostID, err)
			}
		}(id)
	}
	wg.Wait()
}

// requestSync triggers a best-effort sync of one host after a configuration
// change and returns the latest stored environments.
func (s *Server) requestSync(hostID string) {
	if !s.tunnels.Online(hostID) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.syncHost(ctx, hostID); err != nil && !errors.Is(err, ErrHostOffline) {
		s.logf("sync host %s after change: %v", hostID, err)
	}
}
