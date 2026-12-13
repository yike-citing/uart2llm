package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	_ "time/tzdata"
)

type ProtocolStatistics struct {
	Requests           uint64 `json:"requests"`
	Completed          uint64 `json:"completed"`
	Succeeded          uint64 `json:"succeeded"`
	Failed             uint64 `json:"failed"`
	OutcomeUnknown     uint64 `json:"outcome_unknown"`
	Cancelled          uint64 `json:"cancelled"`
	Rejected           uint64 `json:"rejected"`
	Generations        uint64 `json:"generations"`
	UsageReported      uint64 `json:"usage_reported"`
	UsageMissing       uint64 `json:"usage_missing"`
	InputTokens        uint64 `json:"input_tokens"`
	FreshInputTokens   uint64 `json:"fresh_input_tokens"`
	CacheReadTokens    uint64 `json:"cache_read_tokens"`
	CacheWriteTokens   uint64 `json:"cache_write_tokens"`
	OutputTokens       uint64 `json:"output_tokens"`
	ReasoningTokens    uint64 `json:"reasoning_tokens"`
	TotalTokens        uint64 `json:"total_tokens"`
	RequestBytes       uint64 `json:"request_bytes"`
	ResponseBytes      uint64 `json:"response_bytes"`
	StreamErrors       uint64 `json:"stream_errors"`
	StreamIncomplete   uint64 `json:"stream_incomplete"`
	TerminalUnobserved uint64 `json:"terminal_unobserved"`
	LastStatus         int    `json:"last_status"`
	LastModel          string `json:"last_model"`
	LastSourceModel    string `json:"last_source_model,omitempty"`
}

// Statistics are in-memory counters for this daemon run. Usage is reported by
// the provider; missing or unobservable usage is never estimated as zero.
type Statistics struct {
	Since                   time.Time                     `json:"since"`
	Requests                uint64                        `json:"requests"`
	Completed               uint64                        `json:"completed"`
	Succeeded               uint64                        `json:"succeeded"`
	Failed                  uint64                        `json:"failed"`
	OutcomeUnknown          uint64                        `json:"outcome_unknown"`
	Cancelled               uint64                        `json:"cancelled"`
	Rejected                uint64                        `json:"rejected"`
	ChatRequests            uint64                        `json:"chat_requests"`
	UsageReported           uint64                        `json:"usage_reported"`
	UsageMissing            uint64                        `json:"usage_missing"`
	PromptTokens            uint64                        `json:"prompt_tokens"`
	CompletionTokens        uint64                        `json:"completion_tokens"`
	TotalTokens             uint64                        `json:"total_tokens"`
	CachedTokens            uint64                        `json:"cached_tokens"`
	RequestBytes            uint64                        `json:"request_bytes"`
	ResponseBytes           uint64                        `json:"response_bytes"`
	AverageDurationMS       float64                       `json:"average_duration_ms"`
	AverageFirstByteMS      float64                       `json:"average_first_byte_ms"`
	RecentRequests          uint64                        `json:"requests_last_60s"`
	LastStatus              int                           `json:"last_status"`
	LastModel               string                        `json:"last_model"`
	LastSourceModel         string                        `json:"last_source_model,omitempty"`
	Active                  int32                         `json:"active"`
	Paused                  bool                          `json:"paused"`
	Protocols               map[string]ProtocolStatistics `json:"protocols"`
	TokensPerSecond         float64                       `json:"tokens_per_second"`
	RateWindowSeconds       float64                       `json:"rate_window_seconds"`
	RateAvailable           bool                          `json:"rate_available"`
	RateBasis               string                        `json:"rate_basis"`
	InFlightUsageRequests   uint64                        `json:"in_flight_usage_requests"`
	PendingUsageRequests    uint64                        `json:"pending_usage_requests"`
	InFlightInputTokens     uint64                        `json:"in_flight_input_tokens"`
	InFlightOutputTokens    uint64                        `json:"in_flight_output_tokens"`
	InFlightTotalTokens     uint64                        `json:"in_flight_total_tokens"`
	ObservedTotalTokens     uint64                        `json:"observed_total_tokens"`
	OutputTokensPerSecond   float64                       `json:"output_tokens_per_second"`
	OutputRateBasis         string                        `json:"output_rate_basis"`
	OutputRateEstimated     bool                          `json:"output_rate_estimated"`
	OutputRatePartial       bool                          `json:"output_rate_partial"`
	OutputRateWindowSeconds float64                       `json:"output_rate_window_seconds"`
	PersistenceEnabled      bool                          `json:"persistence_enabled"`
	PersistenceLoaded       bool                          `json:"persistence_loaded"`
	PersistenceError        string                        `json:"persistence_error,omitempty"`
	PersistenceLastSavedAt  time.Time                     `json:"persistence_last_saved_at,omitempty"`
	Timezone                string                        `json:"timezone"`
}

// UsageBucket is a UTC time-series sample. Requests are attributed to admission
// time; provider usage, missing usage, latency, and stream errors are settled
// at completion time. A narrow query can therefore contain a settled request
// without its admission count. Token values are provider-reported; requests
// with no usage are counted separately and never treated as zero.
type UsageBucket struct {
	Start          time.Time `json:"start"`
	Requests       uint64    `json:"requests"`
	Completed      uint64    `json:"completed"`
	Succeeded      uint64    `json:"succeeded"`
	Failed         uint64    `json:"failed"`
	OutcomeUnknown uint64    `json:"outcome_unknown"`
	Cancelled      uint64    `json:"cancelled"`
	Rejected       uint64    `json:"rejected"`
	InputTokens    uint64    `json:"input_tokens"`
	CacheRead      uint64    `json:"cache_read_tokens"`
	CacheWrite     uint64    `json:"cache_write_tokens"`
	OutputTokens   uint64    `json:"output_tokens"`
	Reasoning      uint64    `json:"reasoning_tokens"`
	TotalTokens    uint64    `json:"total_tokens"`
	UsageMissing   uint64    `json:"usage_missing"`
	StreamErrors   uint64    `json:"stream_errors"`
	LatencySumMS   float64   `json:"latency_sum_ms"`
	LatencyCount   uint64    `json:"latency_count"`
}

// UsagePeriod is returned by the metrics API when a period and granularity are
// selected. Requested bounds and resolution-rounded effective UTC bounds are
// both returned so minute history never implies sub-minute precision.
type UsagePeriod struct {
	Period                  string        `json:"period"`
	Bucket                  string        `json:"bucket"`
	RequestedStart          time.Time     `json:"requested_start"`
	RequestedEnd            time.Time     `json:"requested_end"`
	Start                   time.Time     `json:"start"`
	End                     time.Time     `json:"end"`
	ResolutionSeconds       int64         `json:"resolution_seconds"`
	WindowSemantics         string        `json:"window_semantics"`
	Buckets                 []UsageBucket `json:"buckets"`
	Requests                uint64        `json:"requests"`
	Completed               uint64        `json:"completed"`
	Succeeded               uint64        `json:"succeeded"`
	Failed                  uint64        `json:"failed"`
	OutcomeUnknown          uint64        `json:"outcome_unknown"`
	Cancelled               uint64        `json:"cancelled"`
	Rejected                uint64        `json:"rejected"`
	InputTokens             uint64        `json:"input_tokens"`
	CacheRead               uint64        `json:"cache_read_tokens"`
	CacheWrite              uint64        `json:"cache_write_tokens"`
	OutputTokens            uint64        `json:"output_tokens"`
	Reasoning               uint64        `json:"reasoning_tokens"`
	TotalTokens             uint64        `json:"total_tokens"`
	UsageMissing            uint64        `json:"usage_missing"`
	StreamErrors            uint64        `json:"stream_errors"`
	LatencySumMS            float64       `json:"latency_sum_ms"`
	LatencyCount            uint64        `json:"latency_count"`
	TokensPerSecond         float64       `json:"tokens_per_second"`
	RateWindowSeconds       float64       `json:"rate_window_seconds"`
	RateAvailable           bool          `json:"rate_available"`
	RateBasis               string        `json:"rate_basis"`
	OutputRateWindowSeconds float64       `json:"output_rate_window_seconds"`
	CoverageStart           time.Time     `json:"coverage_start"`
	CoverageEnd             time.Time     `json:"coverage_end"`
	CoverageAvailable       bool          `json:"coverage_available"`
	RetentionStart          time.Time     `json:"retention_start"`
	RetentionSeconds        int64         `json:"retention_seconds"`
	Persistent              bool          `json:"persistent"`
	Timezone                string        `json:"timezone"`
}

// FormatTokenCount is presentation-only. API responses retain raw counters.
func FormatTokenCount(value uint64) string {
	if value >= 1_000_000_000 {
		return strconv.FormatFloat(float64(value)/1_000_000_000, 'g', 3, 64) + "B"
	}
	if value >= 1_000_000 {
		return strconv.FormatFloat(float64(value)/1_000_000, 'g', 3, 64) + "M"
	}
	return strconv.FormatUint(value, 10)
}

type UsageQuery struct {
	Period   string
	Bucket   string
	Start    time.Time
	End      time.Time
	Location *time.Location
	Timezone string
}

// ParseUsageQuery validates management API period and granularity parameters.
// The supplied now is used for deterministic tests and server-side clipping.
func ParseUsageQuery(values url.Values, now time.Time) (UsageQuery, error) {
	return ParseUsageQueryWithLocation(values, now, nil)
}

// ParseUsageQueryWithLocation applies natural-day/month boundaries in the
// supplied IANA location while retaining UTC storage and response bounds.
func ParseUsageQueryWithLocation(values url.Values, now time.Time, defaultLocation *time.Location) (UsageQuery, error) {
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	period := values.Get("period")
	if period == "" {
		period = "live"
	}
	bucket := values.Get("bucket")
	if bucket == "" {
		bucket = "minute"
	}
	if bucket != "minute" && bucket != "hour" && bucket != "day" {
		return UsageQuery{}, errors.New("bucket must be minute, hour or day")
	}
	loc := defaultLocation
	tz := strings.TrimSpace(values.Get("timezone"))
	if tz == "" {
		tz = strings.TrimSpace(values.Get("tz"))
	}
	if tz != "" {
		var err error
		loc, err = time.LoadLocation(tz)
		if err != nil {
			return UsageQuery{}, errors.New("timezone must be a valid IANA name")
		}
	} else if loc == nil {
		loc = time.UTC
	}
	q := UsageQuery{Period: period, Bucket: bucket, End: now, Location: loc, Timezone: loc.String()}
	switch period {
	case "live":
		q.Start = now.Add(-60 * time.Second)
	case "today":
		localNow := now.In(loc)
		q.Start = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc).UTC()
	case "24h":
		q.Start = now.Add(-24 * time.Hour)
	case "7d":
		q.Start = now.Add(-7 * 24 * time.Hour)
	case "month":
		localNow := now.In(loc)
		q.Start = time.Date(localNow.Year(), localNow.Month(), 1, 0, 0, 0, 0, loc).UTC()
	case "custom":
		var err error
		if q.Start, err = time.Parse(time.RFC3339, values.Get("start")); err != nil {
			return UsageQuery{}, errors.New("custom start must be RFC3339")
		}
		if q.End, err = time.Parse(time.RFC3339, values.Get("end")); err != nil {
			return UsageQuery{}, errors.New("custom end must be RFC3339")
		}
		q.Start, q.End = q.Start.UTC(), q.End.UTC()
	default:
		return UsageQuery{}, errors.New("period must be live, today, 24h, 7d, month or custom")
	}
	if !q.End.After(q.Start) && !(period == "today" || period == "month") {
		return UsageQuery{}, errors.New("usage period end must be after start")
	}
	if q.Start.After(now) {
		return UsageQuery{}, errors.New("custom usage period is in the future")
	}
	if q.End.After(now) {
		q.End = now
	}
	if !q.End.After(q.Start) && !(period == "today" || period == "month") {
		return UsageQuery{}, errors.New("usage period end must be after start")
	}
	if q.Period == "custom" && (q.End.Sub(q.Start) > 31*24*time.Hour || q.Start.Before(now.Add(-31*24*time.Hour))) {
		return UsageQuery{}, errors.New("custom usage period exceeds 31 day retention")
	}
	if q.Period != "custom" && q.Start.Before(now.Add(-32*24*time.Hour)) {
		return UsageQuery{}, errors.New("usage period exceeds 31 day retention")
	}
	return q, nil
}

type statistics struct {
	mu                  sync.Mutex
	value               Statistics
	duration, firstByte time.Duration
	firstByteCount      uint64
	buckets             [60]recentBucket
	usage               [32 * 24 * 60]usageBucket
	rateSeen            bool
	outputProviderSeen  bool
	outputEstimateSeen  bool
	outputEstimate      [60]recentOutputBucket
	now                 func() time.Time
	inflight            map[*observation]struct{}
	persistence         *statisticsPersistence
}

type recentBucket struct {
	second int64
	UsageBucket
}

type recentOutputBucket struct {
	second   int64
	provider uint64
	estimate uint64
}

type usageBucket struct {
	minute int64
	UsageBucket
}

func usageIndex(minute int64) int {
	n := minute % int64(32*24*60)
	if n < 0 {
		n += int64(32 * 24 * 60)
	}
	return int(n)
}

func (s *statistics) clockNow() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

const (
	usageRetention = 32 * 24 * time.Hour
	rateBasis      = "provider_reported_settlement"
)

// TokenRate reports tokens per actual observed second, capped at the live
// window. Callers must supply a numerator collected over that same window.
// The variadic form keeps compatibility with the former (first, last, now)
// helper; the last timestamp is the clock and the first is coverage start.
func TokenRate(total uint64, times ...time.Time) float64 {
	if len(times) < 2 {
		return 0
	}
	coverageStart, now := times[0], times[len(times)-1]
	seconds := liveWindowSeconds(coverageStart, now)
	if seconds == 0 {
		return 0
	}
	return float64(total) / seconds
}

func liveWindowSeconds(coverageStart, now time.Time) float64 {
	if coverageStart.IsZero() || !now.After(coverageStart) {
		return 0
	}
	seconds := now.Sub(coverageStart).Seconds()
	if seconds > 60 {
		seconds = 60
	}
	if seconds < 1 {
		seconds = 1
	}
	return seconds
}

type observation struct {
	start                                             time.Time
	protocol                                          Protocol
	generation, sse                                   bool
	upstreamAttempted                                 bool
	terminalSeen, terminalFailure, terminalIncomplete bool
	terminalUsageOnly                                 bool
	finishing                                         bool
	terminalOffset                                    uint64
	streamError                                       bool
	readCancelled                                     bool
	handlerFailure                                    bool
	status                                            int
	firstByte                                         time.Duration
	firstOutput                                       time.Duration
	requestBytes                                      atomic.Uint64
	responseBytes                                     uint64
	rejected                                          bool
	model                                             string
	publicModel                                       string
	responseModel                                     string
	errorCode                                         string
	usage                                             *usage
	metrics                                           *statistics
	liveUsage                                         usage
	latestUsage                                       usage
	liveUsageKnown, latestUsageKnown                  bool
	outputEstimate                                    uint64
	estimateRemainder                                 float64
	estimateSeconds                                   map[int64]uint64
	toolCalls                                         atomic.Int32
}

type usage struct {
	Input, FreshInput, CacheRead, CacheWrite, Output, Reasoning, Total uint64
	hasInput, hasOutput                                                bool
}

func (o *observation) markFirstOutput() {
	if o == nil || o.firstOutput > 0 || o.metrics == nil {
		return
	}
	d := o.metrics.clockNow().Sub(o.start)
	if d <= 0 {
		d = time.Microsecond
	}
	o.firstOutput = d
}

func (o *observation) setUsage(u usage) {
	if o == nil {
		return
	}
	if o.metrics != nil {
		o.metrics.mu.Lock()
		defer o.metrics.mu.Unlock()
	}
	copyU := u
	o.usage = &copyU
	o.latestUsage = u
	o.latestUsageKnown = true
}

func protocolMap() map[string]ProtocolStatistics {
	return map[string]ProtocolStatistics{"chat": {}, "responses": {}, "anthropic": {}}
}

func (s *statistics) begin(protocol Protocol, generation bool) *observation {
	now := s.clockNow()
	s.mu.Lock()
	if s.value.Since.IsZero() {
		s.value.Since = now
	}
	if s.value.Protocols == nil {
		s.value.Protocols = protocolMap()
	}
	s.value.Requests++
	p := s.value.Protocols[string(protocol)]
	p.Requests++
	s.value.Protocols[string(protocol)] = p
	if protocol == ProtocolChat && generation {
		s.value.ChatRequests++
	}
	b := &s.buckets[now.Unix()%60]
	if b.second != now.Unix() {
		*b = recentBucket{second: now.Unix(), UsageBucket: UsageBucket{Start: now}}
	}
	b.Requests++
	ub := &s.usage[usageIndex(now.Unix()/60)]
	if ub.minute != now.Unix()/60 {
		minute := now.Unix() / 60
		*ub = usageBucket{minute: minute, UsageBucket: UsageBucket{Start: time.Unix(minute*60, 0).UTC()}}
	}
	ub.Requests++
	s.markPersistenceDirty()
	s.mu.Unlock()
	return &observation{start: now, protocol: protocol, generation: generation, metrics: s}
}

func (s *statistics) attempt(o *observation) {
	if !o.generation || o.upstreamAttempted {
		return
	}
	s.mu.Lock()
	if s.value.Protocols == nil {
		s.value.Protocols = protocolMap()
	}
	p := s.value.Protocols[string(o.protocol)]
	p.Generations++
	s.value.Protocols[string(o.protocol)] = p
	o.upstreamAttempted = true
	if s.inflight == nil {
		s.inflight = make(map[*observation]struct{})
	}
	s.inflight[o] = struct{}{}
	s.mu.Unlock()
}

// observe records a provider-reported cumulative snapshot while a generation
// is still streaming. The usage value is copied before it is retained so the
// parser can continue mutating its bounded partial object safely.
func (s *statistics) observe(o *observation, reported usage) {
	if o == nil || !o.generation || !o.upstreamAttempted {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight == nil {
		return
	}
	if _, ok := s.inflight[o]; !ok {
		return
	}
	if !o.latestUsageKnown {
		o.latestUsage = reported
		o.latestUsageKnown = true
	} else {
		o.latestUsage = maxUsage(o.latestUsage, reported)
	}
	if !o.liveUsageKnown {
		o.liveUsage = o.latestUsage
		o.liveUsageKnown = true
		s.rateSeen = true
		// The first cumulative snapshot is still exact consumption. Keep it in
		// the settled-total ring, while withholding it from live output speed.
		now := s.clockNow()
		rb := &s.buckets[now.Unix()%60]
		if rb.second != now.Unix() {
			*rb = recentBucket{second: now.Unix(), UsageBucket: UsageBucket{Start: now}}
		}
		addUsage(&rb.UsageBucket, &o.liveUsage)
		if o.outputEstimate > 0 && !o.terminalUsageOnly {
			for second, amount := range o.estimateSeconds {
				eb := &s.outputEstimate[second%60]
				if eb.second == second {
					if eb.estimate >= amount {
						eb.estimate -= amount
					} else {
						eb.estimate = 0
					}
				}
			}
			o.outputEstimate = 0
			o.estimateSeconds = nil
		}
		return
	}
	delta := usageDelta(o.liveUsage, o.latestUsage)
	o.liveUsage = maxUsage(o.liveUsage, o.latestUsage)
	s.rateSeen = true
	if reported.hasOutput && !o.terminalUsageOnly {
		now := s.clockNow()
		b := &s.outputEstimate[now.Unix()%60]
		if b.second != now.Unix() {
			*b = recentOutputBucket{second: now.Unix()}
		}
		b.provider += delta.Output
		s.outputProviderSeen = s.outputProviderSeen || delta.Output > 0
		if o.outputEstimate > 0 && !o.terminalUsageOnly {
			for second, amount := range o.estimateSeconds {
				eb := &s.outputEstimate[second%60]
				if eb.second == second {
					if eb.estimate >= amount {
						eb.estimate -= amount
					} else {
						eb.estimate = 0
					}
				}
			}
			o.outputEstimate = 0
			o.estimateSeconds = nil
		}
	}
	if delta.Total == 0 && delta.Input == 0 && delta.Output == 0 && delta.CacheRead == 0 && delta.CacheWrite == 0 && delta.Reasoning == 0 {
		return
	}
	now := s.clockNow()
	rb := &s.buckets[now.Unix()%60]
	if rb.second != now.Unix() {
		*rb = recentBucket{second: now.Unix(), UsageBucket: UsageBucket{Start: now}}
	}
	addUsage(&rb.UsageBucket, &delta)
}

// observeEstimated records an output-only estimate for the current stream.
// Estimates stay in the short live ring and are never settled into totals.
func (s *statistics) observeEstimated(o *observation, tokens uint64) {
	if o == nil || !o.generation || tokens == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight == nil {
		return
	}
	if _, ok := s.inflight[o]; !ok {
		return
	}
	now := s.clockNow()
	b := &s.outputEstimate[now.Unix()%60]
	if b.second != now.Unix() {
		*b = recentOutputBucket{second: now.Unix()}
	}
	b.estimate += tokens
	o.outputEstimate += tokens
	if o.estimateSeconds == nil {
		o.estimateSeconds = make(map[int64]uint64)
	}
	o.estimateSeconds[now.Unix()] += tokens
	for second := range o.estimateSeconds {
		if second <= now.Add(-60*time.Second).Unix() {
			delete(o.estimateSeconds, second)
		}
	}
	s.outputEstimateSeen = true
}

func estimateTextTokens(text string) float64 {
	var cjk uint64
	var otherBytes uint64
	for _, r := range text {
		if r >= 0x2e80 && r <= 0x9fff || r >= 0xac00 && r <= 0xd7af || r >= 0x3040 && r <= 0x30ff {
			cjk++
		} else {
			otherBytes += uint64(len(string(r)))
		}
	}
	// For non-CJK text, UTF-8 bytes/4 is a conservative bounded heuristic.
	return float64(cjk) + float64(otherBytes)/4
}

func estimateRawOutput(root map[string]json.RawMessage, protocol Protocol, eventType string) float64 {
	var texts []string
	add := func(raw json.RawMessage) {
		var s string
		if json.Unmarshal(raw, &s) == nil && s != "" {
			texts = append(texts, s)
		}
	}
	if protocol == ProtocolChat {
		var choices []map[string]json.RawMessage
		if json.Unmarshal(root["choices"], &choices) == nil {
			for _, c := range choices {
				d := rawObject(c, "delta")
				if d == nil {
					continue
				}
				add(d["content"])
				add(d["reasoning_content"])
				if calls, ok := d["tool_calls"]; ok {
					var arr []map[string]json.RawMessage
					if json.Unmarshal(calls, &arr) == nil {
						for _, call := range arr {
							if fn := rawObject(call, "function"); fn != nil {
								add(fn["arguments"])
							}
						}
					}
				}
			}
		}
	} else if protocol == ProtocolResponses {
		if eventType == "response.output_text.delta" || eventType == "response.reasoning_summary_text.delta" || eventType == "response.reasoning_text.delta" || eventType == "response.function_call_arguments.delta" {
			add(root["delta"])
		}
	} else if protocol == ProtocolAnthropic {
		if eventType == "content_block_delta" {
			if d := rawObject(root, "delta"); d != nil {
				add(d["text"])
				add(d["thinking"])
				add(d["partial_json"])
			}
		}
	}
	var n float64
	for _, text := range texts {
		n += estimateTextTokens(text)
	}
	return n
}

func maxUsage(a, b usage) usage {
	if b.Input > a.Input {
		a.Input = b.Input
	}
	if b.FreshInput > a.FreshInput {
		a.FreshInput = b.FreshInput
	}
	if b.CacheRead > a.CacheRead {
		a.CacheRead = b.CacheRead
	}
	if b.CacheWrite > a.CacheWrite {
		a.CacheWrite = b.CacheWrite
	}
	if b.Output > a.Output {
		a.Output = b.Output
	}
	if b.Reasoning > a.Reasoning {
		a.Reasoning = b.Reasoning
	}
	if b.Total > a.Total {
		a.Total = b.Total
	}
	a.hasInput = a.hasInput || b.hasInput
	a.hasOutput = a.hasOutput || b.hasOutput
	return a
}

func usageDelta(previous, current usage) usage {
	delta := usage{}
	if current.Input > previous.Input {
		delta.Input = current.Input - previous.Input
	}
	if current.FreshInput > previous.FreshInput {
		delta.FreshInput = current.FreshInput - previous.FreshInput
	}
	if current.CacheRead > previous.CacheRead {
		delta.CacheRead = current.CacheRead - previous.CacheRead
	}
	if current.CacheWrite > previous.CacheWrite {
		delta.CacheWrite = current.CacheWrite - previous.CacheWrite
	}
	if current.Output > previous.Output {
		delta.Output = current.Output - previous.Output
	}
	if current.Reasoning > previous.Reasoning {
		delta.Reasoning = current.Reasoning - previous.Reasoning
	}
	if current.Total > previous.Total {
		delta.Total = current.Total - previous.Total
	}
	return delta
}

func (s *statistics) finish(o *observation, cancelled bool) {
	success, unobserved := o.outcome(cancelled)
	settledAt := s.clockNow()
	duration := settledAt.Sub(o.start)
	if duration < 0 {
		duration = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := &s.value
	if s.inflight != nil {
		delete(s.inflight, o)
	}
	if v.Protocols == nil {
		v.Protocols = protocolMap()
	}
	v.Completed++
	if success {
		v.Succeeded++
	} else if unobserved {
		v.OutcomeUnknown++
	} else {
		v.Failed++
	}
	if cancelled {
		v.Cancelled++
	}
	if o.rejected {
		v.Rejected++
	}
	v.RequestBytes += o.requestBytes.Load()
	v.ResponseBytes += o.responseBytes
	v.LastStatus = o.status
	if o.publicModel != "" {
		v.LastModel = o.publicModel
	} else if o.model != "" {
		v.LastModel = o.model
	}
	if o.model != "" {
		v.LastSourceModel = o.model
	}
	s.duration += duration
	if o.firstByte > 0 {
		s.firstByte += o.firstByte
		s.firstByteCount++
	}
	p := v.Protocols[string(o.protocol)]
	p.Completed++
	if success {
		p.Succeeded++
	} else if unobserved {
		p.OutcomeUnknown++
	} else {
		p.Failed++
	}
	if cancelled {
		p.Cancelled++
	}
	if o.rejected {
		p.Rejected++
	}
	if (o.streamError && !cancelled) || o.terminalFailure {
		p.StreamErrors++
	}
	if o.terminalIncomplete {
		p.StreamIncomplete++
	}
	if unobserved {
		p.TerminalUnobserved++
	}
	p.RequestBytes += o.requestBytes.Load()
	p.ResponseBytes += o.responseBytes
	p.LastStatus = o.status
	if o.publicModel != "" {
		p.LastModel = o.publicModel
	} else if o.model != "" {
		p.LastModel = o.model
	}
	if o.model != "" {
		p.LastSourceModel = o.model
	}
	minute := settledAt.Unix() / 60
	ub := &s.usage[usageIndex(minute)]
	if ub.minute != minute {
		*ub = usageBucket{minute: minute, UsageBucket: UsageBucket{Start: time.Unix(minute*60, 0).UTC()}}
	}
	rb := &s.buckets[settledAt.Unix()%60]
	if rb.second != settledAt.Unix() {
		*rb = recentBucket{second: settledAt.Unix(), UsageBucket: UsageBucket{Start: settledAt}}
	}
	if o.generation && o.upstreamAttempted {
		settledUsage := o.usage
		if o.latestUsageKnown && o.latestUsage.hasInput && o.latestUsage.hasOutput {
			final := o.latestUsage
			settledUsage = &final
		}
		if settledUsage == nil {
			v.UsageMissing++
			p.UsageMissing++
			ub.UsageMissing++
			rb.UsageMissing++
		} else {
			v.UsageReported++
			p.UsageReported++
			s.rateSeen = true
			v.PromptTokens += settledUsage.Input
			v.CompletionTokens += settledUsage.Output
			v.TotalTokens += settledUsage.Total
			v.CachedTokens += settledUsage.CacheRead
			p.InputTokens += settledUsage.Input
			p.FreshInputTokens += settledUsage.FreshInput
			p.CacheReadTokens += settledUsage.CacheRead
			p.CacheWriteTokens += settledUsage.CacheWrite
			p.OutputTokens += settledUsage.Output
			p.ReasoningTokens += settledUsage.Reasoning
			p.TotalTokens += settledUsage.Total
			addUsage(&ub.UsageBucket, settledUsage)
			// Usage observed during streaming is already in the live ring. Add
			// only a final snapshot delta so completion cannot double-count it.
			settlementDelta := usageDelta(o.liveUsage, *settledUsage)
			addUsage(&rb.UsageBucket, &settlementDelta)
		}
	}
	latencyMS := float64(duration) / float64(time.Millisecond)
	ub.LatencySumMS += latencyMS
	ub.LatencyCount++
	rb.LatencySumMS += latencyMS
	rb.LatencyCount++
	if (o.streamError && !cancelled) || o.terminalFailure {
		ub.StreamErrors++
		rb.StreamErrors++
	}
	ub.Completed++
	rb.Completed++
	if success {
		ub.Succeeded++
		rb.Succeeded++
	} else if unobserved {
		ub.OutcomeUnknown++
		rb.OutcomeUnknown++
	} else {
		ub.Failed++
		rb.Failed++
	}
	if cancelled {
		ub.Cancelled++
		rb.Cancelled++
	}
	if o.rejected {
		ub.Rejected++
		rb.Rejected++
	}
	v.Protocols[string(o.protocol)] = p
	s.markPersistenceDirty()
}

func addUsage(bucket *UsageBucket, u *usage) {
	bucket.InputTokens += u.Input
	bucket.CacheRead += u.CacheRead
	bucket.CacheWrite += u.CacheWrite
	bucket.OutputTokens += u.Output
	bucket.Reasoning += u.Reasoning
	bucket.TotalTokens += u.Total
}

func (o *observation) outcome(cancelled bool) (success, unobserved bool) {
	httpSuccess := o.status >= 200 && o.status < 400
	// A generation redirect confirms only the HTTP exchange, not a successful
	// generation. Its body is passed through without terminal observation or
	// following the redirect; explicit failure/cancellation still takes priority.
	generationRedirect := o.generation && o.status >= 300 && o.status < 400
	missingTerminal := (o.sse || o.protocol == ProtocolResponses) && !o.terminalSeen
	unobserved = httpSuccess && o.generation && (generationRedirect || missingTerminal) && !cancelled && !o.streamError && !o.handlerFailure && !o.terminalFailure && !o.terminalIncomplete
	success = httpSuccess && !cancelled && !o.streamError && !o.handlerFailure && !o.terminalFailure && !o.terminalIncomplete && !unobserved
	return success, unobserved
}

func (g *Gateway) Statistics() Statistics {
	s := &g.metrics
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clockNow()
	v := s.value
	if v.Protocols == nil {
		v.Protocols = protocolMap()
	} else {
		clone := protocolMap()
		for name, stats := range v.Protocols {
			clone[name] = stats
		}
		v.Protocols = clone
	}
	if v.Completed > 0 {
		v.AverageDurationMS = float64(s.duration) / float64(time.Millisecond) / float64(v.Completed)
	}
	if s.firstByteCount > 0 {
		v.AverageFirstByteMS = float64(s.firstByte) / float64(time.Millisecond) / float64(s.firstByteCount)
	}
	v.OutputRateWindowSeconds = 5
	recent := s.recentUsage(now.Add(-60*time.Second), now)
	v.RecentRequests = recent.Requests
	v.RateAvailable = s.rateSeen
	v.RateBasis = rateBasis
	v.RateWindowSeconds = liveWindowSeconds(v.Since, now)
	if v.RateAvailable {
		v.TokensPerSecond = TokenRate(recent.TotalTokens, v.Since, now)
	}
	v.OutputRateBasis = "unavailable"
	var provider, estimated uint64
	for _, b := range s.outputEstimate {
		at := time.Unix(b.second, 0).UTC()
		if b.second != 0 && at.After(now.Add(-5*time.Second)) && !at.After(now) {
			provider += b.provider
			estimated += b.estimate
		}
	}
	unknownActive := false
	for o := range s.inflight {
		if o.generation && !o.latestUsageKnown && o.outputEstimate == 0 {
			unknownActive = true
			break
		}
	}
	if unknownActive && provider+estimated == 0 {
		v.OutputRateBasis = "unavailable"
	} else if provider > 0 {
		v.OutputTokensPerSecond = TokenRate(provider+estimated, now.Add(-5*time.Second), now)
		v.OutputRateBasis = "provider_usage"
		if estimated > 0 {
			v.OutputRateBasis = "text_estimate"
			v.OutputRateEstimated = true
		}
	} else if estimated > 0 {
		v.OutputTokensPerSecond = TokenRate(estimated, now.Add(-5*time.Second), now)
		v.OutputRateBasis = "text_estimate"
		v.OutputRateEstimated = true
	} else if s.outputProviderSeen {
		v.OutputRateBasis = "provider_usage"
	} else if s.outputEstimateSeen {
		v.OutputRateBasis = "text_estimate"
		v.OutputRateEstimated = true
	}
	if unknownActive && provider+estimated > 0 {
		v.OutputRatePartial = true
	}
	for o := range s.inflight {
		if !o.latestUsageKnown {
			v.PendingUsageRequests++
			continue
		}
		v.InFlightUsageRequests++
		v.InFlightInputTokens += o.latestUsage.Input
		v.InFlightOutputTokens += o.latestUsage.Output
		v.InFlightTotalTokens += o.latestUsage.Total
	}
	v.ObservedTotalTokens = v.TotalTokens + v.InFlightTotalTokens
	v.Active, v.Paused = g.Active(), g.UserPaused()
	if s.persistence != nil {
		v.PersistenceEnabled = true
		s.persistence.mu.Lock()
		v.PersistenceLoaded = s.persistence.loaded
		v.PersistenceError = s.persistence.lastError
		v.PersistenceLastSavedAt = s.persistence.lastSaved
		s.persistence.mu.Unlock()
	}
	return v
}

func outputRateFromUsage(recent UsageBucket, since, now time.Time) float64 {
	return TokenRate(recent.OutputTokens, since, now)
}

func (s *statistics) recentUsage(start, end time.Time) UsageBucket {
	result, _ := s.recentUsageWindow(start, end)
	return result
}

func (s *statistics) recentUsageWindow(start, end time.Time) (UsageBucket, time.Time) {
	var result UsageBucket
	var first time.Time
	for _, b := range s.buckets {
		at := time.Unix(b.second, 0).UTC()
		if b.second == 0 || !at.After(start) || at.After(end) {
			continue
		}
		if first.IsZero() || at.Before(first) {
			first = at
		}
		mergeUsageBucket(&result, b.UsageBucket)
	}
	return result, first
}

func mergeUsageBucket(dst *UsageBucket, src UsageBucket) {
	dst.Requests += src.Requests
	dst.Completed += src.Completed
	dst.Succeeded += src.Succeeded
	dst.Failed += src.Failed
	dst.OutcomeUnknown += src.OutcomeUnknown
	dst.Cancelled += src.Cancelled
	dst.Rejected += src.Rejected
	dst.InputTokens += src.InputTokens
	dst.CacheRead += src.CacheRead
	dst.CacheWrite += src.CacheWrite
	dst.OutputTokens += src.OutputTokens
	dst.Reasoning += src.Reasoning
	dst.TotalTokens += src.TotalTokens
	dst.UsageMissing += src.UsageMissing
	dst.StreamErrors += src.StreamErrors
	dst.LatencySumMS += src.LatencySumMS
	dst.LatencyCount += src.LatencyCount
}

// Usage returns bounded, server-time-clipped usage buckets. It is deliberately
// separate from Statistics so the legacy cumulative counters remain stable.
func (g *Gateway) Usage(q UsageQuery) UsagePeriod {
	s := &g.metrics
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clockNow()
	resolution := time.Minute
	if q.Period == "live" {
		resolution = time.Second
	}
	result := UsagePeriod{
		Period: q.Period, Bucket: q.Bucket, RequestedStart: q.Start.UTC(), RequestedEnd: q.End.UTC(),
		Start: q.Start.UTC().Truncate(resolution), End: ceilTime(q.End.UTC(), resolution), ResolutionSeconds: int64(resolution / time.Second),
		WindowSemantics: "[start,end)",
		Buckets:         []UsageBucket{}, RateAvailable: s.rateSeen, RateBasis: rateBasis,
		RateWindowSeconds: liveWindowSeconds(s.value.Since, now), RetentionSeconds: int64(usageRetention / time.Second),
		Persistent: s.persistence != nil && !s.persistence.blocked,
		Timezone:   q.Timezone,
	}
	result.OutputRateWindowSeconds = 5
	if !s.value.Since.IsZero() {
		result.RetentionStart = now.Add(-usageRetention)
		if result.RetentionStart.Before(s.value.Since) {
			result.RetentionStart = s.value.Since
		}
		coverageStart := result.RetentionStart
		if coverageStart.Before(result.Start) {
			coverageStart = result.Start
		}
		coverageEnd := result.End
		if coverageEnd.After(now) {
			coverageEnd = now
		}
		if coverageEnd.After(coverageStart) {
			result.CoverageStart = coverageStart
			result.CoverageEnd = coverageEnd
			result.CoverageAvailable = true
		}
	}
	recent := s.recentUsage(now.Add(-60*time.Second), now)
	result.RateWindowSeconds = liveWindowSeconds(s.value.Since, now)
	if result.RateAvailable {
		result.TokensPerSecond = TokenRate(recent.TotalTokens, s.value.Since, now)
	}
	step := time.Minute
	if q.Bucket == "hour" {
		step = time.Hour
	} else if q.Bucket == "day" {
		step = 24 * time.Hour
	}
	groups := make(map[int64]*UsageBucket)
	if q.Period == "live" {
		result.WindowSemantics = "(start,end]"
		for _, raw := range s.buckets {
			at := time.Unix(raw.second, 0).UTC()
			if raw.second == 0 || !at.After(result.Start) || at.After(result.End) {
				continue
			}
			addGroupedBucket(groups, at, step, raw.UsageBucket, q.Location)
		}
	} else {
		for _, raw := range s.usage {
			at := time.Unix(raw.minute*60, 0).UTC()
			if raw.minute == 0 || at.Before(result.Start) || !at.Before(result.End) {
				continue
			}
			addGroupedBucket(groups, at, step, raw.UsageBucket, q.Location)
		}
	}
	if !result.CoverageStart.IsZero() && result.CoverageEnd.After(result.CoverageStart) {
		at := ceilTime(result.CoverageStart, step)
		if step == 24*time.Hour {
			at = groupedBucketStart(result.CoverageStart, step, q.Location)
		}
		for at.Before(result.CoverageEnd) {
			stamp := groupedBucketStart(at, step, q.Location).Unix()
			if groups[stamp] == nil {
				groups[stamp] = &UsageBucket{Start: time.Unix(stamp, 0).UTC()}
			}
			if step == 24*time.Hour && q.Location != nil {
				local := at.In(q.Location).AddDate(0, 0, 1)
				at = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, q.Location).UTC()
			} else {
				at = at.Add(step)
			}
		}
	}
	keys := make([]int64, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, k := range keys {
		b := *groups[k]
		result.Buckets = append(result.Buckets, b)
		result.Requests += b.Requests
		result.Completed += b.Completed
		result.Succeeded += b.Succeeded
		result.Failed += b.Failed
		result.OutcomeUnknown += b.OutcomeUnknown
		result.Cancelled += b.Cancelled
		result.Rejected += b.Rejected
		result.InputTokens += b.InputTokens
		result.CacheRead += b.CacheRead
		result.CacheWrite += b.CacheWrite
		result.OutputTokens += b.OutputTokens
		result.Reasoning += b.Reasoning
		result.TotalTokens += b.TotalTokens
		result.UsageMissing += b.UsageMissing
		result.StreamErrors += b.StreamErrors
		result.LatencySumMS += b.LatencySumMS
		result.LatencyCount += b.LatencyCount
	}
	return result
}

func addGroupedBucket(groups map[int64]*UsageBucket, at time.Time, step time.Duration, raw UsageBucket, loc *time.Location) {
	stamp := groupedBucketStart(at, step, loc).Unix()
	b := groups[stamp]
	if b == nil {
		b = &UsageBucket{Start: time.Unix(stamp, 0).UTC()}
		groups[stamp] = b
	}
	mergeUsageBucket(b, raw)
}

func groupedBucketStart(at time.Time, step time.Duration, loc *time.Location) time.Time {
	if step == 24*time.Hour && loc != nil {
		local := at.In(loc)
		return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).UTC()
	}
	return at.Truncate(step).UTC()
}

func ceilTime(value time.Time, step time.Duration) time.Time {
	truncated := value.Truncate(step)
	if truncated.Before(value) {
		return truncated.Add(step)
	}
	return truncated
}

func StatisticsSchema() []map[string]any {
	t := reflect.TypeOf(Statistics{})
	out := make([]map[string]any, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
		unit := "count"
		if strings.HasSuffix(name, "_ms") {
			unit = "ms"
		}
		if strings.HasSuffix(name, "_bytes") {
			unit = "bytes"
		}
		if strings.Contains(name, "tokens") {
			unit = "provider tokens"
		}
		if name == "since" {
			unit = "UTC"
		}
		if name == "persistence_last_saved_at" {
			unit = "UTC"
		}
		if name == "paused" {
			unit = "boolean"
		}
		if name == "rate_available" {
			unit = "boolean"
		}
		if name == "rate_window_seconds" {
			unit = "seconds"
		}
		if name == "rate_basis" {
			unit = "text"
		}
		if name == "last_model" || name == "last_source_model" {
			unit = "text"
		}
		if name == "output_rate_basis" || name == "timezone" || name == "persistence_error" {
			unit = "text"
		}
		if name == "output_rate_estimated" || name == "persistence_enabled" || name == "persistence_loaded" {
			unit = "boolean"
		}
		if name == "output_rate_partial" {
			unit = "boolean"
		}
		if name == "output_rate_window_seconds" {
			unit = "seconds"
		}
		if name == "output_tokens_per_second" {
			unit = "tokens per second"
		}
		if name == "protocols" {
			unit = "fixed-key object"
		}
		reason := "usage or terminal metadata absent, compressed or beyond observation limits"
		scope := "completed request counters; provider-reported usage"
		if strings.HasPrefix(name, "persistence_") {
			scope = "bounded durable statistics snapshot"
		}
		if name == "output_tokens_per_second" || name == "output_rate_basis" || name == "output_rate_estimated" {
			reason = "no interim provider usage or recognized text delta"
			scope = "active generation; five-second output window"
		}
		if name == "timezone" {
			reason = "query did not provide a valid IANA timezone"
			scope = "selected usage query"
		}
		sampleField := "llm_sampled_at"
		out = append(out, map[string]any{"name": "llm." + name, "source": "daemon", "unit": unit, "sample_time_field": sampleField, "valid_when": "daemon_running", "unavailable_reason": reason, "scope": scope})
	}
	return out
}

type observedWriter struct {
	http.ResponseWriter
	o *observation
}

func (w *observedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *observedWriter) WriteHeader(status int) {
	if status >= 200 && w.o.status == 0 {
		w.o.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *observedWriter) Write(p []byte) (int, error) {
	if w.o.status == 0 {
		w.o.status = 200
	}
	n, err := w.ResponseWriter.Write(p)
	if n > 0 && w.o.firstByte == 0 {
		w.o.firstByte = time.Since(w.o.start)
	}
	w.o.responseBytes += uint64(n)
	return n, err
}

type countedBody struct {
	io.ReadCloser
	o *observation
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	b.o.requestBytes.Add(uint64(n))
	return n, e
}

// usageBody only observes bounded metadata. It returns every byte unchanged.
// Oversize terminal events remain terminal-unobserved with an unknown outcome.
type usageBody struct {
	io.ReadCloser
	o                                *observation
	protocol                         Protocol
	sse                              bool
	buffer, event                    []byte
	partial                          *usage
	eventType                        string
	observed                         uint64
	discard, eventDiscard, exhausted bool
}

func rawUint(m map[string]json.RawMessage, names ...string) (uint64, bool) {
	for _, name := range names {
		raw, ok := m[name]
		if !ok || bytes.Equal(raw, []byte("null")) {
			continue
		}
		var v uint64
		if json.Unmarshal(raw, &v) == nil {
			return v, true
		}
		return 0, false
	}
	return 0, false
}

func rawObject(m map[string]json.RawMessage, name string) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if json.Unmarshal(m[name], &out) != nil {
		return nil
	}
	return out
}

func (b *usageBody) metadata(data []byte, eventType string) {
	if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
		if b.protocol == ProtocolChat {
			b.o.terminalSeen = true
			if b.o.terminalOffset == 0 {
				b.o.terminalOffset = b.observed
			}
		}
		return
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(data, &root) != nil {
		return
	}
	var objectType string
	_ = json.Unmarshal(root["type"], &objectType)
	if eventType == "" {
		eventType = objectType
	}
	usageTerminalEvent := false
	switch b.protocol {
	case ProtocolResponses:
		if eventType == "response.completed" {
			b.o.terminalSeen = true
			usageTerminalEvent = true
		}
		if eventType == "response.failed" || eventType == "error" {
			b.o.terminalSeen, b.o.terminalFailure = true, true
			usageTerminalEvent = true
		}
		if eventType == "response.incomplete" {
			b.o.terminalSeen, b.o.terminalIncomplete = true, true
			usageTerminalEvent = true
		}
	case ProtocolAnthropic:
		if eventType == "message_stop" {
			b.o.terminalSeen = true
		}
		if eventType == "error" {
			b.o.terminalSeen, b.o.terminalFailure = true, true
		}
	}
	meta := root
	if nested := rawObject(root, "response"); nested != nil {
		meta = nested
	}
	if nested := rawObject(root, "message"); nested != nil {
		if _, ok := nested["usage"]; ok {
			meta = nested
		}
	}
	var model, status, object string
	_ = json.Unmarshal(meta["model"], &model)
	_ = json.Unmarshal(meta["object"], &object)
	// The ledger stores response identity separately from the older aggregate
	// model key. Keep their independent bounds within the existing body/event
	// observation limits.
	if responseModel := ledgerText(model, ledgerModelNameLimit); responseModel != "" {
		b.o.responseModel = responseModel
	}
	if len(model) > 0 && len(model) <= 128 && !strings.ContainsAny(model, "\r\n\x00") {
		b.o.model = model
	}
	_ = json.Unmarshal(meta["status"], &status)
	if b.protocol == ProtocolChat && !b.sse && object == "chat.completion" {
		choices := bytes.TrimSpace(meta["choices"])
		var values []json.RawMessage
		if len(choices) > 0 && choices[0] == '[' && json.Unmarshal(choices, &values) == nil {
			b.o.terminalSeen = true
		}
	}
	if b.protocol == ProtocolChat {
		var choices []map[string]json.RawMessage
		if json.Unmarshal(root["choices"], &choices) == nil {
			for _, choice := range choices {
				if raw, ok := choice["finish_reason"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
					usageTerminalEvent = true
					b.o.finishing = true
				}
			}
		}
	}
	if b.protocol == ProtocolAnthropic && eventType == "message_delta" {
		if delta := rawObject(root, "delta"); delta != nil {
			var stopReason string
			_ = json.Unmarshal(delta["stop_reason"], &stopReason)
			usageTerminalEvent = stopReason != ""
		}
	}
	if b.protocol == ProtocolResponses {
		switch status {
		case "completed":
			b.o.terminalSeen = true
		case "failed", "cancelled":
			b.o.terminalSeen, b.o.terminalFailure = true, true
		case "incomplete":
			b.o.terminalSeen, b.o.terminalIncomplete = true, true
		}
		if object == "response.compaction" {
			b.o.terminalSeen = true
		}
	}
	if b.o.terminalSeen && b.o.terminalOffset == 0 {
		b.o.terminalOffset = b.observed
	}
	estimate := estimateRawOutput(root, b.protocol, eventType)
	if estimate > 0 && b.o.metrics != nil {
		b.o.markFirstOutput()
		estimate += b.o.estimateRemainder
		whole := uint64(estimate)
		b.o.estimateRemainder = estimate - float64(whole)
		if whole > 0 {
			b.o.metrics.observeEstimated(b.o, whole)
		}
	}
	if calls := countResponseToolCalls(root, b.protocol, eventType, b.sse); calls > 0 {
		b.o.toolCalls.Add(int32(calls))
	}
	usageMap := rawObject(meta, "usage")
	if usageMap == nil {
		usageMap = rawObject(root, "usage")
	}
	if usageMap == nil {
		return
	}
	b.o.terminalUsageOnly = usageTerminalEvent || b.o.finishing
	u := b.partial
	if u == nil {
		u = &usage{}
		b.partial = u
	}
	input, hasInput := rawUint(usageMap, "input_tokens", "prompt_tokens")
	output, hasOutput := rawUint(usageMap, "output_tokens", "completion_tokens")
	total, hasTotal := rawUint(usageMap, "total_tokens")
	cacheRead, hasCacheRead := rawUint(usageMap, "cache_read_input_tokens", "prompt_cache_hit_tokens")
	cacheWrite, hasCacheWrite := rawUint(usageMap, "cache_creation_input_tokens")
	if details := rawObject(usageMap, "input_tokens_details"); details != nil {
		if v, ok := rawUint(details, "cached_tokens"); ok {
			cacheRead, hasCacheRead = v, true
		}
	}
	if details := rawObject(usageMap, "prompt_tokens_details"); details != nil {
		if v, ok := rawUint(details, "cached_tokens"); ok {
			cacheRead, hasCacheRead = v, true
		}
	}
	reasoning, hasReasoning := uint64(0), false
	if details := rawObject(usageMap, "output_tokens_details"); details != nil {
		reasoning, hasReasoning = rawUint(details, "reasoning_tokens")
	}
	if details := rawObject(usageMap, "completion_tokens_details"); details != nil {
		if v, ok := rawUint(details, "reasoning_tokens"); ok {
			reasoning, hasReasoning = v, true
		}
	}
	if !hasInput && !hasOutput && !hasTotal && !hasCacheRead && !hasCacheWrite && !hasReasoning {
		return
	}
	if hasInput {
		u.FreshInput = input
		u.Input = input
		u.hasInput = true
	}
	if hasOutput {
		u.Output = output
		u.hasOutput = true
	}
	if hasCacheRead {
		u.CacheRead = cacheRead
	}
	if hasCacheWrite {
		u.CacheWrite = cacheWrite
	}
	if hasReasoning {
		u.Reasoning = reasoning
	}
	if b.protocol == ProtocolAnthropic {
		u.Input = u.FreshInput + u.CacheRead + u.CacheWrite
	} else if u.Input >= u.CacheRead {
		u.FreshInput = u.Input - u.CacheRead
	}
	if hasTotal {
		u.Total = total
	} else {
		u.Total = u.Input + u.Output
	}
	if u.hasInput && u.hasOutput {
		b.o.usage = u
	}
	if u.hasOutput && b.o.metrics != nil {
		// Pass a value copy: b.partial is reused for cumulative snapshots.
		b.o.metrics.observe(b.o, *u)
	}
}

func (b *usageBody) line(line []byte) {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	if len(line) == 0 {
		if !b.eventDiscard && len(b.event) > 0 {
			b.metadata(bytes.TrimSuffix(b.event, []byte{'\n'}), b.eventType)
		}
		b.event, b.eventType, b.eventDiscard = b.event[:0], "", false
		return
	}
	if bytes.HasPrefix(line, []byte("event:")) && !b.eventDiscard {
		value := strings.TrimSpace(string(line[len("event:"):]))
		if len(value) <= 128 {
			b.eventType = value
		} else {
			b.eventDiscard = true
			b.event = b.event[:0]
		}
		return
	}
	if bytes.HasPrefix(line, []byte("data:")) && !b.eventDiscard {
		data := line[5:]
		if len(data) > 0 && data[0] == ' ' {
			data = data[1:]
		}
		if len(b.event)+len(data)+1 > 65536 {
			b.eventDiscard = true
			b.event = b.event[:0]
			return
		}
		b.event = append(b.event, data...)
		b.event = append(b.event, '\n')
	}
}

func (b *usageBody) Read(p []byte) (int, error) {
	// Keep outcome settlement aligned with the stream framing observed here.
	// This also covers callers that wrap a body without the gateway response hook.
	b.o.sse = b.sse
	n, err := b.ReadCloser.Read(p)
	if !b.exhausted {
		if !b.sse {
			b.observed += uint64(n)
			if len(b.buffer)+n <= 256*1024 {
				b.buffer = append(b.buffer, p[:n]...)
			} else {
				b.buffer = nil
				b.exhausted = true
			}
		} else {
			for _, v := range p[:n] {
				b.observed++
				if v == '\n' {
					if b.discard {
						b.eventDiscard = true
					} else {
						b.line(b.buffer)
					}
					b.buffer, b.discard = b.buffer[:0], false
				} else if !b.discard {
					if len(b.buffer) == 65536 {
						b.buffer, b.discard = b.buffer[:0], true
					} else {
						b.buffer = append(b.buffer, v)
					}
				}
			}
		}
		if err == io.EOF && !b.sse {
			b.metadata(b.buffer, "")
		}
	}
	// A reader may return terminal bytes and context.Canceled together. Parse
	// the bytes first; ReverseProxy establishes delivery only after Read returns.
	if err != nil && err != io.EOF {
		if errors.Is(err, context.Canceled) {
			b.o.readCancelled = true
		} else {
			b.o.streamError = true
		}
	}
	return n, err
}

func (b *usageBody) Close() error { return b.ReadCloser.Close() }

func (o *observation) terminalDelivered() bool {
	return o.terminalSeen && o.terminalOffset > 0 && o.responseBytes >= o.terminalOffset
}

func (o *observation) cancelled(failure any, requestErr error) bool {
	if failure != nil && failure != http.ErrAbortHandler {
		o.handlerFailure = true
	}
	cancelled := requestErr != nil || o.readCancelled
	if o.terminalDelivered() && !o.streamError && !o.terminalFailure && !o.terminalIncomplete && (failure == nil || failure == http.ErrAbortHandler) {
		return false
	}
	return cancelled
}

func countResponseToolCalls(root map[string]json.RawMessage, protocol Protocol, eventType string, sse bool) int {
	switch protocol {
	case ProtocolChat:
		var choices []map[string]json.RawMessage
		if json.Unmarshal(root["choices"], &choices) != nil {
			return 0
		}
		count := 0
		for _, ch := range choices {
			if sse {
				if delta := rawObject(ch, "delta"); delta != nil {
					var tc []map[string]json.RawMessage
					if json.Unmarshal(delta["tool_calls"], &tc) == nil {
						for _, call := range tc {
							var id string
							if json.Unmarshal(call["id"], &id) == nil && id != "" {
								count++
							}
						}
					}
				}
			} else if msg := rawObject(ch, "message"); msg != nil {
				var tc []json.RawMessage
				if json.Unmarshal(msg["tool_calls"], &tc) == nil {
					count += len(tc)
				}
			}
		}
		return count
	case ProtocolResponses:
		if sse {
			if eventType != "response.output_item.added" {
				return 0
			}
			if item := rawObject(root, "item"); item != nil {
				var typ string
				if json.Unmarshal(item["type"], &typ) == nil && (typ == "function_call" || typ == "custom_tool_call" || typ == "mcp_call") {
					return 1
				}
			}
			return 0
		}
		var out []map[string]json.RawMessage
		if json.Unmarshal(root["output"], &out) == nil {
			count := 0
			for _, item := range out {
				var typ string
				if json.Unmarshal(item["type"], &typ) == nil && (typ == "function_call" || typ == "custom_tool_call" || typ == "mcp_call") {
					count++
				}
			}
			return count
		}
		return 0
	case ProtocolAnthropic:
		if sse {
			if eventType != "content_block_start" {
				return 0
			}
			if block := rawObject(root, "content_block"); block != nil {
				var typ string
				if json.Unmarshal(block["type"], &typ) == nil && (typ == "tool_use" || typ == "server_tool_use") {
					return 1
				}
			}
			return 0
		}
		var content []map[string]json.RawMessage
		if json.Unmarshal(root["content"], &content) == nil {
			count := 0
			for _, block := range content {
				var typ string
				if json.Unmarshal(block["type"], &typ) == nil && (typ == "tool_use" || typ == "server_tool_use") {
					count++
				}
			}
			return count
		}
		return 0
	}
	return 0
}
