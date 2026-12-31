// Package protocol defines the wire contract between the hub and host agents.
//
// Every hub→agent operation runs on its own yamux stream and starts with a
// single JSON frame terminated by '\n'. Control operations carry a request in
// the same frame and receive exactly one JSON response frame. Data streams
// ("http") carry raw HTTP/1.1 bytes after the frame; the agent bridges them to
// the local t3code port.
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Frame types.
const (
	TypeCtl  = "ctl"
	TypeHTTP = "http"
)

// Control operations.
const (
	OpSync         = "sync"
	OpPair         = "pair"
	OpDevicesList  = "devices.list"
	OpDeviceRevoke = "device.revoke"
)

// Frame is the first line on every tunnel stream.
type Frame struct {
	Type string          `json:"type"`
	Op   string          `json:"op,omitempty"`
	Env  string          `json:"env,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Response is the single reply line for a control operation.
type Response struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// MaxControlBytes bounds control payloads so a misbehaving peer cannot exhaust memory.
const MaxControlBytes = 4 << 20

// ErrFrameTooLarge is returned when a stream frame exceeds MaxControlBytes.
var ErrFrameTooLarge = errors.New("protocol: frame too large")

// Env modes.
const (
	ModeManaged = "managed"
	ModeAttach  = "attach"
)

// EnvSpec is the desired state of one t3code environment on an agent.
type EnvSpec struct {
	Name           string `json:"name"`
	BaseDir        string `json:"baseDir,omitempty"`
	Mode           string `json:"mode"`
	Port           int    `json:"port,omitempty"`
	DesiredRunning bool   `json:"desiredRunning"`
}

// SyncRequest replaces the hub's complete view of environments on a host.
// Anything not listed is removed from the agent's configuration (t3code data
// directories are never deleted).
type SyncRequest struct {
	Envs []EnvSpec `json:"envs"`
}

// EnvStatus is the observed state of one environment on the agent.
type EnvStatus struct {
	Name      string `json:"name"`
	Running   bool   `json:"running"`
	PID       int    `json:"pid,omitempty"`
	Port      int    `json:"port,omitempty"`
	BaseDir   string `json:"baseDir,omitempty"`
	Mode      string `json:"mode,omitempty"`
	LastError string `json:"lastError,omitempty"`
}

// SyncResponse is returned by the sync operation. It reports the state at the
// moment of the call; starting t3code may still be in progress and is reflected
// by later syncs.
type SyncResponse struct {
	Envs []EnvStatus `json:"envs"`
}

// PairRequest asks the agent to mint a one-time pairing token with `t3 pair`.
type PairRequest struct {
	Env        string `json:"env"`
	Label      string `json:"label,omitempty"`
	TTLSeconds int    `json:"ttlSeconds,omitempty"`
}

// PairResponse is the parsed result of `t3 pair`.
type PairResponse struct {
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// DeviceSession mirrors one session from `t3 auth session list --json`.
type DeviceSession struct {
	SessionID       string     `json:"sessionId"`
	Label           string     `json:"label,omitempty"`
	UserAgent       string     `json:"userAgent,omitempty"`
	IP              string     `json:"ipAddress,omitempty"`
	DeviceType      string     `json:"deviceType,omitempty"`
	OS              string     `json:"os,omitempty"`
	Browser         string     `json:"browser,omitempty"`
	Method          string     `json:"method,omitempty"`
	Connected       bool       `json:"connected"`
	IssuedAt        time.Time  `json:"issuedAt"`
	ExpiresAt       time.Time  `json:"expiresAt"`
	LastConnectedAt *time.Time `json:"lastConnectedAt,omitempty"`
}

// DevicesRequest asks for the sessions of one environment.
type DevicesRequest struct {
	Env string `json:"env"`
}

// DevicesResponse lists active sessions for an environment.
type DevicesResponse struct {
	Sessions []DeviceSession `json:"sessions"`
}

// RevokeRequest ends one device session inside t3code.
type RevokeRequest struct {
	Env       string `json:"env"`
	SessionID string `json:"sessionId"`
}

// RevokeResponse reports whether a session was revoked.
type RevokeResponse struct {
	Revoked bool `json:"revoked"`
}

// Encode marshals v into a JSON line (no trailing newline).
func Encode(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("protocol: encode: %w", err)
	}
	if len(b) > MaxControlBytes {
		return nil, ErrFrameTooLarge
	}
	return b, nil
}
