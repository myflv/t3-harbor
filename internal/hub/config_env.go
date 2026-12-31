package hub

import (
	"fmt"
	"strconv"
	"strings"
)

// DefaultPort is the default Hub listen port and public URL port.
const DefaultPort = 18443

// ConfigFromEnv builds a Hub configuration from T3HARBOR_* environment
// variables. Domain, port, TLS mode and DNS credentials are deployment
// configuration; the admin account is created only through the first-run
// setup wizard.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	port := DefaultPort
	if raw := strings.TrimSpace(getenv("T3HARBOR_PORT")); raw != "" {
		p, err := strconv.Atoi(raw)
		if err != nil || !validPort(p) {
			return Config{}, fmt.Errorf("T3HARBOR_PORT 必须是 1-65535 的整数")
		}
		port = p
	}

	scheme := strings.ToLower(strings.TrimSpace(getenv("T3HARBOR_SCHEME")))
	if scheme == "" {
		scheme = "https"
	}
	if scheme != "https" && scheme != "http" {
		return Config{}, fmt.Errorf("T3HARBOR_SCHEME 只能是 http 或 https")
	}

	domain, err := normalizeDomain(getenv("T3HARBOR_DOMAIN"))
	if err != nil {
		return Config{}, fmt.Errorf("T3HARBOR_DOMAIN: %w", err)
	}

	dataDir := strings.TrimSpace(getenv("T3HARBOR_DATA_DIR"))
	if dataDir == "" {
		dataDir = "./data"
	}

	acmeCfg, err := acmeConfigFromEnv(getenv)
	if err != nil {
		return Config{}, err
	}

	return Config{
		Addr:       ":" + strconv.Itoa(port),
		PublicPort: port,
		DataDir:    dataDir,
		Domain:     domain,
		Scheme:     scheme,
		ACME:       acmeCfg,
	}, nil
}

// acmeConfigFromEnv maps the provider-neutral T3HARBOR_DNS_AK / T3HARBOR_DNS_SK
// pair onto the selected DNS provider. When credentials are supplied without
// an explicit provider, Tencent Cloud DNSPod is assumed (the documented default).
func acmeConfigFromEnv(getenv func(string) string) (ACMEConfig, error) {
	provider := strings.ToLower(strings.TrimSpace(getenv("T3HARBOR_DNS_PROVIDER")))
	ak := strings.TrimSpace(getenv("T3HARBOR_DNS_AK"))
	sk := strings.TrimSpace(getenv("T3HARBOR_DNS_SK"))
	hook := strings.TrimSpace(getenv("T3HARBOR_DNS_HOOK"))
	if provider == "" {
		switch {
		case ak != "" || sk != "":
			provider = "tencentcloud"
		case hook != "":
			provider = "hook"
		}
	}

	cfg := ACMEConfig{
		Provider:        provider,
		Email:           strings.TrimSpace(getenv("T3HARBOR_ACME_EMAIL")),
		DirectoryURL:    strings.TrimSpace(getenv("T3HARBOR_ACME_DIRECTORY_URL")),
		AutoRenew:       true,
		Route53Region:   strings.TrimSpace(getenv("T3HARBOR_ROUTE53_REGION")),
		HuaweiProjectID: strings.TrimSpace(getenv("T3HARBOR_HUAWEI_PROJECT_ID")),
	}
	switch provider {
	case "":
	case "tencentcloud":
		cfg.TencentSecretID, cfg.TencentSecretKey = ak, sk
	case "cloudflare":
		token := strings.TrimSpace(getenv("T3HARBOR_DNS_TOKEN"))
		if token == "" {
			token = ak
		}
		cfg.CloudflareToken = token
	case "aliyun":
		cfg.AliyunAccessKeyID, cfg.AliyunAccessKeySecret = ak, sk
	case "huawei":
		cfg.HuaweiAccessKey, cfg.HuaweiSecretKey = ak, sk
	case "route53":
		cfg.Route53AccessKey, cfg.Route53SecretKey = ak, sk
	case "hook":
		cfg.HookCommand = hook
	default:
		return ACMEConfig{}, fmt.Errorf("不支持的 T3HARBOR_DNS_PROVIDER %q", provider)
	}
	if err := normalizeACMEConfig(&cfg); err != nil {
		return ACMEConfig{}, err
	}
	return cfg, nil
}
