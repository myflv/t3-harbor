package hub

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/myflv/t3-harbor/internal/protocol"
)

// Role values.
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// User is a console account. Accounts are created by admins only.
type User struct {
	ID                 string     `json:"id"`
	Username           string     `json:"username"`
	Name               string     `json:"name"`
	PasswordHash       string     `json:"-"`
	Role               string     `json:"role"`
	Disabled           bool       `json:"disabled"`
	MustChangePassword bool       `json:"mustChangePassword"`
	FailedLogins       int        `json:"-"`
	LockedUntil        *time.Time `json:"-"`
	CreatedAt          time.Time  `json:"createdAt"`
	LastLoginAt        *time.Time `json:"lastLoginAt"`
	Self               bool       `json:"self,omitempty"`
}

// LoginSession is a console login backed by a hashed cookie token.
type LoginSession struct {
	ID        string
	UserID    string
	TokenHash string
	UserAgent string
	IP        string
	CreatedAt time.Time
	ExpiresAt time.Time
	RevokedAt *time.Time
}

// Host is a machine running t3harbor-agent, authenticated by a per-host token.
type Host struct {
	ID           string     `json:"id"`
	OwnerID      string     `json:"ownerId"`
	Name         string     `json:"name"`
	TokenHash    string     `json:"-"`
	TokenPrefix  string     `json:"tokenPrefix"`
	AgentVersion string     `json:"agentVersion"`
	Platform     string     `json:"platform"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastSeenAt   *time.Time `json:"lastSeenAt"`
	// Runtime fields (not persisted).
	Online   bool   `json:"online"`
	Owner    string `json:"ownerName,omitempty"`
	EnvCount int    `json:"envCount"`
}

// Env is one t3code instance hosted by a Host and exposed on its own subdomain.
type Env struct {
	ID             string     `json:"id"`
	OwnerID        string     `json:"ownerId"`
	HostID         string     `json:"hostId"`
	Name           string     `json:"name"`
	BaseDir        string     `json:"baseDir"`
	Mode           string     `json:"mode"`
	Port           int        `json:"port"`
	DesiredRunning bool       `json:"desiredRunning"`
	Running        bool       `json:"running"`
	PID            int        `json:"-"`
	LastError      string     `json:"lastError"`
	StatusUpdated  *time.Time `json:"statusUpdatedAt"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	// Runtime / joined fields.
	HostName     string     `json:"hostName,omitempty"`
	HostOnline   bool       `json:"hostOnline"`
	OwnerName    string     `json:"ownerName,omitempty"`
	Addr         string     `json:"addr,omitempty"`
	URL          string     `json:"url,omitempty"`
	Online       bool       `json:"online"`
	DeviceCount  int        `json:"deviceCount"`
	LastActivity *time.Time `json:"lastActivityAt,omitempty"`
}

// PairGrant records that a pairing code was minted for an environment. The
// code itself is consumed and enforced by t3code; the token is never stored.
type PairGrant struct {
	ID        string    `json:"id"`
	EnvID     string    `json:"envId"`
	EnvName   string    `json:"envName"`
	UserID    string    `json:"userId"`
	Label     string    `json:"label"`
	ExpiresAt time.Time `json:"expiresAt"`
	CreatedAt time.Time `json:"createdAt"`
}

// AuditEntry is one append-only audit record.
type AuditEntry struct {
	ID        int64     `json:"id"`
	ActorID   string    `json:"actorId"`
	ActorName string    `json:"actorName"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Detail    string    `json:"detail,omitempty"`
	IP        string    `json:"ip"`
	Result    string    `json:"result"`
	CreatedAt time.Time `json:"createdAt"`
}

// DomainSettings controls public addressing derived from the server config.
type DomainSettings struct {
	Domain     string `json:"domain"`
	PublicPort int    `json:"publicPort"`
	// Scheme is the public URL scheme: "https" (default) or "http".
	Scheme string `json:"scheme,omitempty"`
}

// ACMEConfig holds DNS-01 issuance settings, configured from environment
// variables on startup.
type ACMEConfig struct {
	Provider     string
	Email        string
	DirectoryURL string
	AutoRenew    bool

	TencentSecretID       string
	TencentSecretKey      string
	CloudflareToken       string
	AliyunAccessKeyID     string
	AliyunAccessKeySecret string
	HuaweiAccessKey       string
	HuaweiSecretKey       string
	HuaweiProjectID       string
	Route53AccessKey      string
	Route53SecretKey      string
	Route53Region         string
	HookCommand           string
}

// TLSState is the active certificate stored in settings.
type TLSState struct {
	Mode      string    `json:"mode"` // selfsigned | custom | acme
	CertPEM   string    `json:"certPem,omitempty"`
	KeyPEM    string    `json:"keyPem,omitempty"`
	Domains   []string  `json:"domains"`
	Issuer    string    `json:"issuer"`
	NotBefore time.Time `json:"notBefore"`
	NotAfter  time.Time `json:"notAfter"`
	UpdatedAt time.Time `json:"updatedAt"`
	LastError string    `json:"lastError,omitempty"`
}

// DeviceView is one paired device (t3code session) joined with its env/host.
type DeviceView struct {
	ID              string     `json:"id"`
	Label           string     `json:"label"`
	EnvID           string     `json:"envId"`
	EnvName         string     `json:"envName"`
	HostName        string     `json:"hostName"`
	HostOnline      bool       `json:"hostOnline"`
	Online          bool       `json:"online"`
	UserAgent       string     `json:"userAgent,omitempty"`
	IP              string     `json:"ip,omitempty"`
	DeviceType      string     `json:"deviceType,omitempty"`
	OS              string     `json:"os,omitempty"`
	Browser         string     `json:"browser,omitempty"`
	Connected       bool       `json:"connected"`
	IssuedAt        time.Time  `json:"issuedAt"`
	ExpiresAt       time.Time  `json:"expiresAt"`
	LastConnectedAt *time.Time `json:"lastConnectedAt,omitempty"`
	Stale           bool       `json:"stale,omitempty"`
}

// PairView is returned when a new pairing code is minted.
type PairView struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
	EnvName   string    `json:"envName"`
	Label     string    `json:"label"`
}

// OverviewAlert is a derived notice shown on the personal overview.
type OverviewAlert struct {
	Tone  string `json:"tone"` // warn | info
	Title string `json:"title"`
	Body  string `json:"body"`
}

// OverviewView is returned by GET /api/overview.
type OverviewView struct {
	LastPair    *PairView       `json:"lastPair"`
	Alerts      []OverviewAlert `json:"alerts"`
	RecentAudit []AuditEntry    `json:"recentAudit"`
	Counts      OverviewCounts  `json:"counts"`
}

// OverviewCounts are personal totals for the overview cards.
type OverviewCounts struct {
	Envs            int `json:"envs"`
	EnvsOnline      int `json:"envsOnline"`
	Hosts           int `json:"hosts"`
	HostsOnline     int `json:"hostsOnline"`
	Devices         int `json:"devices"`
	DevicesExpiring int `json:"devicesExpiring"`
}

// sessionCacheEntry holds the last device listing fetched from an agent.
type sessionCacheEntry struct {
	Sessions  []protocol.DeviceSession
	FetchedAt time.Time
	OK        bool
}

// MarshalJSON keeps the API shape of Env explicit and stable.
func (e Env) MarshalJSON() ([]byte, error) {
	type alias Env
	return json.Marshal(alias(e))
}

// providerReady reports whether the selected DNS provider has credentials.
func (c ACMEConfig) providerReady() error {
	missing := func(name string) error { return &acmeConfigError{missing: name} }
	switch strings.TrimSpace(c.Provider) {
	case "tencentcloud":
		if strings.TrimSpace(c.TencentSecretID) == "" || strings.TrimSpace(c.TencentSecretKey) == "" {
			return missing("腾讯云 SecretId / SecretKey")
		}
	case "cloudflare":
		if strings.TrimSpace(c.CloudflareToken) == "" {
			return missing("Cloudflare API Token")
		}
	case "aliyun":
		if strings.TrimSpace(c.AliyunAccessKeyID) == "" || strings.TrimSpace(c.AliyunAccessKeySecret) == "" {
			return missing("阿里云 AccessKey")
		}
	case "huawei":
		if strings.TrimSpace(c.HuaweiAccessKey) == "" || strings.TrimSpace(c.HuaweiSecretKey) == "" {
			return missing("华为云 AccessKey / SecretKey")
		}
	case "route53":
		if strings.TrimSpace(c.Route53AccessKey) == "" || strings.TrimSpace(c.Route53SecretKey) == "" {
			return missing("AWS AccessKey / SecretKey")
		}
	case "hook":
		if strings.TrimSpace(c.HookCommand) == "" {
			return missing("自定义 Hook 命令")
		}
	default:
		return missing("DNS 服务商")
	}
	return nil
}

// ready reports whether the configuration can issue an ACME certificate.
// The ACME account email is optional.
func (c ACMEConfig) ready() error {
	return c.providerReady()
}

type acmeConfigError struct{ missing string }

func (e *acmeConfigError) Error() string { return "ACME 配置不完整：" + e.missing }
