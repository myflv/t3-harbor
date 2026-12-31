package hub

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/myflv/t3-harbor/internal/protocol"
)

// readOptionalJSON decodes a JSON body when present; an empty body is valid.
func readOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.ContentLength == 0 {
		return nil
	}
	err := readJSON(w, r, dst)
	if err != nil && (err.Error() == "请求体不能为空") {
		return nil
	}
	return err
}

func (s *Server) hostOnline(hostID string) bool { return s.tunnels.Online(hostID) }

// withDeviceCounts refreshes sessions for the given online environments (with
// a bounded budget) and fills deviceCount fields.
func (s *Server) refreshDeviceCache(envs []Env, budget time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for i := range envs {
		if !s.hostOnline(envs[i].HostID) {
			continue
		}
		wg.Add(1)
		go func(env Env) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			e := env
			if _, err := s.fetchEnvSessions(ctx, &e); err != nil {
				// Keep the previous cached list; status polling will retry.
				s.logf("devices list env=%s: %v", env.Name, err)
			}
		}(envs[i])
	}
	wg.Wait()
}

func (s *Server) fetchEnvSessions(ctx context.Context, env *Env) ([]protocol.DeviceSession, error) {
	var out protocol.DevicesResponse
	if err := s.tunnels.Call(ctx, env.HostID, protocol.OpDevicesList, env.Name, protocol.DevicesRequest{Env: env.Name}, &out); err != nil {
		return nil, err
	}
	if out.Sessions == nil {
		out.Sessions = []protocol.DeviceSession{}
	}
	s.deviceMu.Lock()
	s.deviceCache[env.ID] = sessionCacheEntry{Sessions: out.Sessions, FetchedAt: nowUTC(), OK: true}
	s.deviceMu.Unlock()
	return out.Sessions, nil
}

func (s *Server) envSessions(envID string) []protocol.DeviceSession {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	entry, ok := s.deviceCache[envID]
	if !ok {
		return nil
	}
	out := make([]protocol.DeviceSession, len(entry.Sessions))
	copy(out, entry.Sessions)
	return out
}

func (s *Server) envDeviceCount(envID string) int {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	return len(s.deviceCache[envID].Sessions)
}

func (s *Server) dropDeviceCache(envID string) {
	s.deviceMu.Lock()
	delete(s.deviceCache, envID)
	s.deviceMu.Unlock()
}

// viewEnv decorates an environment with runtime and URL information.
func (s *Server) viewEnv(e *Env) *Env {
	ds := s.domainSettings()
	cp := *e
	cp.HostOnline = s.hostOnline(e.HostID)
	cp.Online = cp.HostOnline && e.Running
	cp.DeviceCount = s.envDeviceCount(e.ID)
	if ds.Domain != "" {
		cp.Addr = e.Name + "." + ds.Domain
		cp.URL = s.envURL(e.Name)
	}
	return &cp
}

func deviceLabel(sess protocol.DeviceSession) string {
	if l := strings.TrimSpace(sess.Label); l != "" {
		return l
	}
	var parts []string
	if sess.OS != "" {
		parts = append(parts, sess.OS)
	}
	if sess.Browser != "" {
		parts = append(parts, sess.Browser)
	}
	if len(parts) > 0 {
		return strings.Join(parts, " · ")
	}
	if sess.UserAgent != "" {
		return truncate(sess.UserAgent, 40)
	}
	return "未知设备"
}

func (s *Server) buildDeviceViews(envs []Env) []DeviceView {
	now := time.Now().UTC()
	out := []DeviceView{}
	for _, env := range envs {
		hostOnline := s.hostOnline(env.HostID)
		for _, sess := range s.envSessions(env.ID) {
			if !sess.ExpiresAt.IsZero() && sess.ExpiresAt.Before(now) {
				continue
			}
			out = append(out, DeviceView{
				ID:              sess.SessionID,
				Label:           deviceLabel(sess),
				EnvID:           env.ID,
				EnvName:         env.Name,
				HostName:        env.HostName,
				HostOnline:      hostOnline,
				Online:          hostOnline && sess.Connected,
				UserAgent:       sess.UserAgent,
				IP:              sess.IP,
				DeviceType:      sess.DeviceType,
				OS:              sess.OS,
				Browser:         sess.Browser,
				Connected:       sess.Connected,
				IssuedAt:        sess.IssuedAt,
				ExpiresAt:       sess.ExpiresAt,
				LastConnectedAt: sess.LastConnectedAt,
				Stale:           !hostOnline,
			})
		}
	}
	return out
}

// ---------- /api/envs ----------

func (s *Server) handleEnvs(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	switch r.Method {
	case http.MethodGet:
		envs, err := s.store.ListEnvs(u.ID, u.Role == RoleAdmin)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取环境列表")
			return
		}
		s.refreshDeviceCache(envs, 5*time.Second)
		out := make([]*Env, 0, len(envs))
		for i := range envs {
			out = append(out, s.viewEnv(&envs[i]))
		}
		writeJSON(w, http.StatusOK, map[string]any{"envs": out})
	case http.MethodPost:
		var req struct {
			Name    string `json:"name"`
			HostID  string `json:"hostId"`
			Mode    string `json:"mode"`
			BaseDir string `json:"baseDir"`
			Port    int    `json:"port"`
		}
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		name := strings.ToLower(strings.TrimSpace(req.Name))
		if name == "" {
			writeError(w, http.StatusBadRequest, "请填写环境名称")
			return
		}
		if !dnsLabelRE.MatchString(name) {
			writeError(w, http.StatusBadRequest, "环境名称只能包含小写字母、数字和连字符，最长 32 个字符，且不能以连字符开头或结尾")
			return
		}
		if reservedEnvNames[name] {
			writeError(w, http.StatusBadRequest, "这个环境名称是保留字，请换一个")
			return
		}
		mode := req.Mode
		if mode == "" {
			mode = protocol.ModeManaged
		}
		if mode != protocol.ModeManaged && mode != protocol.ModeAttach {
			writeError(w, http.StatusBadRequest, "运行模式只能是托管或附着")
			return
		}
		baseDir := strings.TrimSpace(req.BaseDir)
		if len(baseDir) > 512 || strings.ContainsRune(baseDir, 0) {
			writeError(w, http.StatusBadRequest, "base-dir 不合法")
			return
		}
		if mode == protocol.ModeAttach {
			if !validPort(req.Port) {
				writeError(w, http.StatusBadRequest, "附着模式需要填写主机上 t3code 的端口（1-65535）")
				return
			}
			if baseDir == "" {
				writeError(w, http.StatusBadRequest, "附着模式需要填写主机上 t3code 的 base-dir（例如 ~/.t3 的绝对路径）")
				return
			}
		} else if req.Port != 0 && !validPort(req.Port) {
			writeError(w, http.StatusBadRequest, "端口必须在 1-65535 之间")
			return
		}
		host, err := s.store.GetHost(req.HostID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				writeError(w, http.StatusBadRequest, "请选择有效的主机")
				return
			}
			writeError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		if !s.canAccessOwner(u, host.OwnerID) {
			writeError(w, http.StatusBadRequest, "请选择有效的主机")
			return
		}
		if _, err := s.store.GetEnvByName(name); err == nil {
			writeError(w, http.StatusConflict, "环境名称已被占用，请换一个子域名")
			return
		} else if !errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		now := nowUTC()
		e := &Env{
			ID:             newID("env"),
			OwnerID:        u.ID,
			HostID:         host.ID,
			Name:           name,
			BaseDir:        baseDir,
			Mode:           mode,
			Port:           req.Port,
			DesiredRunning: true,
			CreatedAt:      now,
			UpdatedAt:      now,
			HostName:       host.Name,
		}
		if err := s.store.CreateEnv(e); err != nil {
			writeError(w, http.StatusInternalServerError, "无法创建环境")
			return
		}
		s.audit(u, r, "创建环境", name, "主机："+host.Name+" · 模式："+mode, "ok")
		s.requestSync(host.ID)
		if fresh, err := s.store.GetEnv(e.ID); err == nil {
			e = fresh
		}
		writeJSON(w, http.StatusCreated, map[string]any{"env": s.viewEnv(e)})
	default:
		methodNotAllowed(w)
	}
}

// ---------- /api/envs/{id}... ----------

func (s *Server) handleEnvByID(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/envs/"), "/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	if id == "" {
		writeError(w, http.StatusNotFound, "环境不存在")
		return
	}
	env, err := s.store.GetEnv(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "环境不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	if !s.canAccessOwner(u, env.OwnerID) {
		writeError(w, http.StatusNotFound, "环境不存在")
		return
	}

	if len(parts) == 2 && parts[1] == "pair" {
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handlePair(w, r, u, env)
		return
	}
	if len(parts) == 4 && parts[1] == "devices" && parts[3] == "revoke" {
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleDeviceRevoke(w, r, u, env, parts[2])
		return
	}
	if len(parts) != 1 {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}

	switch r.Method {
	case http.MethodPatch:
		var req struct {
			DesiredRunning *bool `json:"desiredRunning"`
		}
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.DesiredRunning == nil {
			writeError(w, http.StatusBadRequest, "缺少 desiredRunning")
			return
		}
		env.DesiredRunning = *req.DesiredRunning
		env.UpdatedAt = nowUTC()
		if err := s.store.UpdateEnv(env); err != nil {
			writeError(w, http.StatusInternalServerError, "无法保存环境")
			return
		}
		action := "停止环境"
		if env.DesiredRunning {
			action = "启动环境"
		}
		s.audit(u, r, action, env.Name, "", "ok")
		s.requestSync(env.HostID)
		if fresh, err := s.store.GetEnv(env.ID); err == nil {
			env = fresh
		}
		writeJSON(w, http.StatusOK, map[string]any{"env": s.viewEnv(env)})
	case http.MethodDelete:
		if err := s.store.DeleteEnv(env.ID); err != nil {
			writeError(w, http.StatusInternalServerError, "无法移除环境")
			return
		}
		s.dropDeviceCache(env.ID)
		s.requestSync(env.HostID)
		s.audit(u, r, "移除环境", env.Name, "主机上的 t3code 进程会停止，数据目录保留", "ok")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request, u *User, env *Env) {
	var req struct {
		Label      string `json:"label"`
		TTLSeconds int    `json:"ttlSeconds"`
	}
	if err := readOptionalJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ds := s.domainSettings()
	if ds.Domain == "" {
		writeError(w, http.StatusConflict, "请先在「域名与 HTTPS」中配置访问域名，再生成配对码")
		return
	}
	if !s.hostOnline(env.HostID) {
		writeError(w, http.StatusConflict, "主机离线，无法生成配对码。主机端重连后再试。")
		return
	}
	if !env.Running && !env.DesiredRunning {
		writeError(w, http.StatusConflict, "环境未运行，请先启动环境")
		return
	}
	ttl := req.TTLSeconds
	if ttl == 0 {
		ttl = 300
	}
	if ttl < 60 {
		ttl = 60
	}
	if ttl > 3600 {
		ttl = 3600
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = "T3 Harbor 设备"
	}
	if len([]rune(label)) > 60 {
		label = truncate(label, 60)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	var out protocol.PairResponse
	if err := s.tunnels.Call(ctx, env.HostID, protocol.OpPair, env.Name,
		protocol.PairRequest{Env: env.Name, Label: label, TTLSeconds: ttl}, &out); err != nil {
		if errors.Is(err, ErrHostOffline) {
			writeError(w, http.StatusConflict, "主机离线，无法生成配对码")
			return
		}
		var ae *AgentError
		if errors.As(err, &ae) {
			writeError(w, http.StatusBadGateway, ae.Message)
			return
		}
		s.logf("pair env=%s: %v", env.Name, err)
		writeError(w, http.StatusBadGateway, "主机端没有响应，无法生成配对码")
		return
	}

	// Re-point the t3code pairing URL at the environment's public origin.
	publicURL := strings.TrimSuffix(s.envURL(env.Name), "/")
	if publicURL == "" {
		writeError(w, http.StatusConflict, "尚未配置访问域名")
		return
	}
	pairPath := "/pair"
	fragment := ""
	if out.Token != "" {
		fragment = "token=" + url.QueryEscape(out.Token)
	} else if parsed, err := url.Parse(out.URL); err == nil {
		pairPath = parsed.Path
		fragment = parsed.Fragment
	}
	if fragment == "" {
		writeError(w, http.StatusBadGateway, "主机端返回的配对信息不完整")
		return
	}
	pairURL := publicURL + pairPath + "#" + fragment
	expires := out.ExpiresAt
	if expires.IsZero() {
		expires = time.Now().UTC().Add(time.Duration(ttl) * time.Second)
	}

	grant := &PairGrant{
		ID:        newID("pair"),
		EnvID:     env.ID,
		EnvName:   env.Name,
		UserID:    u.ID,
		Label:     label,
		ExpiresAt: expires,
		CreatedAt: nowUTC(),
	}
	if err := s.store.CreatePairGrant(grant); err != nil {
		s.logf("pair grant: %v", err)
	}
	s.audit(u, r, "为环境签发配对码", env.Name, "设备标签："+label, "ok")
	writeJSON(w, http.StatusOK, map[string]any{
		"pair": PairView{URL: pairURL, ExpiresAt: expires, EnvName: env.Name, Label: label},
	})
}

func (s *Server) handleDeviceRevoke(w http.ResponseWriter, r *http.Request, u *User, env *Env, sessionID string) {
	if sessionID == "" {
		writeError(w, http.StatusBadRequest, "缺少会话 ID")
		return
	}
	if !s.hostOnline(env.HostID) {
		writeError(w, http.StatusConflict, "主机离线，无法撤销设备会话。主机端重连后再试。")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var out protocol.RevokeResponse
	err := s.tunnels.Call(ctx, env.HostID, protocol.OpDeviceRevoke, env.Name,
		protocol.RevokeRequest{Env: env.Name, SessionID: sessionID}, &out)
	if err != nil {
		var ae *AgentError
		if errors.As(err, &ae) {
			lower := strings.ToLower(ae.Message)
			if strings.Contains(lower, "no active session") || strings.Contains(lower, "not found") {
				// Already gone: reflect that in the cache and treat as success.
				s.removeCachedSession(env.ID, sessionID)
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": false})
				return
			}
			writeError(w, http.StatusBadGateway, ae.Message)
			return
		}
		if errors.Is(err, ErrHostOffline) {
			writeError(w, http.StatusConflict, "主机离线，无法撤销设备会话")
			return
		}
		writeError(w, http.StatusBadGateway, "主机端没有响应")
		return
	}
	s.removeCachedSession(env.ID, sessionID)
	s.audit(u, r, "撤销设备会话", env.Name, "会话："+sessionID, "ok")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": out.Revoked})
}

func (s *Server) removeCachedSession(envID, sessionID string) {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	entry := s.deviceCache[envID]
	kept := entry.Sessions[:0]
	for _, sess := range entry.Sessions {
		if sess.SessionID != sessionID {
			kept = append(kept, sess)
		}
	}
	entry.Sessions = kept
	entry.FetchedAt = nowUTC()
	s.deviceCache[envID] = entry
}

// ---------- /api/devices ----------

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	envs, err := s.store.ListEnvs(u.ID, u.Role == RoleAdmin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取设备列表")
		return
	}
	s.refreshDeviceCache(envs, 5*time.Second)
	devices := s.buildDeviceViews(envs)
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

// ---------- /api/overview ----------

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	all := u.Role == RoleAdmin
	envs, err := s.store.ListEnvs(u.ID, all)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	hosts, err := s.store.ListHosts(u.ID, all)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	s.refreshDeviceCache(envs, 5*time.Second)
	devices := s.buildDeviceViews(envs)

	counts := OverviewCounts{Envs: len(envs), Hosts: len(hosts), Devices: len(devices)}
	now := time.Now().UTC()
	soon := now.Add(7 * 24 * time.Hour)
	for i := range envs {
		if s.hostOnline(envs[i].HostID) && envs[i].Running {
			counts.EnvsOnline++
		}
	}
	for i := range hosts {
		if s.hostOnline(hosts[i].ID) {
			counts.HostsOnline++
		}
	}
	for _, d := range devices {
		if !d.ExpiresAt.IsZero() && d.ExpiresAt.After(now) && d.ExpiresAt.Before(soon) {
			counts.DevicesExpiring++
		}
	}

	view := OverviewView{Counts: counts, Alerts: []OverviewAlert{}, RecentAudit: []AuditEntry{}}
	if g, err := s.store.LatestPairGrant(u.ID, all); err == nil {
		view.LastPair = &PairView{
			URL:       "",
			ExpiresAt: g.ExpiresAt,
			EnvName:   g.EnvName,
			Label:     g.Label,
		}
	}
	if entries, err := s.store.ListAudit(u.ID, all, 8); err == nil {
		view.RecentAudit = entries
	}

	alerts := []OverviewAlert{}
	for _, h := range hosts {
		if !s.hostOnline(h.ID) {
			alerts = append(alerts, OverviewAlert{
				Tone:  "warn",
				Title: "主机离线：" + h.Name,
				Body:  "主机端会自动重连；t3code 仍在主机本地运行，重连后无需重新配对。",
			})
		}
	}
	for _, e := range envs {
		if !s.hostOnline(e.HostID) {
			continue
		}
		if e.DesiredRunning && !e.Running {
			alerts = append(alerts, OverviewAlert{
				Tone:  "warn",
				Title: "环境未运行：" + e.Name,
				Body:  "请检查主机上的 t3code，或在环境页面重新启动。",
			})
		} else if !e.DesiredRunning {
			alerts = append(alerts, OverviewAlert{
				Tone:  "info",
				Title: "环境已停止：" + e.Name,
				Body:  "在环境页面点击启动即可恢复访问。",
			})
		}
	}
	for _, d := range devices {
		if !d.ExpiresAt.IsZero() && d.ExpiresAt.After(now) && d.ExpiresAt.Before(soon) {
			alerts = append(alerts, OverviewAlert{
				Tone:  "info",
				Title: "设备会话即将到期：" + d.Label,
				Body:  "位于 " + d.EnvName + "。到期后重新扫码配对即可，不影响其他设备。",
			})
		}
	}
	view.Alerts = alerts
	writeJSON(w, http.StatusOK, map[string]any{"overview": view})
}

// ---------- /api/audit ----------

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	entries, err := s.store.ListAudit(u.ID, u.Role == RoleAdmin, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取审计日志")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
