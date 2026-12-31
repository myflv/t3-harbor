package hub

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (s *Server) settingsView() SettingsView {
	ds := s.domainSettings()
	cfg := s.loadACMEConfig()
	sv := SettingsView{
		Domain:     ds.Domain,
		Scheme:     ds.Scheme,
		PublicPort: s.publicPort(),
		IPv4:       ds.IPv4,
		IPv6:       ds.IPv6,
		ConsoleURL: s.consoleURL(),
		Port:       s.publicPort(),
		TLS:        s.certs.View(),
		ACME:       cfg.Redacted(),
		ACMEHas:    cfg.SecretsConfigured(),
	}
	if ds.Domain != "" {
		sv.EnvExample = s.envURL("box1")
	}
	return sv
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.settingsView()})
}

func (s *Server) handleSettingsAction(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/settings/"), "/")
	switch rest {
	case "domain":
		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleDomainSettings(w, r, u)
	case "acme":
		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleACMESettings(w, r, u)
	case "dns/apply":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleDNSApply(w, r, u)
	case "tls/self-signed":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		if err := s.certs.RegenerateSelfSigned(); err != nil {
			writeError(w, http.StatusInternalServerError, "生成自签证书失败："+err.Error())
			return
		}
		s.audit(u, r, "重新生成自签证书", s.domainSettings().Domain, "", "ok")
		writeJSON(w, http.StatusOK, map[string]any{"settings": s.settingsView()})
	case "tls/upload":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		var req struct {
			CertPEM string `json:"certPem"`
			KeyPEM  string `json:"keyPem"`
		}
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(req.CertPEM) == "" || strings.TrimSpace(req.KeyPEM) == "" {
			writeError(w, http.StatusBadRequest, "请粘贴证书链与私钥")
			return
		}
		if err := s.certs.Upload(req.CertPEM, req.KeyPEM); err != nil {
			s.audit(u, r, "上传证书", "", err.Error(), "fail")
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.audit(u, r, "上传证书", s.domainSettings().Domain, "自定义证书", "ok")
		writeJSON(w, http.StatusOK, map[string]any{"settings": s.settingsView()})
	case "tls/issue":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleIssueCertificate(w, r, u)
	case "check":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleAccessCheck(w, r, u)
	default:
		writeError(w, http.StatusNotFound, "接口不存在")
	}
}

func normalizeIPv4(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	ip := net.ParseIP(value)
	if ip == nil || ip.To4() == nil || strings.Contains(value, ":") {
		return "", errors.New("IPv4 地址格式不正确")
	}
	return ip.To4().String(), nil
}

func normalizeIPv6(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	ip := net.ParseIP(value)
	if ip == nil || ip.To4() != nil {
		return "", errors.New("IPv6 地址格式不正确")
	}
	return ip.String(), nil
}

func (s *Server) handleDomainSettings(w http.ResponseWriter, r *http.Request, u *User) {
	var req struct {
		Domain     string  `json:"domain"`
		PublicPort int     `json:"publicPort"`
		Scheme     string  `json:"scheme"`
		IPv4       *string `json:"ipv4"`
		IPv6       *string `json:"ipv6"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	domain, err := normalizeDomain(req.Domain)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.PublicPort < 0 || req.PublicPort > 65535 {
		writeError(w, http.StatusBadRequest, "端口必须在 1-65535 之间（0 表示使用 Hub 监听端口）")
		return
	}
	prev := s.domainSettings()
	scheme := strings.ToLower(strings.TrimSpace(req.Scheme))
	if scheme == "" {
		scheme = prev.Scheme
	}
	if scheme != "https" && scheme != "http" {
		writeError(w, http.StatusBadRequest, "访问协议只能是 http 或 https")
		return
	}
	ipv4, ipv6 := prev.IPv4, prev.IPv6
	if req.IPv4 != nil {
		if ipv4, err = normalizeIPv4(*req.IPv4); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.IPv6 != nil {
		if ipv6, err = normalizeIPv6(*req.IPv6); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	ds := DomainSettings{Domain: domain, PublicPort: req.PublicPort, Scheme: scheme, IPv4: ipv4, IPv6: ipv6}
	if err := s.saveDomainSettings(ds); err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存域名设置")
		return
	}
	// Self-signed certs are generated for the current names; refresh them.
	if s.certs.State().Mode == "selfsigned" {
		if err := s.certs.RegenerateSelfSigned(); err != nil {
			s.logf("regenerate self-signed: %v", err)
		}
	}
	detail := "外部端口：" + itoa(s.publicPort()) + " · 协议：" + strings.ToUpper(scheme)
	if ipv4 != "" {
		detail += " · IPv4：" + ipv4
	}
	if ipv6 != "" {
		detail += " · IPv6：" + ipv6
	}
	s.audit(u, r, "更新域名设置", domain, detail, "ok")
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.settingsView()})
}

// handleDNSApply writes connect.<domain> and *.<domain> address records with
// the DNS provider account configured in the same domain/DNS settings card.
func (s *Server) handleDNSApply(w http.ResponseWriter, r *http.Request, u *User) {
	ds := s.domainSettings()
	if ds.Domain == "" {
		writeError(w, http.StatusConflict, "请先配置访问域名")
		return
	}
	if ds.IPv4 == "" && ds.IPv6 == "" {
		writeError(w, http.StatusBadRequest, "请先填写服务器 IPv4 或 IPv6 地址并保存")
		return
	}
	cfg := s.loadACMEConfig()
	if err := cfg.providerReady(); err != nil {
		var ce *acmeConfigError
		if errors.As(err, &ce) {
			writeError(w, http.StatusBadRequest, "请先配置 DNS 服务商与云平台账号："+ce.missing)
			return
		}
		writeError(w, http.StatusBadRequest, "DNS 配置不完整")
		return
	}
	provider, err := newDNSProvider(cfg, s.httpClient)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	manager, ok := provider.(DNSRecordManager)
	if !ok {
		writeError(w, http.StatusBadRequest, "当前 DNS 服务商不支持自动写入解析记录")
		return
	}

	type target struct{ fqdn, rtype, value string }
	var targets []target
	names := []string{"connect." + ds.Domain, "*." + ds.Domain}
	if ds.IPv4 != "" {
		for _, name := range names {
			targets = append(targets, target{name, "A", ds.IPv4})
		}
	}
	if ds.IPv6 != "" {
		for _, name := range names {
			targets = append(targets, target{name, "AAAA", ds.IPv6})
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	results := make([]DNSRecordResult, 0, len(targets))
	allOK := true
	for _, t := range targets {
		res := DNSRecordResult{FQDN: t.fqdn, Type: t.rtype, Value: t.value}
		if err := manager.UpsertRecord(ctx, t.fqdn, t.rtype, t.value, 600); err != nil {
			res.Error = err.Error()
			allOK = false
		} else {
			res.OK = true
		}
		results = append(results, res)
	}
	detail := itoa(len(results)) + " 条记录 · 服务商：" + cfg.Provider
	result := "ok"
	if !allOK {
		result = "fail"
		detail += " · 部分失败"
	}
	s.audit(u, r, "写入 DNS 解析记录", ds.Domain, detail, result)
	writeJSON(w, http.StatusOK, map[string]any{"records": results, "ok": allOK, "settings": s.settingsView()})
}

func (s *Server) handleACMESettings(w http.ResponseWriter, r *http.Request, u *User) {
	var req ACMEConfig
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Provider = strings.TrimSpace(req.Provider)
	switch req.Provider {
	case "", "tencentcloud", "cloudflare", "aliyun", "huawei", "route53", "hook":
	default:
		writeError(w, http.StatusBadRequest, "不支持的 DNS 服务商")
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email != "" && (!strings.Contains(req.Email, "@") || strings.ContainsAny(req.Email, " \t\r\n")) {
		writeError(w, http.StatusBadRequest, "ACME 邮箱格式不正确")
		return
	}
	req.DirectoryURL = strings.TrimSpace(req.DirectoryURL)
	if req.DirectoryURL == "" {
		req.DirectoryURL = defaultACMEDirectory
	}
	if u, err := url.Parse(req.DirectoryURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		writeError(w, http.StatusBadRequest, "ACME Directory URL 不合法")
		return
	}
	req.Route53Region = strings.TrimSpace(req.Route53Region)
	if req.Route53Region == "" {
		req.Route53Region = "us-east-1"
	}

	cfg := s.loadACMEConfig()
	cfg.Provider = req.Provider
	cfg.Email = req.Email
	cfg.DirectoryURL = req.DirectoryURL
	cfg.AutoRenew = req.AutoRenew
	cfg.Route53Region = req.Route53Region
	cfg.HuaweiProjectID = strings.TrimSpace(req.HuaweiProjectID)
	cfg.MergeSecrets(req)
	if err := s.saveACMEConfig(cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存 ACME 配置")
		return
	}
	detail := "服务商：" + cfg.Provider
	if cfg.Provider == "" {
		detail = "已停用"
	}
	s.audit(u, r, "更新 ACME 配置", s.domainSettings().Domain, detail, "ok")
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.settingsView()})
}

func (s *Server) handleIssueCertificate(w http.ResponseWriter, r *http.Request, u *User) {
	ds := s.domainSettings()
	if ds.Domain == "" {
		writeError(w, http.StatusConflict, "请先配置访问域名")
		return
	}
	cfg := s.loadACMEConfig()
	if err := cfg.ready(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	if err := s.issueCertificate(ctx); err != nil {
		s.audit(u, r, "申请 ACME 证书失败", ds.Domain, err.Error(), "fail")
		writeError(w, http.StatusBadGateway, "申请证书失败："+err.Error())
		return
	}
	s.audit(u, r, "申请 ACME 证书", ds.Domain, "DNS-01 · "+cfg.Provider, "ok")
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.settingsView()})
}

func (s *Server) handleAccessCheck(w http.ResponseWriter, r *http.Request, u *User) {
	ds := s.domainSettings()
	if ds.Domain == "" {
		writeError(w, http.StatusConflict, "请先配置访问域名")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	var resolved []string
	if addrs, err := net.DefaultResolver.LookupHost(ctx, "connect."+ds.Domain); err == nil {
		resolved = addrs
	}
	var wildcardAddrs []string
	if addrs, err := net.DefaultResolver.LookupHost(ctx, "t3harbor-check."+ds.Domain); err == nil && len(addrs) > 0 {
		wildcardAddrs = addrs
	}
	wildcard := len(wildcardAddrs) > 0

	records := []DNSRecordCheck{}
	addRecords := func(fqdn string, addrs []string) {
		for _, want := range []struct{ value, rtype string }{{ds.IPv4, "A"}, {ds.IPv6, "AAAA"}} {
			if want.value == "" {
				continue
			}
			rc := DNSRecordCheck{FQDN: fqdn, Type: want.rtype, Value: want.value, Resolved: addrs}
			wantIP := net.ParseIP(want.value)
			for _, addr := range addrs {
				if gotIP := net.ParseIP(addr); gotIP != nil && wantIP != nil && gotIP.Equal(wantIP) {
					rc.OK = true
					break
				}
			}
			records = append(records, rc)
		}
	}
	if ds.Domain != "" {
		addRecords("connect."+ds.Domain, resolved)
		addRecords("*."+ds.Domain, wildcardAddrs)
	}

	certOK := s.certs.coversDomain()
	result := map[string]any{
		"domain":          ds.Domain,
		"scheme":          ds.Scheme,
		"consoleUrl":      s.consoleURL(),
		"envExample":      s.envURL("box1"),
		"resolved":        resolved,
		"wildcard":        wildcard,
		"records":         records,
		"tlsCoversDomain": certOK,
		"tlsMode":         s.certs.State().Mode,
		"ok":              len(resolved) > 0 && wildcard,
	}
	writeJSON(w, http.StatusOK, map[string]any{"check": result})
}

var _ = errors.Is
