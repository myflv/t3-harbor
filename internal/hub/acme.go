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
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/acme"
)

const defaultACMEDirectory = "https://acme-v02.api.letsencrypt.org/directory"

// normalizeACMEConfig trims and validates environment-provided ACME/DNS
// settings. Missing credentials are allowed here; issuance reports them.
func normalizeACMEConfig(c *ACMEConfig) error {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	c.Email = strings.TrimSpace(c.Email)
	c.DirectoryURL = strings.TrimSpace(c.DirectoryURL)
	if c.DirectoryURL == "" {
		c.DirectoryURL = defaultACMEDirectory
	}
	u, err := url.Parse(c.DirectoryURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("ACME Directory URL 不合法")
	}
	if c.Email != "" && (!strings.Contains(c.Email, "@") || strings.ContainsAny(c.Email, " \t\r\n")) {
		return errors.New("ACME 邮箱格式不正确")
	}
	c.Route53Region = strings.TrimSpace(c.Route53Region)
	if c.Route53Region == "" {
		c.Route53Region = "us-east-1"
	}
	c.HuaweiProjectID = strings.TrimSpace(c.HuaweiProjectID)
	c.TencentSecretID = strings.TrimSpace(c.TencentSecretID)
	c.TencentSecretKey = strings.TrimSpace(c.TencentSecretKey)
	c.CloudflareToken = strings.TrimSpace(c.CloudflareToken)
	c.AliyunAccessKeyID = strings.TrimSpace(c.AliyunAccessKeyID)
	c.AliyunAccessKeySecret = strings.TrimSpace(c.AliyunAccessKeySecret)
	c.HuaweiAccessKey = strings.TrimSpace(c.HuaweiAccessKey)
	c.HuaweiSecretKey = strings.TrimSpace(c.HuaweiSecretKey)
	c.Route53AccessKey = strings.TrimSpace(c.Route53AccessKey)
	c.Route53SecretKey = strings.TrimSpace(c.Route53SecretKey)
	c.HookCommand = strings.TrimSpace(c.HookCommand)
	switch c.Provider {
	case "", "tencentcloud", "cloudflare", "aliyun", "huawei", "route53", "hook":
	default:
		return fmt.Errorf("不支持的 DNS 服务商 %q", c.Provider)
	}
	return nil
}

// loadACMEConfig returns the environment-backed ACME configuration.
func (s *Server) loadACMEConfig() ACMEConfig { return s.cfg.ACME }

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
	account := &acme.Account{}
	if cfg.Email != "" {
		account.Contact = []string{"mailto:" + cfg.Email}
	}
	if _, err := client.Register(ctx, account, acme.AcceptTOS); err != nil && !orderAccountExists(err) {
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

// EnsureCertificate obtains an ACME certificate before the server starts when
// HTTPS is enabled, a domain is configured and DNS credentials are supplied.
// It is a no-op when ACME is not configured or the active ACME certificate is
// valid for more than 30 days. On failure the caller keeps the self-signed
// certificate and the background loop retries later.
func (s *Server) EnsureCertificate(ctx context.Context) error {
	ds := s.domainSettings()
	if ds.Scheme != "https" || ds.Domain == "" {
		return nil
	}
	cfg := s.loadACMEConfig()
	if strings.TrimSpace(cfg.Provider) == "" {
		return nil
	}
	if err := cfg.ready(); err != nil {
		return err
	}
	state := s.certs.State()
	if state.Mode == "acme" && s.certs.coversDomain() && time.Until(state.NotAfter) > 30*24*time.Hour {
		return nil
	}
	s.logf("acme: requesting certificate for %s and *.%s via %s", ds.Domain, ds.Domain, cfg.Provider)
	if err := s.issueCertificate(ctx); err != nil {
		s.certs.setLastError(truncate(err.Error(), 300))
		s.audit(nil, nil, "申请 ACME 证书失败", ds.Domain, err.Error(), "fail")
		return err
	}
	s.audit(nil, nil, "申请 ACME 证书", ds.Domain, "DNS-01 · "+cfg.Provider, "ok")
	return nil
}

// maybeAutoRenew renews an ACME certificate that expires within 30 days and
// retries startup issuance that failed while keeping the self-signed fallback.
// It is safe to call from any instance; a mutex prevents overlapping runs.
func (s *Server) maybeAutoRenew() {
	s.renewMu.Lock()
	defer s.renewMu.Unlock()

	ds := s.domainSettings()
	if ds.Scheme != "https" || ds.Domain == "" {
		return
	}
	cfg := s.loadACMEConfig()
	if strings.TrimSpace(cfg.Provider) == "" || !cfg.AutoRenew {
		return
	}
	if err := cfg.ready(); err != nil {
		s.logf("acme skipped: %v", err)
		return
	}
	state := s.certs.State()
	if state.Mode == "acme" && s.certs.coversDomain() && time.Until(state.NotAfter) > 30*24*time.Hour {
		return
	}
	action := "申请 ACME 证书"
	if state.Mode == "acme" {
		action = "证书自动续期"
	}
	if state.Mode == "acme" && !state.NotAfter.IsZero() {
		s.logf("acme: certificate expires %s, renewing", state.NotAfter.Format(time.RFC3339))
	} else {
		s.logf("acme: retrying certificate issuance for %s", ds.Domain)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := s.issueCertificate(ctx); err != nil {
		s.logf("acme %s failed: %v", action, err)
		s.certs.setLastError(truncate(err.Error(), 300))
		s.audit(nil, nil, action+"失败", ds.Domain, err.Error(), "fail")
		return
	}
	s.audit(nil, nil, action, ds.Domain, "DNS-01", "ok")
}
