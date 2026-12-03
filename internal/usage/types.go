// Package usage stores bounded request metadata. Request bodies, credentials,
// headers and arbitrary upstream error messages do not belong in this ledger.
package usage

import (
	"errors"
	"time"
)

const (
	MaxRecords     = 20_000
	MaxFileBytes   = 32 << 20
	MaxRecordBytes = 16 << 10
	Retention      = 31 * 24 * time.Hour
	FlushInterval  = 5 * time.Second
)

var (
	ErrClosed  = errors.New("usage: store is closed")
	ErrCorrupt = errors.New("usage: invalid snapshot; original file preserved")
)

type Tokens struct {
	Input      uint64 `json:"input"`
	FreshInput uint64 `json:"fresh_input"`
	CacheRead  uint64 `json:"cache_read"`
	CacheWrite uint64 `json:"cache_write"`
	Output     uint64 `json:"output"`
	Reasoning  uint64 `json:"reasoning"`
	Total      uint64 `json:"total"`
}

type Record struct {
	ID             string    `json:"id"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
	ConfigRevision uint64    `json:"config_revision"`
	ProviderID     string    `json:"provider_id"`
	ProviderName   string    `json:"provider_name"`
	ClientID       string    `json:"client_id"`
	Protocol       string    `json:"protocol"`
	Endpoint       string    `json:"endpoint"`
	MappingID      string    `json:"mapping_id"`
	PublicModel    string    `json:"public_model"`
	SourceModel    string    `json:"source_model"`
	ResponseModel  string    `json:"response_model"`
	Outcome        string    `json:"outcome"`
	HTTPStatus     int       `json:"http_status"`
	Streaming      bool      `json:"streaming"`
	DurationMS     float64   `json:"duration_ms"`
	FirstByteMS    *float64  `json:"first_byte_ms"`
	Tokens         *Tokens   `json:"tokens"`
	ErrorCode      string    `json:"error_code,omitempty"`
	SessionID      string    `json:"session_id,omitempty"`
	TTFTMS         *float64  `json:"ttft_ms,omitempty"`
	TPS            *float64  `json:"tps,omitempty"`
	ToolCalls      int       `json:"tool_calls,omitempty"`
	MessageTurns   int       `json:"message_turns,omitempty"`
	Bridged        bool      `json:"bridged,omitempty"`
	CostMicros     *int64    `json:"cost_micros,omitempty"`
	Currency       string    `json:"currency,omitempty"`
}

type Query struct {
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	ProviderID  string    `json:"provider_id"`
	PublicModel string    `json:"model"`
	ClientID    string    `json:"client_id"`
	Protocol    string    `json:"protocol"`
	Outcome     string    `json:"outcome"`
	GroupBy     string    `json:"group_by"`
	Offset      int       `json:"offset"`
	Limit       int       `json:"limit"`
}

type Status struct {
	Since            time.Time  `json:"since"`
	Oldest           *time.Time `json:"oldest"`
	Retained         int        `json:"retained"`
	Truncated        bool       `json:"truncated"`
	LastSavedAt      *time.Time `json:"last_saved_at"`
	PersistenceError string     `json:"persistence_error"`
	Dropped          uint64     `json:"dropped"`
}

type Page struct {
	Items  []Record `json:"items"`
	Total  int      `json:"total"`
	Offset int      `json:"offset"`
	Limit  int      `json:"limit"`
	Status Status   `json:"status"`
}

type Summary struct {
	Total          uint64           `json:"total"`
	Succeeded      uint64           `json:"succeeded"`
	Failed         uint64           `json:"failed"`
	Unknown        uint64           `json:"unknown"`
	Cancelled      uint64           `json:"cancelled"`
	Rejected       uint64           `json:"rejected"`
	UsageReported  uint64           `json:"usage_reported"`
	UsageMissing   uint64           `json:"usage_missing"`
	Tokens         Tokens           `json:"tokens"`
	CostByCurrency map[string]int64 `json:"cost_by_currency,omitempty"`
	Groups         []Group          `json:"groups"`
	Status         Status           `json:"status"`
}

type Group struct {
	Key            string           `json:"key"`
	Total          uint64           `json:"total"`
	Succeeded      uint64           `json:"succeeded"`
	Failed         uint64           `json:"failed"`
	Unknown        uint64           `json:"unknown"`
	Cancelled      uint64           `json:"cancelled"`
	Rejected       uint64           `json:"rejected"`
	UsageReported  uint64           `json:"usage_reported"`
	UsageMissing   uint64           `json:"usage_missing"`
	Tokens         Tokens           `json:"tokens"`
	CostByCurrency map[string]int64 `json:"cost_by_currency,omitempty"`
}

type Facets struct {
	Providers []string `json:"providers"`
	Models    []string `json:"models"`
	Clients   []string `json:"clients"`
	Protocols []string `json:"protocols"`
	Outcomes  []string `json:"outcomes"`
}

type SeriesBucket struct {
	Start           time.Time        `json:"start"`
	Requests        uint64           `json:"requests"`
	Succeeded       uint64           `json:"succeeded"`
	Failed          uint64           `json:"failed"`
	InputTokens     uint64           `json:"input_tokens"`
	CacheReadTokens uint64           `json:"cache_read_tokens"`
	OutputTokens    uint64           `json:"output_tokens"`
	TotalTokens     uint64           `json:"total_tokens"`
	AvgTTFTMS       *float64         `json:"avg_ttft_ms,omitempty"`
	CostByCurrency  map[string]int64 `json:"cost_by_currency,omitempty"`
}

type SeriesResult struct {
	Start   time.Time      `json:"start"`
	End     time.Time      `json:"end"`
	Bucket  string         `json:"bucket"`
	Buckets []SeriesBucket `json:"buckets"`
}

type SessionSummary struct {
	SessionID       string           `json:"session_id"`
	ClientID        string           `json:"client_id"`
	PrimaryModel    string           `json:"primary_model"`
	Models          []string         `json:"models"`
	ProviderNames   []string         `json:"provider_names"`
	Turns           int              `json:"turns"`
	ToolCalls       int              `json:"tool_calls"`
	BridgedCount    int              `json:"bridged_count"`
	InputTokens     uint64           `json:"input_tokens"`
	CacheReadTokens uint64           `json:"cache_read_tokens"`
	OutputTokens    uint64           `json:"output_tokens"`
	TotalTokens     uint64           `json:"total_tokens"`
	CostByCurrency  map[string]int64 `json:"cost_by_currency,omitempty"`
	AvgTTFTMS       *float64         `json:"avg_ttft_ms,omitempty"`
	StartedAt       time.Time        `json:"started_at"`
	LastAt          time.Time        `json:"last_at"`
	ErrorCount      int              `json:"error_count"`
}

type SessionsPage struct {
	Items  []SessionSummary `json:"items"`
	Total  int              `json:"total"`
	Offset int              `json:"offset"`
	Limit  int              `json:"limit"`
	Status Status           `json:"status"`
}

type SessionDetail struct {
	Summary SessionSummary `json:"summary"`
	Records []Record       `json:"records"`
}
