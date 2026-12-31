package hub

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// Session cookie and lifetime.
const (
	sessionCookieName = "t3harbor_session"
	sessionTTL        = 30 * 24 * time.Hour
	maxFailedLogins   = 5
	lockoutDuration   = 5 * time.Minute
)

type argonParams struct {
	memory  uint32
	time    uint32
	threads uint8
	keyLen  uint32
	saltLen uint32
}

// OWASP-recommended Argon2id baseline (64 MiB, t=2, p=4).
var defaultArgon = argonParams{memory: 64 * 1024, time: 2, threads: 4, keyLen: 32, saltLen: 16}

// HashPassword derives an encoded Argon2id hash for password.
func HashPassword(password string) (string, error) {
	return hashPasswordWith(password, defaultArgon)
}

func hashPasswordWith(password string, p argonParams) (string, error) {
	if len(password) > 1024 {
		return "", errors.New("密码过长")
	}
	salt := make([]byte, p.saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, p.keyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.memory, p.time, p.threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword reports whether password matches the encoded Argon2id hash.
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var memory uint32
	var iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil {
		return false
	}
	if memory == 0 || memory > 1024*1024 || iterations == 0 || iterations > 16 || threads == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 || len(want) > 128 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func validatePassword(password string) error {
	if len(password) < 8 {
		return errors.New("密码至少需要 8 位")
	}
	if len(password) > 128 {
		return errors.New("密码不能超过 128 位")
	}
	return nil
}

// ---------- Login session cookies ----------

func (s *Server) createLoginSession(w http.ResponseWriter, r *http.Request, u *User) error {
	token := randomToken(32)
	now := nowUTC()
	ls := &LoginSession{
		ID:        newID("ses"),
		UserID:    u.ID,
		TokenHash: hashToken(token),
		UserAgent: truncate(r.UserAgent(), 300),
		IP:        clientIP(r),
		CreatedAt: now,
		ExpiresAt: now.Add(sessionTTL),
	}
	if err := s.store.CreateLoginSession(ls); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  ls.ExpiresAt,
		MaxAge:   int(sessionTTL / time.Second),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) sessionFromRequest(r *http.Request) (*LoginSession, *User, error) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil, nil, ErrNotFound
	}
	ls, u, err := s.store.GetLoginSessionByHash(hashToken(c.Value), nowUTC())
	if err != nil {
		return nil, nil, err
	}
	if u.Disabled {
		return nil, nil, ErrNotFound
	}
	return ls, u, nil
}

// requireAuth wraps an API handler, answering 401 when there is no valid login.
func (s *Server) requireAuth(next func(http.ResponseWriter, *http.Request, *User, *LoginSession)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ls, u, err := s.sessionFromRequest(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		next(w, r, u, ls)
	}
}

// requireAdmin wraps an admin-only API handler.
func (s *Server) requireAdmin(next func(http.ResponseWriter, *http.Request, *User, *LoginSession)) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request, u *User, ls *LoginSession) {
		if u.Role != RoleAdmin {
			writeError(w, http.StatusForbidden, "需要管理员权限")
			return
		}
		next(w, r, u, ls)
	})
}

// ---------- Login rate limiting ----------

// loginLimiter throttles login attempts per client IP independently of the
// per-account lockout stored in the database.
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	limit    int
	window   time.Duration
}

func newLoginLimiter(limit int, window time.Duration) *loginLimiter {
	return &loginLimiter{attempts: map[string][]time.Time{}, limit: limit, window: window}
}

func (l *loginLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	list := l.attempts[key]
	kept := list[:0]
	for _, t := range list {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.limit {
		l.attempts[key] = kept
		return false
	}
	l.attempts[key] = append(kept, now)
	return true
}

func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	delete(l.attempts, key)
	l.mu.Unlock()
}

func (l *loginLimiter) gc(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	for k, list := range l.attempts {
		kept := list[:0]
		for _, t := range list {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(l.attempts, k)
		} else {
			l.attempts[k] = kept
		}
	}
}

// ---------- Audit helper ----------

// audit appends an audit entry attributed to u (which may be nil for system events).
func (s *Server) audit(u *User, r *http.Request, action, target, detail, result string) {
	a := &AuditEntry{
		Action:    action,
		Target:    target,
		Detail:    truncate(detail, 500),
		Result:    result,
		CreatedAt: nowUTC(),
	}
	if u != nil {
		a.ActorID = u.ID
		a.ActorName = u.Name
		if a.ActorName == "" {
			a.ActorName = u.Username
		}
	} else {
		a.ActorName = "系统"
	}
	if r != nil {
		a.IP = clientIP(r)
	}
	if err := s.store.AddAudit(a); err != nil {
		s.logf("audit write failed: %v", err)
	}
}

// hostToken generates a new host access token, its hash and display prefix.
func newHostToken() (token, hash, prefix string) {
	token = "t3h_" + randomToken(24)
	hash = hashToken(token)
	prefix = token[:12]
	return
}

// escapeLike escapes LIKE wildcards for simple search filters.
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

var _ = strconv.Itoa
var _ = context.Background
