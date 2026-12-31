package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/myflv/t3-harbor/internal/protocol"
)

// ErrHostOffline is returned when an operation targets a host with no live tunnel.
var ErrHostOffline = errors.New("host offline")

// AgentError is returned when the agent rejected a control request.
type AgentError struct{ Message string }

func (e *AgentError) Error() string { return e.Message }

func yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 10 * time.Second
	cfg.ConnectionWriteTimeout = 10 * time.Second
	cfg.StreamCloseTimeout = 30 * time.Second
	cfg.LogOutput = io.Discard
	return cfg
}

// hostTunnel is one live agent connection.
type hostTunnel struct {
	hostID      string
	sess        *yamux.Session
	conn        net.Conn
	ws          *websocket.Conn
	connectedAt time.Time
	version     string
	platform    string
	closeOnce   sync.Once
}

func (t *hostTunnel) close() {
	t.closeOnce.Do(func() {
		_ = t.sess.Close()
		_ = t.conn.Close()
		_ = t.ws.Close(websocket.StatusNormalClosure, "closed")
	})
}

// TunnelManager owns the live agent tunnels (one yamux session per host) and
// is the only place that writes to them.
type TunnelManager struct {
	store *Store
	logf  func(string, ...any)
	// onConnect is invoked asynchronously after a host tunnel registers.
	onConnect func(hostID string)
	// onDisconnect is invoked after a tunnel is removed.
	onDisconnect func(hostID string)

	mu    sync.RWMutex
	hosts map[string]*hostTunnel
}

func newTunnelManager(store *Store, logf func(string, ...any)) *TunnelManager {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &TunnelManager{store: store, logf: logf, hosts: map[string]*hostTunnel{}}
}

// Online reports whether hostID currently has a live tunnel.
func (m *TunnelManager) Online(hostID string) bool {
	m.mu.RLock()
	_, ok := m.hosts[hostID]
	m.mu.RUnlock()
	return ok
}

// OnlineHosts returns the set of host ids with live tunnels.
func (m *TunnelManager) OnlineHosts() map[string]bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]bool, len(m.hosts))
	for id := range m.hosts {
		out[id] = true
	}
	return out
}

func (m *TunnelManager) get(hostID string) (*hostTunnel, bool) {
	m.mu.RLock()
	t, ok := m.hosts[hostID]
	m.mu.RUnlock()
	return t, ok
}

// CloseHost drops the tunnel of a host, if any.
func (m *TunnelManager) CloseHost(hostID string) {
	if t, ok := m.get(hostID); ok {
		t.close()
	}
}

// CloseAll closes every active tunnel (used during graceful shutdown).
func (m *TunnelManager) CloseAll() {
	m.mu.RLock()
	list := make([]*hostTunnel, 0, len(m.hosts))
	for _, t := range m.hosts {
		list = append(list, t)
	}
	m.mu.RUnlock()
	for _, t := range list {
		t.close()
	}
}

// HandleTunnel authenticates and upgrades an agent WebSocket into a yamux session.
func (m *TunnelManager) HandleTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	token := bearerToken(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "missing host token")
		return
	}
	host, err := m.store.GetHostByTokenHash(hashToken(token))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid host token")
		return
	}
	if r.Header.Get("Upgrade") == "" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		writeError(w, http.StatusBadRequest, "websocket upgrade required")
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		m.logf("tunnel accept failed: %v", err)
		return
	}
	ws.SetReadLimit(-1)
	conn := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	sess, err := yamux.Server(conn, yamuxConfig())
	if err != nil {
		_ = conn.Close()
		_ = ws.Close(websocket.StatusInternalError, "yamux failed")
		m.logf("tunnel yamux failed for host %s: %v", host.ID, err)
		return
	}

	t := &hostTunnel{
		hostID:      host.ID,
		sess:        sess,
		conn:        conn,
		ws:          ws,
		connectedAt: nowUTC(),
		version:     truncate(r.URL.Query().Get("version"), 64),
		platform:    truncate(r.URL.Query().Get("platform"), 64),
	}

	m.mu.Lock()
	old := m.hosts[host.ID]
	m.hosts[host.ID] = t
	m.mu.Unlock()
	if old != nil {
		old.close()
	}

	_ = m.store.TouchHost(host.ID, nowUTC(), t.version, t.platform)
	m.logf("host %s (%s) connected from %s", host.Name, host.ID, clientIP(r))
	if m.onConnect != nil {
		go m.onConnect(host.ID)
	}

	// Block until the yamux session dies (agent disconnect, keepalive timeout,
	// token rotation or shutdown).
	<-sess.CloseChan()

	m.mu.Lock()
	current := m.hosts[host.ID] == t
	if current {
		delete(m.hosts, host.ID)
	}
	m.mu.Unlock()
	t.close()
	_ = m.store.TouchHost(host.ID, nowUTC(), "", "")
	if current {
		m.logf("host %s (%s) disconnected", host.Name, host.ID)
		if m.onDisconnect != nil {
			m.onDisconnect(host.ID)
		}
	}
}

// Call performs one control operation on a host and decodes its result into out.
func (m *TunnelManager) Call(ctx context.Context, hostID, op, env string, req any, out any) error {
	t, ok := m.get(hostID)
	if !ok {
		return ErrHostOffline
	}
	stream, err := t.sess.OpenStream()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrHostOffline, err)
	}
	defer stream.Close()

	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = stream.SetDeadline(deadline)

	frame := protocol.Frame{Type: protocol.TypeCtl, Op: op, Env: env}
	if req != nil {
		data, err := json.Marshal(req)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		frame.Data = data
	}
	line, err := json.Marshal(frame)
	if err != nil {
		return fmt.Errorf("encode frame: %w", err)
	}
	if _, err := stream.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write request: %w", err)
	}

	reader := bufio.NewReader(io.LimitReader(stream, protocol.MaxControlBytes+1))
	respLine, err := reader.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: agent closed the stream", ErrHostOffline)
		}
		return fmt.Errorf("read response: %w", err)
	}
	if len(respLine) > protocol.MaxControlBytes {
		return errors.New("agent response too large")
	}
	var resp protocol.Response
	if err := json.Unmarshal(respLine, &resp); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "agent request failed"
		}
		return &AgentError{Message: resp.Error}
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return fmt.Errorf("decode result: %w", err)
		}
	}
	return nil
}

// OpenDataStream opens a yamux stream bound to env and returns it as a raw
// net.Conn carrying HTTP/1.1 bytes. The agent bridges it to the local t3code port.
func (m *TunnelManager) OpenDataStream(ctx context.Context, hostID, env string) (net.Conn, error) {
	t, ok := m.get(hostID)
	if !ok {
		return nil, ErrHostOffline
	}
	stream, err := t.sess.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrHostOffline, err)
	}
	line, err := json.Marshal(protocol.Frame{Type: protocol.TypeHTTP, Env: env})
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	line = append(line, '\n')
	// Abort opening if the caller goes away before the stream is established.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = stream.Close()
		case <-done:
		}
	}()
	_, err = stream.Write(line)
	close(done)
	if err != nil {
		_ = stream.Close()
		return nil, fmt.Errorf("write stream header: %w", err)
	}
	return stream, nil
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	if t := r.URL.Query().Get("token"); t != "" {
		return t
	}
	return ""
}
