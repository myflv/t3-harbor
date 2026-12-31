package hub

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/myflv/t3-harbor/internal/protocol"
)

//go:embed schema.sql
var schemaSQL string

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// Store is the hub's SQLite-backed persistence layer.
//
// SQLite in WAL mode with a single writer connection is intentionally chosen
// for the single-node, self-hosted deployment target: zero external services,
// atomic backups via file copy/VACUUM INTO, and sub-millisecond queries. All
// access goes through this type, so a PostgreSQL adapter can be introduced
// without touching the API or tunnel layers (see docs/architecture.md).
type Store struct {
	db   *sql.DB
	path string
}

// OpenStore opens (creating if needed) the SQLite database at path and applies
// the embedded schema.
func OpenStore(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("store: empty path")
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("store: create dir: %w", err)
		}
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	// One connection serializes writes (SQLite allows a single writer) and
	// avoids SQLITE_BUSY under concurrent API requests. Queries are tiny.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	// The database holds password hashes, host token hashes and TLS private
	// keys; keep it readable only by the hub process user.
	if err := os.Chmod(path, 0o600); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: chmod: %w", err)
	}
	return &Store{db: db, path: path}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// BackupTo writes a consistent snapshot of the database to dst using SQLite's
// VACUUM INTO. The destination must not exist.
func (s *Store) BackupTo(dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("backup destination exists: %s", dst)
	}
	if _, err := s.db.Exec("VACUUM INTO ?", dst); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	return os.Chmod(dst, 0o600)
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMs(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

func fromNullMs(v sql.NullInt64) *time.Time {
	if !v.Valid || v.Int64 == 0 {
		return nil
	}
	t := time.UnixMilli(v.Int64).UTC()
	return &t
}

func nullMs(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

// ---------- Users ----------

// CountUsers returns the number of accounts.
func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateUser inserts u.
func (s *Store) CreateUser(u *User) error {
	_, err := s.db.Exec(`INSERT INTO users
		(id, username, name, password_hash, role, disabled, must_change_password, failed_logins, locked_until, created_at, last_login_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.Name, u.PasswordHash, u.Role, boolInt(u.Disabled), boolInt(u.MustChangePassword),
		u.FailedLogins, nullMs(u.LockedUntil), ms(u.CreatedAt), nullMs(u.LastLoginAt))
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

const userColumns = `id, username, name, password_hash, role, disabled, must_change_password, failed_logins, locked_until, created_at, last_login_at`

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var u User
	var disabled, must int
	var locked, last sql.NullInt64
	var created int64
	err := row.Scan(&u.ID, &u.Username, &u.Name, &u.PasswordHash, &u.Role, &disabled, &must,
		&u.FailedLogins, &locked, &created, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan user: %w", err)
	}
	u.Disabled = disabled != 0
	u.MustChangePassword = must != 0
	u.LockedUntil = fromNullMs(locked)
	u.CreatedAt = fromMs(created)
	u.LastLoginAt = fromNullMs(last)
	return &u, nil
}

// GetUserByID loads a user.
func (s *Store) GetUserByID(id string) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userColumns+` FROM users WHERE id = ?`, id))
}

// GetUserByUsername loads a user by normalized username.
func (s *Store) GetUserByUsername(username string) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userColumns+` FROM users WHERE username = ?`, username))
}

// ListUsers returns all users ordered by creation time.
func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userColumns + ` FROM users ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// UpdateUser persists mutable account fields.
func (s *Store) UpdateUser(u *User) error {
	res, err := s.db.Exec(`UPDATE users SET name = ?, password_hash = ?, role = ?, disabled = ?,
		must_change_password = ?, failed_logins = ?, locked_until = ?, last_login_at = ? WHERE id = ?`,
		u.Name, u.PasswordHash, u.Role, boolInt(u.Disabled), boolInt(u.MustChangePassword),
		u.FailedLogins, nullMs(u.LockedUntil), nullMs(u.LastLoginAt), u.ID)
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUser removes an account, transferring its hosts and environments to
// the given successor inside one transaction.
func (s *Store) DeleteUser(id, successorID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if successorID != "" {
		if _, err := tx.Exec(`UPDATE hosts SET owner_id = ? WHERE owner_id = ?`, successorID, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE envs SET owner_id = ? WHERE owner_id = ?`, successorID, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// UpdateUserPasswordAndRevokeSessions sets a new password hash and revokes all
// login sessions of the user, optionally keeping one session.
func (s *Store) UpdateUserPasswordAndRevokeSessions(userID, hash, keepSessionID string, at time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE users SET password_hash = ?, must_change_password = 0, failed_logins = 0, locked_until = NULL WHERE id = ?`, hash, userID); err != nil {
		return err
	}
	if keepSessionID != "" {
		if _, err := tx.Exec(`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND id != ? AND revoked_at IS NULL`, ms(at), userID, keepSessionID); err != nil {
			return err
		}
	} else if _, err := tx.Exec(`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, ms(at), userID); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------- Login sessions ----------

// CreateLoginSession stores a new console session.
func (s *Store) CreateLoginSession(ls *LoginSession) error {
	_, err := s.db.Exec(`INSERT INTO sessions (id, user_id, token_hash, user_agent, ip, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, ls.ID, ls.UserID, ls.TokenHash, ls.UserAgent, ls.IP, ms(ls.CreatedAt), ms(ls.ExpiresAt))
	return err
}

// GetLoginSessionByHash returns the session and its user when the token is
// valid (not revoked, not expired).
func (s *Store) GetLoginSessionByHash(hash string, now time.Time) (*LoginSession, *User, error) {
	var ls LoginSession
	var created, expires int64
	var revoked sql.NullInt64
	err := s.db.QueryRow(`SELECT id, user_id, token_hash, user_agent, ip, created_at, expires_at, revoked_at
		FROM sessions WHERE token_hash = ?`, hash).Scan(&ls.ID, &ls.UserID, &ls.TokenHash, &ls.UserAgent, &ls.IP, &created, &expires, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	ls.CreatedAt = fromMs(created)
	ls.ExpiresAt = fromMs(expires)
	ls.RevokedAt = fromNullMs(revoked)
	if ls.RevokedAt != nil || !ls.ExpiresAt.After(now) {
		return nil, nil, ErrNotFound
	}
	u, err := s.GetUserByID(ls.UserID)
	if err != nil {
		return nil, nil, err
	}
	return &ls, u, nil
}

// RevokeLoginSessionByHash marks the session with the given token hash revoked.
func (s *Store) RevokeLoginSessionByHash(hash string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE sessions SET revoked_at = ? WHERE token_hash = ? AND revoked_at IS NULL`, ms(at), hash)
	return err
}

// RevokeUserSessions marks every active login session of a user revoked.
func (s *Store) RevokeUserSessions(userID string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, ms(at), userID)
	return err
}

// PruneSessions deletes sessions that expired more than a day ago.
func (s *Store) PruneSessions(before time.Time) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at < ? OR revoked_at IS NOT NULL AND revoked_at < ?`, ms(before), ms(before))
	return err
}

// ---------- Hosts ----------

// CreateHost inserts a host.
func (s *Store) CreateHost(h *Host) error {
	_, err := s.db.Exec(`INSERT INTO hosts (id, owner_id, name, token_hash, token_prefix, agent_version, platform, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, h.ID, h.OwnerID, h.Name, h.TokenHash, h.TokenPrefix, h.AgentVersion, h.Platform, ms(h.CreatedAt), nullMs(h.LastSeenAt))
	return err
}

const hostColumns = `id, owner_id, name, token_hash, token_prefix, agent_version, platform, created_at, last_seen_at`

func scanHost(row interface{ Scan(...any) error }) (*Host, error) {
	var h Host
	var created int64
	var last sql.NullInt64
	err := row.Scan(&h.ID, &h.OwnerID, &h.Name, &h.TokenHash, &h.TokenPrefix, &h.AgentVersion, &h.Platform, &created, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	h.CreatedAt = fromMs(created)
	h.LastSeenAt = fromNullMs(last)
	return &h, nil
}

// GetHost loads a host by id.
func (s *Store) GetHost(id string) (*Host, error) {
	return scanHost(s.db.QueryRow(`SELECT `+hostColumns+` FROM hosts WHERE id = ?`, id))
}

// GetHostByTokenHash loads the host owning a token hash.
func (s *Store) GetHostByTokenHash(hash string) (*Host, error) {
	return scanHost(s.db.QueryRow(`SELECT `+hostColumns+` FROM hosts WHERE token_hash = ?`, hash))
}

// ListHosts lists hosts; all=false restricts to ownerID.
func (s *Store) ListHosts(ownerID string, all bool) ([]Host, error) {
	q := `SELECT h.id, h.owner_id, h.name, h.token_hash, h.token_prefix, h.agent_version, h.platform, h.created_at, h.last_seen_at,
		COALESCE(u.name, ''), COALESCE(u.username, ''),
		(SELECT COUNT(*) FROM envs e WHERE e.host_id = h.id)
		FROM hosts h LEFT JOIN users u ON u.id = h.owner_id`
	var args []any
	if !all {
		q += ` WHERE h.owner_id = ?`
		args = append(args, ownerID)
	}
	q += ` ORDER BY h.created_at ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Host{}
	for rows.Next() {
		var h Host
		var created int64
		var last sql.NullInt64
		var ownerName, ownerUsername string
		if err := rows.Scan(&h.ID, &h.OwnerID, &h.Name, &h.TokenHash, &h.TokenPrefix, &h.AgentVersion, &h.Platform,
			&created, &last, &ownerName, &ownerUsername, &h.EnvCount); err != nil {
			return nil, err
		}
		h.CreatedAt = fromMs(created)
		h.LastSeenAt = fromNullMs(last)
		if ownerName != "" {
			h.Owner = ownerName
		} else {
			h.Owner = ownerUsername
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// UpdateHostToken replaces a host's access token.
func (s *Store) UpdateHostToken(id, tokenHash, prefix string) error {
	res, err := s.db.Exec(`UPDATE hosts SET token_hash = ?, token_prefix = ? WHERE id = ?`, tokenHash, prefix, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchHost records the last time an agent was seen.
func (s *Store) TouchHost(id string, at time.Time, version, platform string) error {
	_, err := s.db.Exec(`UPDATE hosts SET last_seen_at = ?, agent_version = CASE WHEN ? != '' THEN ? ELSE agent_version END,
		platform = CASE WHEN ? != '' THEN ? ELSE platform END WHERE id = ?`, ms(at), version, version, platform, platform, id)
	return err
}

// DeleteHost removes a host and (via FK cascade) its environments.
func (s *Store) DeleteHost(id string) error {
	res, err := s.db.Exec(`DELETE FROM hosts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------- Environments ----------

// CreateEnv inserts an environment.
func (s *Store) CreateEnv(e *Env) error {
	_, err := s.db.Exec(`INSERT INTO envs (id, owner_id, host_id, name, base_dir, mode, port, desired_running, running, pid, last_error, status_updated_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.OwnerID, e.HostID, e.Name, e.BaseDir, e.Mode, e.Port, boolInt(e.DesiredRunning), boolInt(e.Running), e.PID, e.LastError,
		nullMs(e.StatusUpdated), ms(e.CreatedAt), ms(e.UpdatedAt))
	return err
}

const envSelect = `SELECT e.id, e.owner_id, e.host_id, e.name, e.base_dir, e.mode, e.port, e.desired_running, e.running, e.pid,
	e.last_error, e.status_updated_at, e.created_at, e.updated_at,
	COALESCE(h.name, ''), COALESCE(u.name, ''), COALESCE(u.username, '')
	FROM envs e LEFT JOIN hosts h ON h.id = e.host_id LEFT JOIN users u ON u.id = e.owner_id`

func scanEnv(row interface{ Scan(...any) error }) (*Env, error) {
	var e Env
	var desired, running int
	var status sql.NullInt64
	var created, updated int64
	var ownerName, ownerUsername string
	err := row.Scan(&e.ID, &e.OwnerID, &e.HostID, &e.Name, &e.BaseDir, &e.Mode, &e.Port, &desired, &running, &e.PID,
		&e.LastError, &status, &created, &updated, &e.HostName, &ownerName, &ownerUsername)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	e.DesiredRunning = desired != 0
	e.Running = running != 0
	e.StatusUpdated = fromNullMs(status)
	e.CreatedAt = fromMs(created)
	e.UpdatedAt = fromMs(updated)
	if ownerName != "" {
		e.OwnerName = ownerName
	} else {
		e.OwnerName = ownerUsername
	}
	return &e, nil
}

// GetEnv loads an environment by id.
func (s *Store) GetEnv(id string) (*Env, error) {
	return scanEnv(s.db.QueryRow(envSelect+` WHERE e.id = ?`, id))
}

// GetEnvByName loads an environment by globally unique subdomain label.
func (s *Store) GetEnvByName(name string) (*Env, error) {
	return scanEnv(s.db.QueryRow(envSelect+` WHERE e.name = ?`, name))
}

// ListEnvs lists environments with host and owner names; all=false restricts to ownerID.
func (s *Store) ListEnvs(ownerID string, all bool) ([]Env, error) {
	q := envSelect
	var args []any
	if !all {
		q += ` WHERE e.owner_id = ?`
		args = append(args, ownerID)
	}
	q += ` ORDER BY e.created_at ASC, e.name ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Env{}
	for rows.Next() {
		e, err := scanEnv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// ListEnvsByHost returns all environments of one host (any owner).
func (s *Store) ListEnvsByHost(hostID string) ([]Env, error) {
	rows, err := s.db.Query(envSelect+` WHERE e.host_id = ? ORDER BY e.created_at ASC`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Env{}
	for rows.Next() {
		e, err := scanEnv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// UpdateEnv persists the editable fields of an environment.
func (s *Store) UpdateEnv(e *Env) error {
	res, err := s.db.Exec(`UPDATE envs SET base_dir = ?, mode = ?, port = ?, desired_running = ?, updated_at = ? WHERE id = ?`,
		e.BaseDir, e.Mode, e.Port, boolInt(e.DesiredRunning), ms(e.UpdatedAt), e.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateEnvStatus applies statuses reported by an agent for one host.
func (s *Store) UpdateEnvStatus(hostID string, statuses []protocol.EnvStatus, at time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, st := range statuses {
		if _, err := tx.Exec(`UPDATE envs SET running = ?, pid = ?,
			port = CASE WHEN ? > 0 THEN ? ELSE port END,
			base_dir = CASE WHEN ? != '' THEN ? ELSE base_dir END,
			last_error = ?, status_updated_at = ? WHERE host_id = ? AND name = ?`,
			boolInt(st.Running), st.PID, st.Port, st.Port, st.BaseDir, st.BaseDir, st.LastError, ms(at), hostID, st.Name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteEnv removes an environment (pair grants cascade).
func (s *Store) DeleteEnv(id string) error {
	res, err := s.db.Exec(`DELETE FROM envs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------- Pair grants ----------

// CreatePairGrant records a minted pairing code.
func (s *Store) CreatePairGrant(g *PairGrant) error {
	_, err := s.db.Exec(`INSERT INTO pair_grants (id, env_id, env_name, user_id, label, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.EnvID, g.EnvName, g.UserID, g.Label, ms(g.ExpiresAt), ms(g.CreatedAt))
	return err
}

// LatestPairGrant returns the most recent pair grant visible to ownerID (all=true for admins).
func (s *Store) LatestPairGrant(ownerID string, all bool) (*PairGrant, error) {
	q := `SELECT p.id, p.env_id, p.env_name, p.user_id, p.label, p.expires_at, p.created_at
		FROM pair_grants p LEFT JOIN envs e ON e.id = p.env_id`
	var args []any
	if !all {
		q += ` WHERE e.owner_id = ?`
		args = append(args, ownerID)
	}
	q += ` ORDER BY p.created_at DESC LIMIT 1`
	var g PairGrant
	var exp, created int64
	err := s.db.QueryRow(q, args...).Scan(&g.ID, &g.EnvID, &g.EnvName, &g.UserID, &g.Label, &exp, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	g.ExpiresAt = fromMs(exp)
	g.CreatedAt = fromMs(created)
	return &g, nil
}

// ---------- Audit ----------

// AddAudit appends an audit record.
func (s *Store) AddAudit(a *AuditEntry) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = nowUTC()
	}
	_, err := s.db.Exec(`INSERT INTO audit_logs (actor_id, actor_name, action, target, detail, ip, result, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, a.ActorID, a.ActorName, a.Action, a.Target, a.Detail, a.IP, a.Result, ms(a.CreatedAt))
	return err
}

// ListAudit returns the newest audit entries, optionally restricted to one actor.
func (s *Store) ListAudit(actorID string, all bool, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	q := `SELECT id, actor_id, actor_name, action, target, detail, ip, result, created_at FROM audit_logs`
	var args []any
	if !all {
		q += ` WHERE actor_id = ?`
		args = append(args, actorID)
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var a AuditEntry
		var created int64
		if err := rows.Scan(&a.ID, &a.ActorID, &a.ActorName, &a.Action, &a.Target, &a.Detail, &a.IP, &a.Result, &created); err != nil {
			return nil, err
		}
		a.CreatedAt = fromMs(created)
		out = append(out, a)
	}
	return out, rows.Err()
}

// PruneAudit deletes audit records older than before.
func (s *Store) PruneAudit(before time.Time) error {
	_, err := s.db.Exec(`DELETE FROM audit_logs WHERE created_at < ?`, ms(before))
	return err
}

// ---------- Settings ----------

// GetSetting returns the raw value for key.
func (s *Store) GetSetting(key string) (string, bool, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// SetSetting upserts a setting value.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value, ms(nowUTC()))
	return err
}
