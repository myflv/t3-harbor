// Package hub implements the T3 Harbor hub: console API, host-based routing,
// agent tunnel termination, environment reverse proxying and TLS management.
package hub

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Version is reported by /api/health and the console. Release builds
// override it with -ldflags "-X github.com/myflv/t3-harbor/internal/hub.Version=vX.Y.Z".
var Version = "0.3.0"

// Config configures a hub Server.
type Config struct {
	// Addr is the listen address (used to derive the default public port).
	Addr string
	// DataDir holds harbor.db, TLS material and any local state.
	DataDir string
	// Domain / PublicPort optionally seed the domain settings on first boot.
	Domain     string
	PublicPort int
	// Bootstrap admin account created when the users table is empty.
	AdminUsername string
	AdminPassword string
	AdminName     string
	// SyncInterval controls how often online agents are polled for env status.
	SyncInterval time.Duration
	Log          *log.Logger
	// DisableBackground is used by tests that drive sync manually.
	DisableBackground bool
}

// Server is the hub: it owns storage, tunnels, proxying, certificates and the
// console HTTP API.
type Server struct {
	cfg     Config
	store   *Store
	assets  fs.FS
	log     *log.Logger
	version string
	started time.Time

	tunnels *TunnelManager
	proxy   *EnvProxy
	certs   *CertManager
	limiter *loginLimiter
	mux     *http.ServeMux

	// httpClient is used for ACME and DNS provider API calls.
	httpClient *http.Client
	// acmePropagationDelay pauses between writing TXT records and asking the
	// CA to validate them. Tests set it to zero.
	acmePropagationDelay time.Duration

	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	setupMu sync.Mutex // serializes the first-run admin setup wizard

	syncMu sync.Map // hostID -> *sync.Mutex

	deviceMu    sync.Mutex
	deviceCache map[string]sessionCacheEntry

	acmeMu  sync.Mutex // serializes certificate issuance
	renewMu sync.Mutex
}

// NewServer opens storage, bootstraps the first admin account and prepares
// the HTTP handler. Call Close to release resources.
func NewServer(cfg Config, assets fs.FS) (*Server, error) {
	if cfg.Addr == "" {
		cfg.Addr = ":18443"
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "./data"
	}
	if cfg.SyncInterval <= 0 {
		cfg.SyncInterval = 5 * time.Second
	}
	if cfg.AdminUsername == "" {
		cfg.AdminUsername = "admin"
	}
	if cfg.AdminName == "" {
		cfg.AdminName = "管理员"
	}
	if cfg.Log == nil {
		cfg.Log = log.New(os.Stderr, "", log.LstdFlags)
	}
	if assets == nil {
		assets = emptyFS{}
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	store, err := OpenStore(filepath.Join(cfg.DataDir, "harbor.db"))
	if err != nil {
		return nil, err
	}

	s := &Server{
		cfg:         cfg,
		store:       store,
		assets:      assets,
		log:         cfg.Log,
		version:     Version,
		started:     time.Now().UTC(),
		limiter:     newLoginLimiter(30, time.Minute),
		mux:         http.NewServeMux(),
		deviceCache: map[string]sessionCacheEntry{},
		httpClient: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			IdleConnTimeout:       90 * time.Second,
		}},
		acmePropagationDelay: 20 * time.Second,
	}
	s.bgCtx, s.bgCancel = context.WithCancel(context.Background())

	if err := s.seedSettings(); err != nil {
		_ = store.Close()
		return nil, err
	}
	if err := s.bootstrapAdmin(); err != nil {
		_ = store.Close()
		return nil, err
	}
	s.tunnels = newTunnelManager(store, s.logf)
	s.tunnels.onConnect = func(hostID string) {
		ctx, cancel := context.WithTimeout(s.bgCtx, 40*time.Second)
		defer cancel()
		if err := s.syncHost(ctx, hostID); err != nil && !errors.Is(err, ErrHostOffline) {
			s.logf("initial sync for host %s failed: %v", hostID, err)
		}
	}
	s.tunnels.onDisconnect = func(hostID string) {
		// Drop pooled upstream connections bound to the dead tunnel so new
		// requests dial fresh streams once the host returns.
		s.proxy.transport.CloseIdleConnections()
	}
	s.proxy = newEnvProxy(s)
	s.certs, err = newCertManager(s)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("certificates: %w", err)
	}
	s.registerAPIRoutes()
	if !cfg.DisableBackground {
		s.startBackground()
	}
	return s, nil
}

// Close stops background work, closes tunnels and the database.
func (s *Server) Close() error {
	s.bgCancel()
	s.tunnels.CloseAll()
	s.bgWG.Wait()
	return s.store.Close()
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logf("panic serving %s %s: %v", r.Method, r.URL.Path, rec)
				writeError(w, http.StatusInternalServerError, "服务器内部错误")
			}
		}()
		s.dispatch(w, r)
	})
}

// Store exposes the persistence layer (used by tests and tools).
func (s *Server) Store() *Store { return s.store }

// SetupRequired reports whether the instance still has no accounts and must
// be initialized through the first-run wizard (or an explicit --admin-password
// bootstrap on a later start).
func (s *Server) SetupRequired() bool {
	n, err := s.store.CountUsers()
	return err == nil && n == 0
}

// CertManager returns the certificate manager.
func (s *Server) CertManager() *CertManager { return s.certs }

func (s *Server) logf(format string, args ...any) {
	s.log.Printf(format, args...)
}

func (s *Server) seedSettings() error {
	if _, ok, err := s.store.GetSetting("domain"); err != nil {
		return err
	} else if !ok {
		ds := DomainSettings{}
		if s.cfg.Domain != "" {
			d, err := normalizeDomain(s.cfg.Domain)
			if err != nil {
				return fmt.Errorf("invalid --domain: %w", err)
			}
			ds.Domain = d
		}
		if s.cfg.PublicPort > 0 {
			ds.PublicPort = s.cfg.PublicPort
		}
		if err := s.saveDomainSettings(ds); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) bootstrapAdmin() error {
	n, err := s.store.CountUsers()
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	// Without an explicit password the instance starts uninitialized and the
	// console shows the first-run wizard to create the admin account.
	if s.cfg.AdminPassword == "" {
		return nil
	}
	if err := validatePassword(s.cfg.AdminPassword); err != nil {
		return fmt.Errorf("invalid --admin-password: %w", err)
	}
	hash, err := HashPassword(s.cfg.AdminPassword)
	if err != nil {
		return err
	}
	username := strings.ToLower(strings.TrimSpace(s.cfg.AdminUsername))
	if !usernameRE.MatchString(username) {
		return fmt.Errorf("invalid --admin-user %q", username)
	}
	u := &User{
		ID:           newID("usr"),
		Username:     username,
		Name:         s.cfg.AdminName,
		PasswordHash: hash,
		Role:         RoleAdmin,
		CreatedAt:    nowUTC(),
	}
	return s.store.CreateUser(u)
}

func generatePassword(n int) string {
	const alphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789"
	out := make([]byte, n)
	for i := range out {
		v, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic("crypto/rand unavailable")
		}
		out[i] = alphabet[v.Int64()]
	}
	return string(out)
}

// ---------- Settings helpers ----------

func (s *Server) domainSettings() DomainSettings {
	var ds DomainSettings
	raw, ok, err := s.store.GetSetting("domain")
	if err == nil && ok {
		_ = jsonUnmarshal(raw, &ds)
	}
	if ds.PublicPort == 0 {
		ds.PublicPort = parsePortFromAddr(s.cfg.Addr)
	}
	if ds.Scheme != "http" {
		ds.Scheme = "https"
	}
	return ds
}

func (s *Server) saveDomainSettings(ds DomainSettings) error {
	return s.store.SetSetting("domain", mustJSON(ds))
}

// publicPort returns the effective public port for generated URLs.
func (s *Server) publicPort() int {
	ds := s.domainSettings()
	if ds.PublicPort > 0 {
		return ds.PublicPort
	}
	if p := parsePortFromAddr(s.cfg.Addr); p > 0 {
		return p
	}
	return 18443
}

func hostWithPort(host string, port int) string {
	if port <= 0 || port == 443 {
		return host
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// envURL builds the public URL of an environment, or "" when no domain is configured.
func (s *Server) envURL(name string) string {
	ds := s.domainSettings()
	if ds.Domain == "" {
		return ""
	}
	return ds.Scheme + "://" + hostWithPort(name+"."+ds.Domain, s.publicPort())
}

// consoleURL builds the public URL of the console, or "" when no domain is configured.
func (s *Server) consoleURL() string {
	ds := s.domainSettings()
	if ds.Domain == "" {
		return ""
	}
	return ds.Scheme + "://" + hostWithPort("connect."+ds.Domain, s.publicPort())
}

// ---------- HTTP dispatch ----------

func (s *Server) dispatch(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/tunnel" {
		s.tunnels.HandleTunnel(w, r)
		return
	}

	host := stripPort(r.Host)
	ds := s.domainSettings()
	role, label := classifyHost(host, ds)

	if role == hostEnv {
		s.proxy.ServeEnv(w, r, label)
		return
	}

	// Console host (connect.<domain>, the bare domain, localhost or an IP).
	s.serveConsole(w, r)
}

type hostRole int

const (
	hostConsole hostRole = iota
	hostEnv
)

// classifyHost decides whether a Host header addresses the console or an env.
func classifyHost(host string, ds DomainSettings) (hostRole, string) {
	if ds.Domain == "" || host == "" {
		return hostConsole, ""
	}
	if host == ds.Domain || host == "connect."+ds.Domain {
		return hostConsole, ""
	}
	suffix := "." + ds.Domain
	if strings.HasSuffix(host, suffix) {
		label := strings.TrimSuffix(host, suffix)
		if label != "" && !strings.Contains(label, ".") && dnsLabelRE.MatchString(label) {
			return hostEnv, label
		}
	}
	return hostConsole, ""
}

func (s *Server) serveConsole(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/api/health":
		s.handleHealth(w, r)
		return
	case p == "/api" || strings.HasPrefix(p, "/api/"):
		// CSRF: browser-initiated writes must come from this exact origin.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" && !originMatchesHost(origin, r.Host) {
				writeError(w, http.StatusForbidden, "跨站请求被拒绝")
				return
			}
		}
		s.mux.ServeHTTP(w, r)
		return
	default:
		s.serveSPA(w, r)
	}
}

func originMatchesHost(origin, host string) bool {
	o := strings.TrimSpace(origin)
	lower := strings.ToLower(o)
	if i := strings.Index(o, "://"); i >= 0 {
		o = o[i+3:]
	}
	o = strings.TrimSuffix(o, "/")
	if strings.EqualFold(o, host) {
		return true
	}
	if strings.HasPrefix(lower, "https://") {
		return strings.EqualFold(strings.TrimSuffix(host, ":443"), o) || strings.EqualFold(o+":443", host)
	}
	if strings.HasPrefix(lower, "http://") {
		return strings.EqualFold(strings.TrimSuffix(host, ":80"), o) || strings.EqualFold(o+":80", host)
	}
	return false
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.db.PingContext(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "degraded", "service": "t3harbor", "version": s.version})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": "t3harbor",
		"version": s.version,
		"time":    nowUTC(),
	})
}

// handleAPINotFound returns JSON 404 for unknown API paths.
func (s *Server) handleAPINotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "接口不存在")
}

// ---------- SPA ----------

func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}
	if f, err := s.assets.Open(name); err == nil {
		stat, statErr := f.Stat()
		_ = f.Close()
		if statErr == nil && !stat.IsDir() {
			s.serveAsset(w, r, name)
			return
		}
	}
	if strings.HasPrefix(name, "assets/") || r.URL.Path == "/favicon.ico" {
		http.NotFound(w, r)
		return
	}
	s.serveAsset(w, r, "index.html")
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	data, err := fs.ReadFile(s.assets, name)
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("frontend not built: run `pnpm build` in web/ and rebuild the binary\n"))
		return
	}
	switch path.Ext(name) {
	case ".html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
	case ".js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case ".css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case ".svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	case ".woff2":
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case ".png", ".ico":
		w.Header().Set("Content-Type", "image/png")
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

type emptyFS struct{}

func (emptyFS) Open(name string) (fs.File, error) { return nil, fs.ErrNotExist }
