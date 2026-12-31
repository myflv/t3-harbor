package hub

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// usernameRE constrains login names created through the console.
var usernameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

// metaView describes the hub to the console frontend.
type metaView struct {
	Version    string `json:"version"`
	Domain     string `json:"domain"`
	Scheme     string `json:"scheme"`
	PublicPort int    `json:"publicPort"`
	ConsoleURL string `json:"consoleUrl"`
	EnvExample string `json:"envExample"`
	TLSMode    string `json:"tlsMode"`
	HasDomain  bool   `json:"hasDomain"`
}

func (s *Server) meta() metaView {
	ds := s.domainSettings()
	m := metaView{
		Version:    s.version,
		Domain:     ds.Domain,
		Scheme:     ds.Scheme,
		PublicPort: s.publicPort(),
		ConsoleURL: s.consoleURL(),
		TLSMode:    s.certs.State().Mode,
		HasDomain:  ds.Domain != "",
	}
	if ds.Domain != "" {
		m.EnvExample = s.envURL("box1")
	}
	return m
}

// dummyPasswordHash equalizes timing when a login names an unknown account.
var dummyPasswordHash, _ = HashPassword("t3harbor-timing-equalizer")

func (s *Server) registerAPIRoutes() {
	m := s.mux
	m.HandleFunc("/api/", s.handleAPINotFound)
	m.HandleFunc("/api/setup", s.handleSetup)
	m.HandleFunc("/api/auth/login", s.handleLogin)
	m.HandleFunc("/api/auth/logout", s.handleLogout)
	m.HandleFunc("/api/auth/me", s.handleMe)
	m.HandleFunc("/api/auth/password", s.requireAuth(s.handleChangePassword))

	m.HandleFunc("/api/users", s.requireAdmin(s.handleUsers))
	m.HandleFunc("/api/users/", s.requireAdmin(s.handleUserByID))

	m.HandleFunc("/api/hosts", s.requireAuth(s.handleHosts))
	m.HandleFunc("/api/hosts/", s.requireAuth(s.handleHostByID))

	m.HandleFunc("/api/envs", s.requireAuth(s.handleEnvs))
	m.HandleFunc("/api/envs/", s.requireAuth(s.handleEnvByID))
	m.HandleFunc("/api/devices", s.requireAuth(s.handleDevices))
	m.HandleFunc("/api/overview", s.requireAuth(s.handleOverview))
	m.HandleFunc("/api/audit", s.requireAuth(s.handleAudit))

	m.HandleFunc("/api/settings", s.requireAdmin(s.handleSettings))
	m.HandleFunc("/api/settings/", s.requireAdmin(s.handleSettingsAction))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "不支持的请求方法")
}

// ---------- First-run setup ----------

// handleSetup reports whether the first-run wizard is required and creates the
// initial admin account. It is only available while the instance has no users.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"required": s.SetupRequired()})
	case http.MethodPost:
		s.handleSetupCreate(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleSetupCreate(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !s.limiter.allow(ip, time.Now()) {
		writeError(w, http.StatusTooManyRequests, "尝试次数过多，请稍后再试")
		return
	}
	var req struct {
		Name     string `json:"name"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	username, err := normalizeUsername(req.Username)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !usernameRE.MatchString(username) {
		writeError(w, http.StatusBadRequest, "登录名只能包含小写字母、数字、点、下划线或连字符，长度 3-32 个字符，且以字母或数字开头")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "管理员"
	}
	if len([]rune(name)) > 40 {
		writeError(w, http.StatusBadRequest, "姓名不能超过 40 个字符")
		return
	}
	if err := validatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存密码")
		return
	}

	s.setupMu.Lock()
	n, err := s.store.CountUsers()
	if err != nil {
		s.setupMu.Unlock()
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	if n > 0 {
		s.setupMu.Unlock()
		writeError(w, http.StatusConflict, "已完成初始化，请直接登录")
		return
	}
	u := &User{
		ID:           newID("usr"),
		Username:     username,
		Name:         name,
		PasswordHash: hash,
		Role:         RoleAdmin,
		CreatedAt:    nowUTC(),
	}
	err = s.store.CreateUser(u)
	s.setupMu.Unlock()
	if err != nil {
		s.logf("setup create admin: %v", err)
		writeError(w, http.StatusConflict, "初始化失败，请刷新页面后重试")
		return
	}
	if err := s.createLoginSession(w, r, u); err != nil {
		s.logf("setup session: %v", err)
		writeError(w, http.StatusInternalServerError, "管理员已创建，但登录会话创建失败，请手动登录")
		return
	}
	s.limiter.reset(ip)
	s.audit(u, r, "初始化管理员账号", u.Username, "", "ok")
	writeJSON(w, http.StatusOK, map[string]any{
		"user": viewUser(u, u.ID),
		"meta": s.meta(),
	})
}

// ---------- Auth ----------

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	ip := clientIP(r)
	if !s.limiter.allow(ip, time.Now()) {
		writeError(w, http.StatusTooManyRequests, "尝试次数过多，请稍后再试")
		return
	}
	var req loginRequest
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	username, err := normalizeUsername(req.Username)
	if err != nil {
		writeError(w, http.StatusBadRequest, "请输入账号和密码")
		return
	}
	if req.Password == "" {
		writeError(w, http.StatusBadRequest, "请输入账号和密码")
		return
	}

	now := time.Now().UTC()
	u, err := s.store.GetUserByUsername(username)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			VerifyPassword(dummyPasswordHash, req.Password)
			s.auditLoginAttempt(username, r, "登录失败：账号不存在", "fail")
			writeError(w, http.StatusUnauthorized, "账号或密码不正确")
			return
		}
		s.logf("login lookup: %v", err)
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	if u.LockedUntil != nil && u.LockedUntil.After(now) {
		mins := int(time.Until(*u.LockedUntil).Minutes()) + 1
		writeError(w, http.StatusTooManyRequests, "账号已暂时锁定，请 "+itoa(mins)+" 分钟后再试")
		return
	}
	if !VerifyPassword(u.PasswordHash, req.Password) {
		u.FailedLogins++
		if u.FailedLogins >= maxFailedLogins {
			until := now.Add(lockoutDuration)
			u.FailedLogins = 0
			u.LockedUntil = &until
		}
		_ = s.store.UpdateUser(u)
		s.auditLoginAttempt(u.Username, r, "登录失败：密码不正确", "fail")
		writeError(w, http.StatusUnauthorized, "账号或密码不正确")
		return
	}
	if u.Disabled {
		s.audit(u, r, "登录失败：账号已停用", "", "", "fail")
		writeError(w, http.StatusForbidden, "账号已停用，请联系管理员")
		return
	}

	u.FailedLogins = 0
	u.LockedUntil = nil
	u.LastLoginAt = &now
	if err := s.store.UpdateUser(u); err != nil {
		s.logf("login update: %v", err)
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	if err := s.createLoginSession(w, r, u); err != nil {
		s.logf("login session: %v", err)
		writeError(w, http.StatusInternalServerError, "无法创建会话")
		return
	}
	s.limiter.reset(ip)
	s.audit(u, r, "登录控制台", "", "", "ok")
	writeJSON(w, http.StatusOK, map[string]any{
		"user": viewUser(u, u.ID),
		"meta": s.meta(),
	})
}

func (s *Server) auditLoginAttempt(username string, r *http.Request, action, result string) {
	_ = s.store.AddAudit(&AuditEntry{
		ActorName: username,
		Action:    action,
		IP:        clientIP(r),
		Result:    result,
		CreatedAt: nowUTC(),
	})
}

func itoa(n int) string {
	if n <= 0 {
		return "1"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		if _, u, err := s.sessionFromRequest(r); err == nil {
			s.audit(u, r, "退出登录", "", "", "ok")
		}
		_ = s.store.RevokeLoginSessionByHash(hashToken(c.Value), nowUTC())
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	_, u, err := s.sessionFromRequest(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "请先登录")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user": viewUser(u, u.ID),
		"meta": s.meta(),
	})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, u *User, ls *LoginSession) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req struct {
		Current string `json:"currentPassword"`
		New     string `json:"newPassword"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !VerifyPassword(u.PasswordHash, req.Current) {
		writeError(w, http.StatusForbidden, "当前密码不正确")
		return
	}
	if err := validatePassword(req.New); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.New == req.Current {
		writeError(w, http.StatusBadRequest, "新密码不能与当前密码相同")
		return
	}
	hash, err := HashPassword(req.New)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存密码")
		return
	}
	if err := s.store.UpdateUserPasswordAndRevokeSessions(u.ID, hash, ls.ID, nowUTC()); err != nil {
		s.logf("change password: %v", err)
		writeError(w, http.StatusInternalServerError, "无法保存密码")
		return
	}
	s.audit(u, r, "修改密码", u.Username, "其他设备的登录会话已失效", "ok")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func viewUser(u *User, selfID string) *User {
	cp := *u
	cp.Self = u.ID == selfID
	cp.PasswordHash = ""
	return &cp
}

// ---------- Users ----------

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request, actor *User, _ *LoginSession) {
	switch r.Method {
	case http.MethodGet:
		users, err := s.store.ListUsers()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取用户列表")
			return
		}
		out := make([]*User, 0, len(users))
		for i := range users {
			out = append(out, viewUser(&users[i], actor.ID))
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": out})
	case http.MethodPost:
		var req struct {
			Username string `json:"username"`
			Name     string `json:"name"`
			Password string `json:"password"`
			Role     string `json:"role"`
		}
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		username, err := normalizeUsername(req.Username)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if !usernameRE.MatchString(username) {
			writeError(w, http.StatusBadRequest, "登录名只能包含小写字母、数字、点、下划线或连字符，长度 3-32 个字符，且以字母或数字开头")
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = username
		}
		if len([]rune(name)) > 40 {
			writeError(w, http.StatusBadRequest, "姓名不能超过 40 个字符")
			return
		}
		if req.Role == "" {
			req.Role = RoleMember
		}
		if req.Role != RoleAdmin && req.Role != RoleMember {
			writeError(w, http.StatusBadRequest, "角色只能是管理员或成员")
			return
		}
		if err := validatePassword(req.Password); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if _, err := s.store.GetUserByUsername(username); err == nil {
			writeError(w, http.StatusConflict, "这个登录名已经存在")
			return
		} else if !errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "服务器内部错误")
			return
		}
		hash, err := HashPassword(req.Password)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法保存密码")
			return
		}
		u := &User{
			ID:           newID("usr"),
			Username:     username,
			Name:         name,
			PasswordHash: hash,
			Role:         req.Role,
			CreatedAt:    nowUTC(),
		}
		if err := s.store.CreateUser(u); err != nil {
			writeError(w, http.StatusInternalServerError, "无法创建用户")
			return
		}
		s.audit(actor, r, "添加用户", username, "角色："+req.Role, "ok")
		writeJSON(w, http.StatusCreated, map[string]any{"user": viewUser(u, actor.ID)})
	default:
		methodNotAllowed(w)
	}
}

// activeAdminCount returns the number of enabled admins excluding excludeID.
func (s *Server) activeAdminCount(excludeID string) (int, error) {
	users, err := s.store.ListUsers()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, u := range users {
		if u.ID != excludeID && u.Role == RoleAdmin && !u.Disabled {
			n++
		}
	}
	return n, nil
}

func (s *Server) handleUserByID(w http.ResponseWriter, r *http.Request, actor *User, _ *LoginSession) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/users/"), "/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	if id == "" {
		writeError(w, http.StatusNotFound, "用户不存在")
		return
	}
	if len(parts) == 2 && parts[1] == "password" {
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleResetPassword(w, r, actor, id)
		return
	}
	if len(parts) != 1 {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}
	target, err := s.store.GetUserByID(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var req struct {
			Name     *string `json:"name"`
			Role     *string `json:"role"`
			Disabled *bool   `json:"disabled"`
		}
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		newRole := target.Role
		if req.Role != nil {
			if *req.Role != RoleAdmin && *req.Role != RoleMember {
				writeError(w, http.StatusBadRequest, "角色只能是管理员或成员")
				return
			}
			newRole = *req.Role
		}
		newDisabled := target.Disabled
		if req.Disabled != nil {
			newDisabled = *req.Disabled
		}
		if target.ID == actor.ID {
			if newDisabled {
				writeError(w, http.StatusBadRequest, "不能停用当前登录的账号")
				return
			}
			if newRole != RoleAdmin {
				writeError(w, http.StatusBadRequest, "不能降级当前登录的管理员账号")
				return
			}
		}
		losingAdmin := target.Role == RoleAdmin && !target.Disabled && (newRole != RoleAdmin || newDisabled)
		if losingAdmin {
			n, err := s.activeAdminCount(target.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "服务器内部错误")
				return
			}
			if n == 0 {
				writeError(w, http.StatusBadRequest, "至少需要保留一个可用的管理员账号")
				return
			}
		}
		var auditAction string
		if req.Name != nil {
			name := strings.TrimSpace(*req.Name)
			if name == "" || len([]rune(name)) > 40 {
				writeError(w, http.StatusBadRequest, "姓名不能为空且不能超过 40 个字符")
				return
			}
			target.Name = name
		}
		if newRole != target.Role {
			target.Role = newRole
			auditAction = "修改用户角色"
		}
		if newDisabled != target.Disabled {
			target.Disabled = newDisabled
			if newDisabled {
				auditAction = "停用账号"
			} else {
				auditAction = "启用账号"
			}
		}
		if err := s.store.UpdateUser(target); err != nil {
			writeError(w, http.StatusInternalServerError, "无法保存用户")
			return
		}
		if newDisabled {
			_ = s.store.RevokeUserSessions(target.ID, nowUTC())
		}
		if auditAction == "" {
			auditAction = "修改用户"
		}
		s.audit(actor, r, auditAction, target.Username, "", "ok")
		writeJSON(w, http.StatusOK, map[string]any{"user": viewUser(target, actor.ID)})
	case http.MethodDelete:
		if target.ID == actor.ID {
			writeError(w, http.StatusBadRequest, "不能删除当前登录的账号")
			return
		}
		if target.Role == RoleAdmin && !target.Disabled {
			n, err := s.activeAdminCount(target.ID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "服务器内部错误")
				return
			}
			if n == 0 {
				writeError(w, http.StatusBadRequest, "至少需要保留一个可用的管理员账号")
				return
			}
		}
		if err := s.store.DeleteUser(target.ID, actor.ID); err != nil {
			if errors.Is(err, ErrNotFound) {
				writeError(w, http.StatusNotFound, "用户不存在")
				return
			}
			writeError(w, http.StatusInternalServerError, "无法删除用户")
			return
		}
		s.audit(actor, r, "删除用户", target.Username, "名下主机与环境转交给操作者", "ok")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request, actor *User, id string) {
	target, err := s.store.GetUserByID(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	if target.ID == actor.ID {
		writeError(w, http.StatusBadRequest, "请在账号菜单中修改自己的密码")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	password := req.Password
	if password == "" {
		password = generatePassword(12)
	}
	if err := validatePassword(password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := HashPassword(password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存密码")
		return
	}
	if err := s.store.UpdateUserPasswordAndRevokeSessions(target.ID, hash, "", nowUTC()); err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存密码")
		return
	}
	s.audit(actor, r, "重置用户密码", target.Username, "该用户的所有登录会话已失效", "ok")
	writeJSON(w, http.StatusOK, map[string]any{"password": password})
}

// ---------- Hosts ----------

func (s *Server) handleHosts(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	switch r.Method {
	case http.MethodGet:
		hosts, err := s.store.ListHosts(u.ID, u.Role == RoleAdmin)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取主机列表")
			return
		}
		for i := range hosts {
			hosts[i].Online = s.tunnels.Online(hosts[i].ID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
	case http.MethodPost:
		var req struct {
			Name string `json:"name"`
		}
		if err := readJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "请填写主机名称")
			return
		}
		if len([]rune(name)) > 48 {
			writeError(w, http.StatusBadRequest, "主机名称不能超过 48 个字符")
			return
		}
		token, hash, prefix := newHostToken()
		h := &Host{
			ID:          newID("hst"),
			OwnerID:     u.ID,
			Name:        name,
			TokenHash:   hash,
			TokenPrefix: prefix,
			CreatedAt:   nowUTC(),
		}
		if err := s.store.CreateHost(h); err != nil {
			writeError(w, http.StatusInternalServerError, "无法创建主机")
			return
		}
		h.Owner = u.Name
		s.audit(u, r, "添加主机", name, "", "ok")
		writeJSON(w, http.StatusCreated, map[string]any{"host": h, "token": token})
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) canAccessOwner(u *User, ownerID string) bool {
	return u.Role == RoleAdmin || u.ID == ownerID
}

func (s *Server) handleHostByID(w http.ResponseWriter, r *http.Request, u *User, _ *LoginSession) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/hosts/"), "/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	if id == "" {
		writeError(w, http.StatusNotFound, "主机不存在")
		return
	}
	h, err := s.store.GetHost(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "主机不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "服务器内部错误")
		return
	}
	if !s.canAccessOwner(u, h.OwnerID) {
		writeError(w, http.StatusNotFound, "主机不存在")
		return
	}
	if len(parts) == 2 && parts[1] == "token" {
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		token, hash, prefix := newHostToken()
		if err := s.store.UpdateHostToken(h.ID, hash, prefix); err != nil {
			writeError(w, http.StatusInternalServerError, "无法更新令牌")
			return
		}
		// Kick the currently connected agent: its token is no longer valid.
		s.tunnels.CloseHost(h.ID)
		h.TokenPrefix = prefix
		h.Online = false
		s.audit(u, r, "重新生成主机令牌", h.Name, "旧令牌立即失效", "ok")
		writeJSON(w, http.StatusOK, map[string]any{"host": h, "token": token})
		return
	}
	if len(parts) != 1 {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}
	switch r.Method {
	case http.MethodDelete:
		envs, _ := s.store.ListEnvsByHost(h.ID)
		s.tunnels.CloseHost(h.ID)
		if err := s.store.DeleteHost(h.ID); err != nil {
			writeError(w, http.StatusInternalServerError, "无法移除主机")
			return
		}
		s.deviceMu.Lock()
		for _, e := range envs {
			delete(s.deviceCache, e.ID)
		}
		s.deviceMu.Unlock()
		s.audit(u, r, "移除主机", h.Name, "同时移除其名下环境；主机上的 t3code 数据不受影响", "ok")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		methodNotAllowed(w)
	}
}
