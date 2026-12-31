package hub

import (
	"io"
	"log"
	"strings"
	"testing"
)

func envMap(m map[string]string) func(string) string {
	return func(key string) string { return m[key] }
}

func TestConfigFromEnvDefaults(t *testing.T) {
	cfg, err := ConfigFromEnv(envMap(nil))
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}
	if cfg.Addr != ":18443" || cfg.PublicPort != 18443 || cfg.DataDir != "./data" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.Domain != "" || cfg.Scheme != "https" {
		t.Fatalf("unexpected domain/scheme: %+v", cfg)
	}
	if cfg.ACME.Provider != "" || !cfg.ACME.AutoRenew {
		t.Fatalf("unexpected acme defaults: %+v", cfg.ACME)
	}
	if cfg.ACME.DirectoryURL != defaultACMEDirectory || cfg.ACME.Route53Region != "us-east-1" {
		t.Fatalf("unexpected acme url/region: %+v", cfg.ACME)
	}
}

func TestConfigFromEnvFull(t *testing.T) {
	cfg, err := ConfigFromEnv(envMap(map[string]string{
		"T3HARBOR_DOMAIN":             "Example.ORG.",
		"T3HARBOR_PORT":               "7443",
		"T3HARBOR_SCHEME":             "HTTP",
		"T3HARBOR_DATA_DIR":           "/data",
		"T3HARBOR_DNS_PROVIDER":       "aliyun",
		"T3HARBOR_DNS_AK":             " ak-id ",
		"T3HARBOR_DNS_SK":             " sk-secret ",
		"T3HARBOR_ACME_EMAIL":         "ops@example.test",
		"T3HARBOR_ACME_DIRECTORY_URL": "https://acme.example.test/dir",
	}))
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}
	if cfg.Domain != "example.org" || cfg.Scheme != "http" || cfg.Addr != ":7443" || cfg.PublicPort != 7443 || cfg.DataDir != "/data" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.ACME.Provider != "aliyun" || cfg.ACME.AliyunAccessKeyID != "ak-id" || cfg.ACME.AliyunAccessKeySecret != "sk-secret" {
		t.Fatalf("unexpected aliyun acme: %+v", cfg.ACME)
	}
	if cfg.ACME.Email != "ops@example.test" || cfg.ACME.DirectoryURL != "https://acme.example.test/dir" {
		t.Fatalf("unexpected acme email/url: %+v", cfg.ACME)
	}
}

func TestConfigFromEnvDNSProviderMappings(t *testing.T) {
	t.Run("default tencentcloud when only AK/SK are set", func(t *testing.T) {
		cfg, err := ConfigFromEnv(envMap(map[string]string{
			"T3HARBOR_DNS_AK": "sid",
			"T3HARBOR_DNS_SK": "skey",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ACME.Provider != "tencentcloud" || cfg.ACME.TencentSecretID != "sid" || cfg.ACME.TencentSecretKey != "skey" {
			t.Fatalf("unexpected tencent acme: %+v", cfg.ACME)
		}
	})

	t.Run("cloudflare token", func(t *testing.T) {
		cfg, err := ConfigFromEnv(envMap(map[string]string{
			"T3HARBOR_DNS_PROVIDER": "cloudflare",
			"T3HARBOR_DNS_TOKEN":    "cf-token",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ACME.CloudflareToken != "cf-token" {
			t.Fatalf("cloudflare token = %q", cfg.ACME.CloudflareToken)
		}
	})

	t.Run("cloudflare accepts AK", func(t *testing.T) {
		cfg, err := ConfigFromEnv(envMap(map[string]string{
			"T3HARBOR_DNS_PROVIDER": "cloudflare",
			"T3HARBOR_DNS_AK":       "cf-ak-token",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ACME.CloudflareToken != "cf-ak-token" {
			t.Fatalf("cloudflare token = %q", cfg.ACME.CloudflareToken)
		}
	})

	t.Run("huawei", func(t *testing.T) {
		cfg, err := ConfigFromEnv(envMap(map[string]string{
			"T3HARBOR_DNS_PROVIDER":      "huawei",
			"T3HARBOR_DNS_AK":            "hw-ak",
			"T3HARBOR_DNS_SK":            "hw-sk",
			"T3HARBOR_HUAWEI_PROJECT_ID": "proj-1",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ACME.HuaweiAccessKey != "hw-ak" || cfg.ACME.HuaweiSecretKey != "hw-sk" || cfg.ACME.HuaweiProjectID != "proj-1" {
			t.Fatalf("unexpected huawei acme: %+v", cfg.ACME)
		}
	})

	t.Run("route53", func(t *testing.T) {
		cfg, err := ConfigFromEnv(envMap(map[string]string{
			"T3HARBOR_DNS_PROVIDER":   "route53",
			"T3HARBOR_DNS_AK":         "aws-ak",
			"T3HARBOR_DNS_SK":         "aws-sk",
			"T3HARBOR_ROUTE53_REGION": "eu-west-1",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ACME.Route53AccessKey != "aws-ak" || cfg.ACME.Route53SecretKey != "aws-sk" || cfg.ACME.Route53Region != "eu-west-1" {
			t.Fatalf("unexpected route53 acme: %+v", cfg.ACME)
		}
	})

	t.Run("hook", func(t *testing.T) {
		cfg, err := ConfigFromEnv(envMap(map[string]string{
			"T3HARBOR_DNS_PROVIDER": "hook",
			"T3HARBOR_DNS_HOOK":     "echo ok",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ACME.HookCommand != "echo ok" {
			t.Fatalf("hook command = %q", cfg.ACME.HookCommand)
		}
	})
}

func TestConfigFromEnvRejectsInvalid(t *testing.T) {
	cases := []map[string]string{
		{"T3HARBOR_PORT": "abc"},
		{"T3HARBOR_PORT": "0"},
		{"T3HARBOR_PORT": "70000"},
		{"T3HARBOR_SCHEME": "ftp"},
		{"T3HARBOR_DOMAIN": "bad_domain.test"},
		{"T3HARBOR_DNS_PROVIDER": "bogus"},
		{"T3HARBOR_ACME_EMAIL": "not-an-email"},
		{"T3HARBOR_ACME_DIRECTORY_URL": "ftp://example.test/dir"},
	}
	for _, env := range cases {
		if _, err := ConfigFromEnv(envMap(env)); err == nil {
			t.Fatalf("ConfigFromEnv(%v) unexpectedly succeeded", env)
		}
	}
}

func TestNewServerValidatesConfig(t *testing.T) {
	base := func() Config {
		return Config{
			Addr:              "127.0.0.1:18443",
			DataDir:           t.TempDir(),
			Domain:            testDomain,
			PublicPort:        18443,
			DisableBackground: true,
			Log:               log.New(io.Discard, "", 0),
		}
	}
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"invalid domain", func(c *Config) { c.Domain = "bad_domain" }, "域名"},
		{"invalid scheme", func(c *Config) { c.Scheme = "ftp" }, "scheme"},
		{"invalid port", func(c *Config) { c.PublicPort = 70000 }, "port"},
		{"invalid provider", func(c *Config) { c.ACME.Provider = "bogus" }, "不支持的 DNS 服务商"},
		{"invalid email", func(c *Config) { c.ACME.Email = "bad" }, "邮箱"},
		{"invalid directory", func(c *Config) { c.ACME.DirectoryURL = "ftp://x" }, "Directory URL"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			tc.mutate(&cfg)
			srv, err := NewServer(cfg, testAssets())
			if err == nil {
				_ = srv.Close()
				t.Fatal("NewServer unexpectedly succeeded")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err, tc.want)
			}
		})
	}

	cfg := base()
	cfg.Domain = "Example.ORG."
	cfg.Scheme = ""
	cfg.ACME = ACMEConfig{Provider: "tencentcloud", TencentSecretID: "id", TencentSecretKey: "key"}
	srv, err := NewServer(cfg, testAssets())
	if err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	defer srv.Close()
	if srv.cfg.Domain != "example.org" || srv.cfg.Scheme != "https" {
		t.Fatalf("normalized config = %+v", srv.cfg)
	}
	if srv.cfg.ACME.DirectoryURL != defaultACMEDirectory || srv.cfg.ACME.Route53Region != "us-east-1" {
		t.Fatalf("acme defaults = %+v", srv.cfg.ACME)
	}
}
