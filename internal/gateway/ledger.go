package gateway

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"uart2llm/internal/config"
	"uart2llm/internal/pricing"
	usageledger "uart2llm/internal/usage"
)

// A ledger observation retains routing identity separately from the response
// observer, whose model field can change when the provider announces a model.
type requestLedger struct {
	store     *usageledger.Store
	record    usageledger.Record
	settled   atomic.Bool
	request   requestMetadata
	mapped    bool
	forwarded bool
	toolCalls atomic.Int32
	pricing   []config.ModelPrice
}

type requestMetadata struct {
	mu        sync.Mutex
	buffer    []byte
	exhausted bool
}

const (
	requestMetadataLimit = 64 << 10
	ledgerModelNameLimit = 512
)

type ledgerRequestBody struct {
	io.ReadCloser
	metadata *requestMetadata
}

func (b *ledgerRequestBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.metadata.mu.Lock()
	if !b.metadata.exhausted {
		if len(b.metadata.buffer)+n > requestMetadataLimit {
			b.metadata.buffer = nil
			b.metadata.exhausted = true
		} else {
			b.metadata.buffer = append(b.metadata.buffer, p[:n]...)
		}
	}
	b.metadata.mu.Unlock()
	return n, err
}

func extractHeaderSessionID(r *http.Request) string {
	for _, h := range []string{"X-Claude-Code-Session-Id", "X-Codex-Session-Id", "Session_id", "X-Session-Id"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			if clean := ledgerText(v, 128); clean != "" {
				return clean
			}
		}
	}
	return ""
}

func (g *Gateway) beginLedger(r *http.Request, selected route, revision uint64, clientID string) *requestLedger {
	if g.UsageLedger == nil {
		return nil
	}
	l := &requestLedger{store: g.UsageLedger, record: usageledger.Record{
		ID: rand.Text(), ConfigRevision: revision, ClientID: clientID,
		Protocol: string(selected.protocol), Endpoint: ledgerEndpoint(selected),
		SessionID: extractHeaderSessionID(r),
	}}
	if routeUsesModelMapping(selected) && r.Body != nil {
		r.Body = &ledgerRequestBody{ReadCloser: r.Body, metadata: &l.request}
	}
	return l
}

// Endpoint is an API-family template: no query or caller-supplied resource ID
// belongs in persistent request statistics.
func ledgerEndpoint(selected route) string {
	p := selected.upstream
	for _, family := range []string{"/v1/chat/completions", "/v1/fine_tuning/jobs", "/v1/files", "/v1/models", "/responses", "/files", "/models"} {
		if !strings.HasPrefix(p, family+"/") {
			continue
		}
		tail := strings.TrimPrefix(p, family+"/")
		if family == "/responses" && (tail == "compact" || tail == "input_tokens") {
			return p
		}
		parts := strings.Split(tail, "/")
		endpoint := family + "/{id}"
		if len(parts) == 2 {
			switch parts[1] {
			case "cancel", "input_items", "content", "events", "checkpoints":
				endpoint += "/" + parts[1]
			}
		}
		return endpoint
	}
	// The remaining routes are fixed generation/count endpoints.
	return p
}

func (l *requestLedger) route(cfg config.Host, selected route, provider config.Provider, source string, mapped bool, r *http.Request) {
	if cfg.Pricing != nil {
		l.pricing = append([]config.ModelPrice(nil), (*cfg.Pricing)...)
	}
	l.mapped = mapped
	if !mapped {
		return
	}
	metadata, err := requestModelMetadata(r)
	if err != nil {
		return
	}
	public := metadata.Model
	l.record.Streaming = metadata.Stream
	l.record.PublicModel = ledgerText(public, ledgerModelNameLimit)
	l.record.SourceModel = ledgerText(source, ledgerModelNameLimit)
	l.record.ProviderID = ledgerText(provider.ID, 128)
	l.record.ProviderName = ledgerText(provider.DisplayName, 512)
	providers, mappings := configuredProviderMappings(cfg)
	proto := mappingProtocol(selected.protocol)
	if _, mapping, ok := config.FindModelMappingForProtocol(providers, mappings, public, proto); ok {
		l.record.MappingID = ledgerText(mapping.ID, 128)
	} else if selected.protocol == ProtocolAnthropic {
		if _, mapping, ok := config.FindModelMappingForProtocol(providers, mappings, public, "openai"); ok {
			l.record.MappingID = ledgerText(mapping.ID, 128)
		}
	}
}

func ledgerText(value string, limit int) string {
	if len(value) > limit || !utf8.ValidString(value) {
		return ""
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return value
}

func (g *Gateway) finishLedger(l *requestLedger, o *observation, cancelled bool) {
	if l == nil || !l.settled.CompareAndSwap(false, true) {
		return
	}
	r := l.record
	r.StartedAt, r.FinishedAt = o.start.UTC(), g.metrics.clockNow().UTC()
	if r.FinishedAt.Before(r.StartedAt) {
		r.FinishedAt = r.StartedAt
	}
	r.DurationMS = float64(r.FinishedAt.Sub(r.StartedAt)) / float64(time.Millisecond)
	r.HTTPStatus = o.status
	r.Streaming = r.Streaming || o.sse
	r.ResponseModel = ledgerText(o.responseModel, ledgerModelNameLimit)
	if o.firstByte > 0 || o.responseBytes > 0 {
		ms := float64(o.firstByte) / float64(time.Millisecond)
		r.FirstByteMS = &ms
	}
	if o.status >= 200 && o.status < 300 {
		if o.firstOutput > 0 {
			ttft := float64(o.firstOutput) / float64(time.Millisecond)
			r.TTFTMS = &ttft
		} else if r.FirstByteMS != nil && o.generation && o.upstreamAttempted {
			ttft := *r.FirstByteMS
			r.TTFTMS = &ttft
		}
	}
	l.request.mu.Lock()
	var metadata struct {
		Model          string            `json:"model"`
		Stream         bool              `json:"stream"`
		PromptCacheKey string            `json:"prompt_cache_key"`
		Messages       []json.RawMessage `json:"messages"`
		Input          json.RawMessage   `json:"input"`
		Metadata       struct {
			UserID string `json:"user_id"`
		} `json:"metadata"`
	}
	if !l.request.exhausted && json.Unmarshal(l.request.buffer, &metadata) == nil {
		if r.PublicModel == "" {
			r.PublicModel = ledgerText(metadata.Model, ledgerModelNameLimit)
		}
		if !l.mapped && r.SourceModel == "" {
			r.SourceModel = r.PublicModel
		}
		r.Streaming = r.Streaming || metadata.Stream
		if r.MessageTurns == 0 {
			if len(metadata.Messages) > 0 {
				r.MessageTurns = len(metadata.Messages)
			} else if rawIn := bytes.TrimSpace(metadata.Input); len(rawIn) > 0 {
				if rawIn[0] == '[' {
					var items []json.RawMessage
					if json.Unmarshal(rawIn, &items) == nil {
						r.MessageTurns = len(items)
					}
				} else if rawIn[0] == '"' {
					r.MessageTurns = 1
				}
			}
		}
		if r.SessionID == "" {
			if uid := strings.TrimSpace(metadata.Metadata.UserID); uid != "" {
				if idx := strings.LastIndex(uid, "_session_"); idx >= 0 && idx+9 < len(uid) {
					r.SessionID = ledgerText(uid[idx+9:], 128)
				} else {
					r.SessionID = ledgerText(uid, 128)
				}
			} else if metadata.PromptCacheKey != "" {
				r.SessionID = ledgerText(strings.TrimSpace(metadata.PromptCacheKey), 128)
			}
		}
	}
	l.request.buffer = nil
	l.request.exhausted = true
	l.request.mu.Unlock()
	success, unknown := o.outcome(cancelled)
	switch {
	case cancelled:
		r.Outcome, r.ErrorCode = "cancelled", "client_cancelled"
	case o.rejected || (!l.forwarded && o.status >= 400 && o.status < 500):
		r.Outcome = "rejected"
	case success:
		r.Outcome = "succeeded"
	case unknown:
		r.Outcome = "unknown"
	default:
		r.Outcome = "failed"
	}
	if r.SessionID == "" && o.generation && r.Outcome != "rejected" && r.ClientID != "" {
		bucket := strconv.FormatInt(r.FinishedAt.Unix()/1800, 10)
		sum := sha256.Sum256([]byte(r.ClientID + "|" + r.PublicModel + "|" + bucket))
		r.SessionID = "auto-" + hex.EncodeToString(sum[:6])
	}
	if r.ErrorCode == "" {
		r.ErrorCode = o.errorCode
	}
	if r.ErrorCode == "" && r.Outcome == "failed" {
		switch {
		case o.terminalFailure:
			r.ErrorCode = "upstream_terminal_error"
		case o.terminalIncomplete:
			r.ErrorCode = "upstream_incomplete"
		case o.streamError:
			r.ErrorCode = "upstream_stream_error"
		case o.handlerFailure:
			r.ErrorCode = "handler_error"
		default:
			r.ErrorCode = "upstream_http_error"
		}
	}
	actual := o.usage
	if o.latestUsageKnown && o.latestUsage.hasInput && o.latestUsage.hasOutput {
		actual = &o.latestUsage
	}
	if o.generation && o.upstreamAttempted && actual != nil && actual.hasInput && actual.hasOutput {
		r.Tokens = &usageledger.Tokens{
			Input: actual.Input, FreshInput: actual.FreshInput, CacheRead: actual.CacheRead,
			CacheWrite: actual.CacheWrite, Output: actual.Output, Reasoning: actual.Reasoning, Total: actual.Total,
		}
		if actual.Output > 0 && r.DurationMS > 0 {
			decodeMS := r.DurationMS
			if r.TTFTMS != nil && r.DurationMS > *r.TTFTMS {
				decodeMS = r.DurationMS - *r.TTFTMS
			}
			decodeSec := decodeMS / 1000.0
			if decodeSec > 0.0005 {
				tps := float64(actual.Output) / decodeSec
				if !math.IsNaN(tps) && !math.IsInf(tps, 0) && tps > 0 {
					r.TPS = &tps
				}
			}
		}
		overrides := l.pricing
		if len(overrides) == 0 && g.Config != nil {
			if p := g.Config().Pricing; p != nil {
				overrides = *p
			}
		}
		r.CostMicros, r.Currency = pricing.Calculate(r.PublicModel, r.SourceModel, r.Tokens, overrides)
	}
	r.ToolCalls = int(l.toolCalls.Load()) + int(o.toolCalls.Load())
	l.store.Append(r)
}
