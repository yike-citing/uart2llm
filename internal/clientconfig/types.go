// Package clientconfig manages explicit, reversible user-level client bindings.
package clientconfig

import (
	"errors"
	"time"
	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
)

var (
	ErrConflict    = errors.New("client configuration conflict")
	ErrInvalid     = errors.New("invalid client configuration request")
	ErrUnavailable = errors.New("client configuration unavailable")
)

type Options struct {
	StateDir   string                       `json:"state_dir"`
	Secrets    credentials.Store            `json:"-"`
	Snapshot   func() (config.Host, uint64) `json:"-"`
	APIBaseURL func() string                `json:"-"`
	Roots      map[string]string            `json:"-"`
}
type PlanRequest struct {
	Model       string `json:"model"`
	FastModel   string `json:"fast_model,omitempty"`
	WireAPI     string `json:"wire_api,omitempty"`
	Switchboard bool   `json:"switchboard,omitempty"`
	Version     string `json:"version"`
	Revision    uint64 `json:"revision"`
}
type SwitchRequest struct {
	Model     string `json:"model"`
	FastModel string `json:"fast_model,omitempty"`
	WireAPI   string `json:"wire_api,omitempty"`
	Version   string `json:"version,omitempty"`
}
type ApplyRequest struct {
	PlanID string `json:"plan_id"`
}
type Client struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	ConfigPath string   `json:"config_path"`
	Version    string   `json:"version"`
	State      string   `json:"state"`
	Available  bool     `json:"available"`
	Message    string   `json:"message"`
	Binding    *Binding `json:"binding"`
}
type Binding struct {
	ClientID        string    `json:"client_id"`
	Model           string    `json:"model"`
	FastModel       string    `json:"fast_model,omitempty"`
	WireAPI         string    `json:"wire_api,omitempty"`
	State           string    `json:"state"`
	UpdatedAt       time.Time `json:"updated_at"`
	RestartRequired bool      `json:"restart_required"`
	Warnings        []string  `json:"warnings"`
}
type Plan struct {
	PlanID          string        `json:"plan_id"`
	ClientID        string        `json:"client_id"`
	Model           string        `json:"model"`
	FastModel       string        `json:"fast_model,omitempty"`
	WireAPI         string        `json:"wire_api,omitempty"`
	Revision        uint64        `json:"revision"`
	ExpiresAt       time.Time     `json:"expires_at"`
	RestartRequired bool          `json:"restart_required"`
	CanApply        bool          `json:"can_apply"`
	Warnings        []string      `json:"warnings"`
	Files           []FilePreview `json:"files"`
}
type FilePreview struct {
	Path    string   `json:"path"`
	Action  string   `json:"action"`
	Changes []Change `json:"changes"`
}
type Change struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}
