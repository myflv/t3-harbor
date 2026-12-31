// Package agent implements t3harbor-agent: the host-side daemon that keeps an
// outbound tunnel to the hub, manages local t3code processes and bridges
// environment traffic to them.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/myflv/t3-harbor/internal/protocol"
)

// Version is reported to the hub. Release builds override it with
// -ldflags "-X github.com/myflv/t3-harbor/internal/agent.Version=vX.Y.Z".
var Version = "0.3.0"

// Config configures an Agent.
type Config struct {
	// HubURL is the console origin, e.g. https://connect.example.com:18443.
	HubURL string
	// Token is the per-host access token (t3h_...).
	Token string
	// DataDir stores agent state, logs and default t3code data directories.
	DataDir string
	// T3Path is the t3 CLI executable (default "t3").
	T3Path string
	// Insecure skips TLS verification of the hub (self-signed certificates).
	Insecure bool
	// CAPath optionally adds a PEM CA bundle for the hub certificate.
	CAPath string
	// Logf receives agent log lines.
	Logf func(string, ...any)
	// ReconnectMin/Max bound the reconnect backoff.
	ReconnectMin time.Duration
	ReconnectMax time.Duration
	// SupervisorInterval controls how often process states are reconciled.
	SupervisorInterval time.Duration
}

type envConfig struct {
	Name           string `json:"name"`
	BaseDir        string `json:"baseDir"`
	Mode           string `json:"mode"`
	Port           int    `json:"port"`
	DesiredRunning bool   `json:"desiredRunning"`
}

type persistedState struct {
	Envs map[string]*envConfig `json:"envs"`
}

type envRuntime struct {
	cfg envConfig

	running     bool
	starting    bool
	removed     bool
	pid         int
	lastErr     string
	cmd         *exec.Cmd
	logFile     *os.File
	failures    int
	backoffTill time.Time
	lastAttempt time.Time
}

// Agent is the host-side daemon.
type Agent struct {
	cfg Config

	mu        sync.Mutex
	envs      map[string]*envRuntime
	statePath string
	logf      func(string, ...any)

	probeClient *http.Client

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New validates cfg and prepares an agent. Call Run to start it.
func New(cfg Config) (*Agent, error) {
	if strings.TrimSpace(cfg.HubURL) == "" {
		return nil, errors.New("agent: hub URL is required")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("agent: host token is required")
	}
	if cfg.DataDir == "" {
		home, _ := os.UserHomeDir()
		cfg.DataDir = filepath.Join(home, ".t3harbor")
	}
	if cfg.T3Path == "" {
		cfg.T3Path = "t3"
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.ReconnectMin <= 0 {
		cfg.ReconnectMin = time.Second
	}
	if cfg.ReconnectMax <= 0 {
		cfg.ReconnectMax = 30 * time.Second
	}
	if cfg.SupervisorInterval <= 0 {
		cfg.SupervisorInterval = 2 * time.Second
	}
	abs, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("agent: data dir: %w", err)
	}
	cfg.DataDir = abs
	for _, sub := range []string{"", "logs", "run", "t3"} {
		if err := os.MkdirAll(filepath.Join(cfg.DataDir, sub), 0o700); err != nil {
			return nil, fmt.Errorf("agent: create data dir: %w", err)
		}
	}
	a := &Agent{
		cfg:       cfg,
		envs:      map[string]*envRuntime{},
		statePath: filepath.Join(cfg.DataDir, "state.json"),
		logf:      cfg.Logf,
		probeClient: &http.Client{
			Timeout: 800 * time.Millisecond,
			Transport: &http.Transport{
				Proxy:             nil, // never route loopback probes through an env proxy
				DisableKeepAlives: true,
			},
		},
	}
	if err := a.loadState(); err != nil {
		return nil, err
	}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	return a, nil
}

func (a *Agent) envPort(name string) (int, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rt, ok := a.envs[name]
	if !ok {
		return 0, false
	}
	return rt.cfg.Port, true
}

// ---------- state persistence ----------

func (a *Agent) loadState() error {
	data, err := os.ReadFile(a.statePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("agent: read state: %w", err)
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("agent: parse state: %w", err)
	}
	for name, cfg := range st.Envs {
		cp := *cfg
		if cp.Name == "" {
			cp.Name = name
		}
		cp.DesiredRunning = false // hub sync re-enables desired state on connect
		a.envs[name] = &envRuntime{cfg: cp}
	}
	return nil
}

func (a *Agent) saveStateLocked() {
	st := persistedState{Envs: map[string]*envConfig{}}
	for name, rt := range a.envs {
		cp := rt.cfg
		st.Envs[name] = &cp
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	tmp := a.statePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		a.logf("save state: %v", err)
		return
	}
	_ = os.Rename(tmp, a.statePath)
}

// ---------- lifecycle ----------

// Run blocks until ctx is cancelled. It keeps t3code processes alive across
// disconnects and restarts; only an explicit stop/removal signals them.
func (a *Agent) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	origCancel := a.cancel
	a.mu.Lock()
	a.cancel = func() { cancel(); origCancel() }
	a.mu.Unlock()

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.supervisorLoop(runCtx)
	}()

	backoff := a.cfg.ReconnectMin
	for {
		if runCtx.Err() != nil {
			break
		}
		connected, err := a.connectOnce(runCtx)
		if runCtx.Err() != nil {
			break
		}
		if connected {
			backoff = a.cfg.ReconnectMin
		}
		if err != nil {
			a.logf("tunnel disconnected: %v", err)
		}
		wait := backoff
		if wait > a.cfg.ReconnectMax {
			wait = a.cfg.ReconnectMax
		}
		select {
		case <-runCtx.Done():
		case <-time.After(wait):
			backoff *= 2
			if backoff > a.cfg.ReconnectMax {
				backoff = a.cfg.ReconnectMax
			}
		}
	}
	a.wg.Wait()
	return nil
}

// Stop cancels Run. t3code processes are intentionally left running.
func (a *Agent) Stop() {
	a.cancel()
}

func (a *Agent) supervisorLoop(ctx context.Context) {
	ticker := time.NewTicker(a.cfg.SupervisorInterval)
	defer ticker.Stop()
	a.ensureAll()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.ensureAll()
		}
	}
}

func (a *Agent) tlsConfig() (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if a.cfg.Insecure {
		cfg.InsecureSkipVerify = true
	}
	if a.cfg.CAPath != "" {
		pemData, err := os.ReadFile(a.cfg.CAPath)
		if err != nil {
			return nil, fmt.Errorf("read CA: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pemData) {
			return nil, errors.New("CA file contains no certificates")
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

func (a *Agent) tunnelURL() (string, error) {
	raw := strings.TrimSpace(a.cfg.HubURL)
	if !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "http://") {
		return "", errors.New("hub URL must start with https:// or http://")
	}
	ws := "wss://" + strings.TrimPrefix(raw, "https://")
	if strings.HasPrefix(raw, "http://") {
		ws = "ws://" + strings.TrimPrefix(raw, "http://")
	}
	ws = strings.TrimSuffix(ws, "/")
	return ws + "/tunnel?version=" + Version + "&platform=" + runtime.GOOS + "-" + runtime.GOARCH, nil
}

func (a *Agent) connectOnce(ctx context.Context) (bool, error) {
	wsURL, err := a.tunnelURL()
	if err != nil {
		return false, err
	}
	tlsCfg, err := a.tlsConfig()
	if err != nil {
		return false, err
	}
	httpClient := &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: tlsCfg,
	}}
	dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + a.cfg.Token}},
		HTTPClient: httpClient,
	})
	if err != nil {
		return false, fmt.Errorf("dial hub: %w", err)
	}
	ws.SetReadLimit(-1)
	conn := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 10 * time.Second
	cfg.ConnectionWriteTimeout = 10 * time.Second
	cfg.StreamCloseTimeout = 30 * time.Second
	cfg.LogOutput = io.Discard
	sess, err := yamux.Client(conn, cfg)
	if err != nil {
		_ = conn.Close()
		_ = ws.Close(websocket.StatusInternalError, "yamux failed")
		return false, fmt.Errorf("yamux client: %w", err)
	}
	a.logf("connected to hub %s", a.cfg.HubURL)

	// Tie the tunnel to the context so Run/Stop returns promptly on shutdown
	// instead of waiting for the hub to close the connection.
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
			_ = ws.Close(websocket.StatusGoingAway, "agent shutting down")
		case <-sess.CloseChan():
		}
	}()

	// Accept hub-opened streams until the session dies.
	for {
		stream, err := sess.AcceptStream()
		if err != nil {
			break
		}
		go a.handleStream(stream)
	}
	<-sess.CloseChan()
	_ = conn.Close()
	_ = ws.Close(websocket.StatusNormalClosure, "bye")
	return true, sessionCloseReason(sess)
}

func sessionCloseReason(sess *yamux.Session) error {
	select {
	case <-sess.CloseChan():
		return errors.New("session closed")
	default:
		return nil
	}
}

// ---------- process supervision ----------

func (a *Agent) envBaseDir(name string) string {
	return filepath.Join(a.cfg.DataDir, "t3", name)
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

// looksLikeT3Process guards signalling adopted processes: only binaries whose
// command line mentions t3 are touched.
func looksLikeT3Process(pid int) bool {
	if pid <= 0 {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	cmdline := strings.ToLower(string(bytes.ReplaceAll(data, []byte{0}, []byte{' '})))
	return strings.Contains(cmdline, "t3") && strings.Contains(cmdline, "serve")
}

func (a *Agent) pidFilePath(name string) string {
	return filepath.Join(a.cfg.DataDir, "run", name+".pid")
}

func (a *Agent) writePidFile(name string, pid int) {
	_ = os.WriteFile(a.pidFilePath(name), []byte(fmt.Sprintf("%d\n", pid)), 0o600)
}

func (a *Agent) readPidFile(name string) int {
	data, err := os.ReadFile(a.pidFilePath(name))
	if err != nil {
		return 0
	}
	var pid int
	_, _ = fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid)
	if !processAlive(pid) {
		return 0
	}
	return pid
}

func (a *Agent) probeT3(port int) bool {
	if port <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/.well-known/t3/environment", port), nil)
	if err != nil {
		return false
	}
	resp, err := a.probeClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return bytes.Contains(body, []byte("environmentId"))
}

func (a *Agent) probeTCP(port int) bool {
	if port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// allocatePortLocked finds a free loopback port starting at 3780, skipping
// ports already assigned to known environments.
func (a *Agent) allocatePortLocked() int {
	used := map[int]bool{}
	for _, rt := range a.envs {
		if rt.cfg.Port > 0 {
			used[rt.cfg.Port] = true
		}
	}
	for port := 3780; port < 4000; port++ {
		if used[port] {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		return port
	}
	return 0
}

func (a *Agent) stopRuntimeLocked(rt *envRuntime) {
	rt.starting = false
	rt.running = false
	rt.lastErr = ""
	cmd := rt.cmd
	rt.cmd = nil
	pid := rt.pid
	rt.pid = 0
	if cmd != nil && cmd.Process != nil {
		p := cmd.Process.Pid
		_ = syscall.Kill(-p, syscall.SIGTERM)
		go func() {
			deadline := time.Now().Add(8 * time.Second)
			for time.Now().Before(deadline) {
				if !processAlive(p) {
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
			_ = syscall.Kill(-p, syscall.SIGKILL)
		}()
	} else if rt.cfg.Mode == protocol.ModeManaged && pid > 0 && looksLikeT3Process(pid) {
		// Process adopted from a previous agent instance (e.g. after upgrade).
		_ = syscall.Kill(pid, syscall.SIGTERM)
		go func(p int) {
			deadline := time.Now().Add(8 * time.Second)
			for time.Now().Before(deadline) {
				if !processAlive(p) {
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
			if looksLikeT3Process(p) {
				_ = syscall.Kill(p, syscall.SIGKILL)
			}
		}(pid)
	}
	if rt.logFile != nil {
		_ = rt.logFile.Close()
		rt.logFile = nil
	}
}

// ensureAll starts desired environments and stops nothing on its own (stops
// are explicit through sync/removal).
func (a *Agent) ensureAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureAllLocked()
}

func (a *Agent) ensureAllLocked() {
	now := time.Now()
	for _, rt := range a.envs {
		if rt.removed || !rt.cfg.DesiredRunning {
			continue
		}
		if rt.starting || rt.running || rt.cmd != nil {
			continue
		}
		if rt.cfg.Port <= 0 {
			rt.cfg.Port = a.allocatePortLocked()
		}
		if rt.cfg.BaseDir == "" {
			rt.cfg.BaseDir = a.envBaseDir(rt.cfg.Name)
		}
		if now.Before(rt.backoffTill) {
			continue
		}
		a.launchManagedLocked(rt)
	}
}

func (a *Agent) launchManagedLocked(rt *envRuntime) {
	rt.starting = true
	rt.lastAttempt = time.Now()
	if rt.cfg.Mode == protocol.ModeAttach {
		// Attach mode never launches a process; running is probed on demand.
		rt.starting = false
		return
	}
	if err := os.MkdirAll(rt.cfg.BaseDir, 0o700); err != nil {
		rt.starting = false
		rt.lastErr = "无法创建数据目录：" + err.Error()
		rt.backoffTill = time.Now().Add(5 * time.Second)
		return
	}
	logPath := filepath.Join(a.cfg.DataDir, "logs", rt.cfg.Name+".log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		rt.starting = false
		rt.lastErr = "无法写入日志文件：" + err.Error()
		rt.backoffTill = time.Now().Add(5 * time.Second)
		return
	}
	rt.logFile = lf
	go a.runManaged(rt, lf, logPath)
}

func (a *Agent) runManaged(rt *envRuntime, lf *os.File, logPath string) {
	name := rt.cfg.Name
	baseDir := rt.cfg.BaseDir
	port := rt.cfg.Port

	// Adopt a t3code left running by a previous agent process (it is started
	// in its own process group, so it survives agent restarts).
	if a.probeT3(port) {
		pid := a.readPidFile(name)
		a.mu.Lock()
		if rt.removed || !rt.cfg.DesiredRunning {
			rt.starting = false
			rt.running = false
		} else {
			rt.starting = false
			rt.running = true
			rt.lastErr = ""
			rt.pid = pid
			rt.failures = 0
			rt.backoffTill = time.Time{}
		}
		if rt.logFile == lf {
			_ = lf.Close()
			rt.logFile = nil
		}
		a.mu.Unlock()
		a.logf("env %s: reusing running t3code on 127.0.0.1:%d", name, port)
		return
	}

	cmd := exec.Command(a.cfg.T3Path, "serve",
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", port),
		"--base-dir", baseDir,
		"--no-browser")
	cmd.Dir = a.cfg.DataDir
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	fmt.Fprintf(lf, "\n--- %s starting: %s serve --host 127.0.0.1 --port %d --base-dir %s --no-browser\n",
		time.Now().Format(time.RFC3339), a.cfg.T3Path, port, baseDir)

	startErr := cmd.Start()
	a.mu.Lock()
	if rt.removed || !rt.cfg.DesiredRunning {
		if startErr == nil && cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		rt.starting = false
		if rt.logFile == lf {
			_ = lf.Close()
			rt.logFile = nil
		}
		a.mu.Unlock()
		return
	}
	if startErr != nil {
		rt.starting = false
		rt.running = false
		rt.failures++
		rt.lastErr = fmt.Sprintf("无法启动 t3code（%s）：%v", a.cfg.T3Path, startErr)
		rt.backoffTill = time.Now().Add(a.backoffDelay(rt.failures))
		if rt.logFile == lf {
			_ = lf.Close()
			rt.logFile = nil
		}
		a.mu.Unlock()
		// Old log files are rotated by truncation on next start; drop stale pid.
		_ = os.Remove(a.pidFilePath(name))
		return
	}
	rt.cmd = cmd
	rt.pid = cmd.Process.Pid
	a.writePidFile(name, cmd.Process.Pid)
	a.mu.Unlock()

	// Wait for the process and reconcile state on exit.
	go func() {
		err := cmd.Wait()
		a.mu.Lock()
		if rt.cmd == cmd {
			rt.cmd = nil
			rt.running = false
			rt.starting = false
			rt.pid = 0
			_ = os.Remove(a.pidFilePath(name))
			if err != nil {
				rt.lastErr = "t3code 进程已退出：" + err.Error()
			} else {
				rt.lastErr = "t3code 进程已退出"
			}
			if rt.cfg.DesiredRunning && !rt.removed {
				rt.failures++
				rt.backoffTill = time.Now().Add(a.backoffDelay(rt.failures))
			}
			if rt.logFile == lf {
				_ = lf.Close()
				rt.logFile = nil
			}
		}
		a.mu.Unlock()
		if err != nil {
			a.logf("env %s: t3code exited: %v (log: %s)", name, err, logPath)
		} else {
			a.logf("env %s: t3code exited (log: %s)", name, logPath)
		}
	}()

	// Probe until the HTTP server answers.
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		stillCurrent := rt.cmd == cmd && !rt.removed
		a.mu.Unlock()
		if !stillCurrent {
			return
		}
		if a.probeT3(port) {
			a.mu.Lock()
			if rt.cmd == cmd {
				rt.starting = false
				rt.running = true
				rt.lastErr = ""
				rt.failures = 0
			}
			a.mu.Unlock()
			a.logf("env %s: t3code ready on 127.0.0.1:%d", name, port)
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	a.mu.Lock()
	if rt.cmd == cmd {
		rt.starting = false
		rt.lastErr = "t3code 启动超时（45 秒内没有响应）"
		rt.failures++
		rt.backoffTill = time.Now().Add(a.backoffDelay(rt.failures))
	}
	a.mu.Unlock()
}

func (a *Agent) backoffDelay(failures int) time.Duration {
	d := 2 * time.Second
	for i := 1; i < failures && d < 30*time.Second; i++ {
		d *= 2
	}
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

// ---------- sync ----------

// applySpecs reconciles the hub's desired state with local processes and
// returns the current status of every environment.
func (a *Agent) applySpecs(specs []protocol.EnvSpec) []protocol.EnvStatus {
	a.mu.Lock()
	wanted := map[string]bool{}
	for _, spec := range specs {
		wanted[spec.Name] = true
		rt, ok := a.envs[spec.Name]
		if !ok {
			rt = &envRuntime{}
			a.envs[spec.Name] = rt
		}
		mode := spec.Mode
		if mode == "" {
			mode = protocol.ModeManaged
		}
		// A mode switch requires restarting the runtime under the new rules.
		if rt.cfg.Mode != "" && rt.cfg.Mode != mode && (rt.cmd != nil || rt.running) {
			a.stopRuntimeLocked(rt)
		}
		rt.cfg.Name = spec.Name
		rt.cfg.Mode = mode
		if spec.BaseDir != "" {
			rt.cfg.BaseDir = spec.BaseDir
		}
		if rt.cfg.BaseDir == "" {
			rt.cfg.BaseDir = a.envBaseDir(spec.Name)
		}
		if spec.Port > 0 {
			if rt.cfg.Port != spec.Port && (rt.cmd != nil || rt.running) {
				a.stopRuntimeLocked(rt)
			}
			rt.cfg.Port = spec.Port
		} else if rt.cfg.Port == 0 {
			rt.cfg.Port = a.allocatePortLocked()
		}
		rt.cfg.DesiredRunning = spec.DesiredRunning
		if !spec.DesiredRunning {
			if rt.cmd != nil || rt.running {
				a.stopRuntimeLocked(rt)
			}
		}
	}
	for name, rt := range a.envs {
		if wanted[name] {
			continue
		}
		rt.removed = true
		if rt.cmd != nil || rt.running {
			a.stopRuntimeLocked(rt)
		}
		delete(a.envs, name)
		_ = os.Remove(a.pidFilePath(name))
	}
	// Launch first so allocated ports and base dirs are part of the persisted
	// state; otherwise an agent restart before the next sync could lose the
	// port and start a second t3code next to the still-running one.
	a.ensureAllLocked()
	a.saveStateLocked()
	a.mu.Unlock()
	return a.Statuses()
}

// Statuses returns the observed state of every configured environment.
func (a *Agent) Statuses() []protocol.EnvStatus {
	a.mu.Lock()
	type snap struct {
		status  protocol.EnvStatus
		attach  bool
		desired bool
	}
	snaps := make([]snap, 0, len(a.envs))
	for _, rt := range a.envs {
		if rt.removed {
			continue
		}
		st := protocol.EnvStatus{
			Name:      rt.cfg.Name,
			Running:   rt.running,
			PID:       rt.pid,
			Port:      rt.cfg.Port,
			BaseDir:   rt.cfg.BaseDir,
			Mode:      rt.cfg.Mode,
			LastError: rt.lastErr,
		}
		snaps = append(snaps, snap{
			status:  st,
			attach:  rt.cfg.Mode == protocol.ModeAttach,
			desired: rt.cfg.DesiredRunning,
		})
	}
	a.mu.Unlock()

	out := make([]protocol.EnvStatus, 0, len(snaps))
	for _, s := range snaps {
		if s.attach {
			if !s.desired {
				// Stopped attach environments are not probed and report idle.
				s.status.Running = false
				s.status.LastError = ""
				out = append(out, s.status)
				continue
			}
			running := a.probeTCP(s.status.Port)
			s.status.Running = running
			if running {
				s.status.LastError = ""
			} else if s.status.LastError == "" {
				s.status.LastError = "附着端口没有响应，请确认主机上的 t3code 正在运行"
			}
		}
		out = append(out, s.status)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ---------- stream handling ----------

func readLineLimit(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(buf)+len(chunk) > limit {
			return nil, protocol.ErrFrameTooLarge
		}
		buf = append(buf, chunk...)
		if !isPrefix {
			return buf, nil
		}
	}
}

func (a *Agent) handleStream(stream net.Conn) {
	defer stream.Close()
	reader := bufio.NewReaderSize(stream, 16<<10)
	line, err := readLineLimit(reader, 16<<10)
	if err != nil {
		return
	}
	var frame protocol.Frame
	if err := json.Unmarshal(line, &frame); err != nil {
		return
	}
	switch frame.Type {
	case protocol.TypeHTTP:
		a.bridgeHTTP(stream, reader, frame.Env)
	case protocol.TypeCtl:
		a.handleCtl(stream, frame)
	}
}

func (a *Agent) bridgeHTTP(stream net.Conn, reader *bufio.Reader, envName string) {
	port, ok := a.envPort(envName)
	if !ok || port <= 0 {
		return
	}
	target, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
	if err != nil {
		return
	}
	defer target.Close()

	// Forward any request bytes the buffered reader already pulled in with the frame.
	if n := reader.Buffered(); n > 0 {
		buf := make([]byte, n)
		if _, err := io.ReadFull(reader, buf); err != nil {
			return
		}
		if _, err := target.Write(buf); err != nil {
			return
		}
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(target, reader)
		if tc, ok := target.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		close(done)
	}()
	_, _ = io.Copy(stream, target)
	_ = stream.Close()
	_ = target.Close()
	<-done
}

func (a *Agent) handleCtl(stream net.Conn, frame protocol.Frame) {
	var resp protocol.Response
	fail := func(err error) { resp = protocol.Response{OK: false, Error: err.Error()} }
	ok := func(v any) {
		data, err := json.Marshal(v)
		if err != nil {
			fail(err)
			return
		}
		resp = protocol.Response{OK: true, Data: data}
	}

	switch frame.Op {
	case protocol.OpSync:
		var req protocol.SyncRequest
		if len(frame.Data) > 0 {
			if err := json.Unmarshal(frame.Data, &req); err != nil {
				fail(fmt.Errorf("无法解析同步请求：%w", err))
				break
			}
		}
		ok(protocol.SyncResponse{Envs: a.applySpecs(req.Envs)})
	case protocol.OpPair:
		var req protocol.PairRequest
		if err := json.Unmarshal(frame.Data, &req); err != nil {
			fail(err)
			break
		}
		res, err := a.Pair(a.ctx, req.Env, req.Label, req.TTLSeconds)
		if err != nil {
			fail(err)
			break
		}
		ok(res)
	case protocol.OpDevicesList:
		var req protocol.DevicesRequest
		if len(frame.Data) > 0 {
			if err := json.Unmarshal(frame.Data, &req); err != nil {
				fail(err)
				break
			}
		}
		sessions, err := a.Devices(a.ctx, req.Env)
		if err != nil {
			fail(err)
			break
		}
		ok(protocol.DevicesResponse{Sessions: sessions})
	case protocol.OpDeviceRevoke:
		var req protocol.RevokeRequest
		if err := json.Unmarshal(frame.Data, &req); err != nil {
			fail(err)
			break
		}
		revoked, err := a.Revoke(a.ctx, req.Env, req.SessionID)
		if err != nil {
			fail(err)
			break
		}
		ok(protocol.RevokeResponse{Revoked: revoked})
	default:
		fail(fmt.Errorf("不支持的操作 %q", frame.Op))
	}
	line, err := protocol.Encode(resp)
	if err != nil {
		return
	}
	_, _ = stream.Write(append(line, '\n'))
}

// ---------- t3 CLI operations ----------

func (a *Agent) envForCLI(name string) (envConfig, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rt, ok := a.envs[name]
	if !ok {
		return envConfig{}, fmt.Errorf("环境 %s 没有在主机端配置", name)
	}
	if rt.removed {
		return envConfig{}, fmt.Errorf("环境 %s 已被移除", name)
	}
	return rt.cfg, nil
}

func (a *Agent) runT3(ctx context.Context, timeout time.Duration, args ...string) (string, string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, a.cfg.T3Path, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func lastMeaningfulLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l != "" {
			return l
		}
	}
	return ""
}

func t3Error(out, errOut string, err error) string {
	msg := lastMeaningfulLine(errOut)
	if msg == "" {
		msg = lastMeaningfulLine(out)
	}
	if msg == "" {
		msg = err.Error()
	}
	return truncateText(msg, 400)
}

func truncateText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Pair mints a one-time pairing token on the environment's t3code.
func (a *Agent) Pair(ctx context.Context, envName, label string, ttlSeconds int) (*protocol.PairResponse, error) {
	cfg, err := a.envForCLI(envName)
	if err != nil {
		return nil, err
	}
	if !cfg.DesiredRunning {
		return nil, errors.New("环境已停止，请先启动环境")
	}
	if ttlSeconds <= 0 {
		ttlSeconds = 300
	}
	args := []string{"pair", "--base-dir", cfg.BaseDir, "--ttl", fmt.Sprintf("%ds", ttlSeconds)}
	if strings.TrimSpace(label) != "" {
		args = append(args, "--label", label)
	}
	stdout, stderr, err := a.runT3(ctx, 30*time.Second, args...)
	if err != nil {
		return nil, fmt.Errorf("t3 pair 失败：%s", t3Error(stdout, stderr, err))
	}
	res := &protocol.PairResponse{}
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "Pairing URL: "):
			res.URL = strings.TrimSpace(strings.TrimPrefix(line, "Pairing URL: "))
		case strings.HasPrefix(line, "Token: "):
			res.Token = strings.TrimSpace(strings.TrimPrefix(line, "Token: "))
		case strings.HasPrefix(line, "Expires: "):
			if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(strings.TrimPrefix(line, "Expires: "))); err == nil {
				res.ExpiresAt = t.UTC()
			}
		}
	}
	if res.URL == "" && res.Token == "" {
		return nil, fmt.Errorf("无法解析 t3 pair 输出：%s", truncateText(strings.TrimSpace(stdout), 200))
	}
	if res.ExpiresAt.IsZero() {
		res.ExpiresAt = time.Now().UTC().Add(time.Duration(ttlSeconds) * time.Second)
	}
	return res, nil
}

type rawT3Session struct {
	SessionID       string `json:"sessionId"`
	Method          string `json:"method"`
	Subject         string `json:"subject"`
	Connected       bool   `json:"connected"`
	IssuedAt        string `json:"issuedAt"`
	ExpiresAt       string `json:"expiresAt"`
	LastConnectedAt string `json:"lastConnectedAt"`
	Client          struct {
		Label      string `json:"label"`
		IPAddress  string `json:"ipAddress"`
		UserAgent  string `json:"userAgent"`
		DeviceType string `json:"deviceType"`
		OS         string `json:"os"`
		Browser    string `json:"browser"`
	} `json:"client"`
}

func parseT3Time(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

// Devices lists the active t3code sessions of an environment.
func (a *Agent) Devices(ctx context.Context, envName string) ([]protocol.DeviceSession, error) {
	cfg, err := a.envForCLI(envName)
	if err != nil {
		return nil, err
	}
	stdout, stderr, err := a.runT3(ctx, 20*time.Second, "auth", "session", "list", "--json", "--base-dir", cfg.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("读取设备会话失败：%s", t3Error(stdout, stderr, err))
	}
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return []protocol.DeviceSession{}, nil
	}
	var raw []rawT3Session
	if strings.HasPrefix(trimmed, "{") {
		var wrapped struct {
			Sessions []rawT3Session `json:"sessions"`
		}
		if err := json.Unmarshal([]byte(trimmed), &wrapped); err != nil {
			return nil, fmt.Errorf("无法解析会话列表：%w", err)
		}
		raw = wrapped.Sessions
	} else if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return nil, fmt.Errorf("无法解析会话列表：%w", err)
	}
	out := make([]protocol.DeviceSession, 0, len(raw))
	for _, s := range raw {
		ds := protocol.DeviceSession{
			SessionID:  s.SessionID,
			Label:      s.Client.Label,
			UserAgent:  s.Client.UserAgent,
			IP:         s.Client.IPAddress,
			DeviceType: s.Client.DeviceType,
			OS:         s.Client.OS,
			Browser:    s.Client.Browser,
			Method:     s.Method,
			Connected:  s.Connected,
			IssuedAt:   parseT3Time(s.IssuedAt),
			ExpiresAt:  parseT3Time(s.ExpiresAt),
		}
		if s.LastConnectedAt != "" {
			if t := parseT3Time(s.LastConnectedAt); !t.IsZero() {
				ds.LastConnectedAt = &t
			}
		}
		out = append(out, ds)
	}
	return out, nil
}

// validSessionID constrains ids passed to the t3 CLI (UUID-like).
func validSessionID(id string) bool {
	if len(id) == 0 || len(id) > 64 || strings.HasPrefix(id, "-") {
		return false
	}
	for _, c := range id {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// Revoke ends one t3code session. It returns false when the session was
// already gone.
func (a *Agent) Revoke(ctx context.Context, envName, sessionID string) (bool, error) {
	if !validSessionID(sessionID) {
		return false, errors.New("会话 ID 不合法")
	}
	cfg, err := a.envForCLI(envName)
	if err != nil {
		return false, err
	}
	stdout, stderr, err := a.runT3(ctx, 20*time.Second, "auth", "session", "revoke", sessionID, "--base-dir", cfg.BaseDir)
	if err != nil {
		return false, fmt.Errorf("撤销会话失败：%s", t3Error(stdout, stderr, err))
	}
	combined := stdout + "\n" + stderr
	if strings.Contains(combined, "No active session found") {
		return false, nil
	}
	return true, nil
}
