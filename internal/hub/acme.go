package hub

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/acme"
)

const defaultACMEDirectory = "https://acme-v02.api.letsencrypt.org/directory"

// loadACMEConfig returns the stored ACME configuration with defaults.
func (s *Server) loadACMEConfig() ACMEConfig {
	cfg := ACMEConfig{AutoRenew: true, DirectoryURL: defaultACMEDirectory, Route53Region: "us-east-1"}
	if raw, ok, err := s.store.GetSetting("acme"); err == nil && ok {
		_ = jsonUnmarshal(raw, &cfg)
	}
	if cfg.DirectoryURL == "" {
		cfg.DirectoryURL = defaultACMEDirectory
	}
	if cfg.Route53Region == "" {
		cfg.Route53Region = "us-east-1"
	}
	return cfg
}

func (s *Server) saveACMEConfig(cfg ACMEConfig) error {
	return s.store.SetSetting("acme", mustJSON(cfg))
}

func (s *Server) acmeAccountKey() (*ecdsa.PrivateKey, error) {
	if raw, ok, err := s.store.GetSetting("acme_account_key"); err == nil && ok {
		if block, _ := pem.Decode([]byte(raw)); block != nil {
			if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
				return key, nil
			}
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	pemData := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	if err := s.store.SetSetting("acme_account_key", pemData); err != nil {
		return nil, err
	}
	return key, nil
}

func orderAccountExists(err error) bool {
	if err == nil {
		return false
	}
	var ae *acme.Error
	if errors.As(err, &ae) {
		if ae.StatusCode == http.StatusConflict {
			return true
		}
		if ae.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(ae.Detail), "exist") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(err.Error()), "already exists") ||
		strings.Contains(strings.ToLower(err.Error()), "account already")
}

// issueCertificate runs a complete ACME DNS-01 order for the configured domain
// and wildcard, activates the resulting certificate and persists it.
func (s *Server) issueCertificate(ctx context.Context) error {
	s.acmeMu.Lock()
	defer s.acmeMu.Unlock()

	cfg := s.loadACMEConfig()
	ds := s.domainSettings()
	if ds.Domain == "" {
		return errors.New("请先配置访问域名")
	}
	if err := cfg.ready(); err != nil {
		return err
	}
	provider, err := newDNSProvider(cfg, s.httpClient)
	if err != nil {
		return err
	}
	accountKey, err := s.acmeAccountKey()
	if err != nil {
		return fmt.Errorf("创建 ACME 账户密钥失败：%w", err)
	}
	client := &acme.Client{
		Key:          accountKey,
		HTTPClient:   s.httpClient,
		DirectoryURL: cfg.DirectoryURL,
	}
	if _, err := client.Register(ctx, &acme.Account{Contact: []string{"mailto:" + cfg.Email}}, acme.AcceptTOS); err != nil && !orderAccountExists(err) {
		return fmt.Errorf("注册 ACME 账户失败：%w", err)
	}

	order, err := client.AuthorizeOrder(ctx, []acme.AuthzID{
		{Type: "dns", Value: ds.Domain},
		{Type: "dns", Value: "*." + ds.Domain},
	})
	if err != nil {
		return fmt.Errorf("创建 ACME 订单失败：%w", err)
	}

	type challenge struct {
		authz *acme.Authorization
		chal  *acme.Challenge
		fqdn  string
		value string
	}
	var challenges []challenge
	defer func() {
		for _, ch := range challenges {
			cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if err := provider.Cleanup(cctx, ch.fqdn, ch.value); err != nil {
				s.logf("acme: cleanup TXT %s: %v", ch.fqdn, err)
			}
			cancel()
		}
	}()

	for _, zurl := range order.AuthzURLs {
		authz, err := client.GetAuthorization(ctx, zurl)
		if err != nil {
			return fmt.Errorf("读取 ACME 授权信息失败：%w", err)
		}
		if authz.Status == acme.StatusValid {
			continue
		}
		var dns01 *acme.Challenge
		for _, ch := range authz.Challenges {
			if ch.Type == "dns-01" {
				dns01 = ch
				break
			}
		}
		if dns01 == nil {
			return errors.New("ACME 服务没有提供 DNS-01 验证方式")
		}
		value, err := client.DNS01ChallengeRecord(dns01.Token)
		if err != nil {
			return fmt.Errorf("计算 DNS-01 记录值失败：%w", err)
		}
		domain := strings.TrimPrefix(authz.Identifier.Value, "*.")
		fqdn := "_acme-challenge." + domain
		if err := provider.Present(ctx, fqdn, value); err != nil {
			return fmt.Errorf("写入 DNS TXT 记录失败：%w", err)
		}
		challenges = append(challenges, challenge{authz: authz, chal: dns01, fqdn: fqdn, value: value})
	}

	// Give DNS changes a moment to propagate before asking the CA to validate.
	if s.acmePropagationDelay > 0 && len(challenges) > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.acmePropagationDelay):
		}
	}
	for _, ch := range challenges {
		if _, err := client.Accept(ctx, ch.chal); err != nil {
			return fmt.Errorf("提交 ACME 验证失败：%w", err)
		}
	}
	for _, ch := range challenges {
		if _, err := client.WaitAuthorization(ctx, ch.authz.URI); err != nil {
			return fmt.Errorf("ACME DNS-01 验证未通过：%w", err)
		}
	}

	csr, keyPEM, err := newCSR([]string{ds.Domain, "*." + ds.Domain})
	if err != nil {
		return err
	}
	derChain, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
	if err != nil {
		return fmt.Errorf("签发证书失败：%w", err)
	}
	var certPEM strings.Builder
	for _, der := range derChain {
		certPEM.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	}
	if err := s.certs.ActivateACME(certPEM.String(), keyPEM); err != nil {
		return err
	}
	s.logf("acme: certificate issued for %s and *.%s (%d intermediates)", ds.Domain, ds.Domain, len(derChain)-1)
	return nil
}

func newCSR(domains []string) ([]byte, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	tmpl := &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: domains[0]},
		DNSNames: domains,
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		return nil, "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, "", err
	}
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return der, keyPEM, nil
}

// maybeAutoRenew renews an ACME certificate that expires within 30 days.
// It is safe to call from any instance; a mutex prevents overlapping runs.
func (s *Server) maybeAutoRenew() {
	s.renewMu.Lock()
	defer s.renewMu.Unlock()

	cfg := s.loadACMEConfig()
	if !cfg.AutoRenew {
		return
	}
	state := s.certs.State()
	if state.Mode != "acme" || state.NotAfter.IsZero() {
		return
	}
	if time.Until(state.NotAfter) > 30*24*time.Hour {
		return
	}
	if ds := s.domainSettings(); ds.Domain == "" {
		return
	}
	if err := cfg.ready(); err != nil {
		s.logf("acme auto-renew skipped: %v", err)
		return
	}
	s.logf("acme: certificate expires %s, renewing", state.NotAfter.Format(time.RFC3339))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := s.issueCertificate(ctx); err != nil {
		s.logf("acme auto-renew failed: %v", err)
		s.certs.setLastError(truncate(err.Error(), 300))
		s.audit(nil, nil, "证书自动续期失败", s.domainSettings().Domain, err.Error(), "fail")
		return
	}
	s.audit(nil, nil, "证书自动续期", s.domainSettings().Domain, "ACME DNS-01", "ok")
}
