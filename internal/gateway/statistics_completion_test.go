package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsageQueryTimezoneDSTAndMonthBoundary(t *testing.T) {
	now := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	q, err := ParseUsageQueryWithLocation(url.Values{"period": {"today"}, "timezone": {"America/New_York"}}, now, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC)
	if !q.Start.Equal(want) || q.Timezone != "America/New_York" {
		t.Fatalf("today boundary = %v tz=%q", q.Start, q.Timezone)
	}
	q, err = ParseUsageQueryWithLocation(url.Values{"period": {"month"}, "timezone": {"Asia/Shanghai"}}, now, time.UTC)
	if err != nil || !q.Start.Equal(time.Date(2026, 10, 31, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("month boundary = %+v err=%v", q, err)
	}
	midnight := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC)
	if q, err := ParseUsageQueryWithLocation(url.Values{"period": {"today"}, "timezone": {"America/New_York"}}, midnight, time.UTC); err != nil || !q.Start.Equal(q.End) {
		t.Fatalf("empty midnight day rejected: q=%+v err=%v", q, err)
	}
}

func TestLiveUsageCompletionMatchesHistoricalOutcomes(t *testing.T) {
	g := &Gateway{}
	now := time.Date(2026, 9, 21, 12, 0, 10, 0, time.UTC)
	g.metrics.now = func() time.Time { return now }
	for _, tc := range []struct {
		status     int
		generation bool
		sse        bool
		rejected   bool
		cancelled  bool
	}{
		{status: 200},
		{status: 503},
		{status: 200, generation: true, sse: true},
		{status: 200, cancelled: true},
		{status: 429, rejected: true},
	} {
		o := g.metrics.begin(ProtocolAnthropic, tc.generation)
		o.status, o.sse, o.rejected = tc.status, tc.sse, tc.rejected
		g.metrics.finish(o, tc.cancelled)
		now = now.Add(time.Second)
	}
	want := UsageBucket{Requests: 5, Completed: 5, Succeeded: 1, Failed: 3, OutcomeUnknown: 1, Cancelled: 1, Rejected: 1}
	for _, q := range []UsageQuery{
		{Period: "live", Bucket: "minute", Start: now.Add(-time.Minute), End: now},
		{Period: "custom", Bucket: "minute", Start: now.Truncate(time.Minute), End: now.Add(time.Minute)},
	} {
		got := g.Usage(q)
		if got.Requests != want.Requests || got.Completed != want.Completed || got.Succeeded != want.Succeeded || got.Failed != want.Failed || got.OutcomeUnknown != want.OutcomeUnknown || got.Cancelled != want.Cancelled || got.Rejected != want.Rejected {
			t.Errorf("%s outcomes = requests:%d completed:%d succeeded:%d failed:%d unknown:%d cancelled:%d rejected:%d, want %+v", q.Period, got.Requests, got.Completed, got.Succeeded, got.Failed, got.OutcomeUnknown, got.Cancelled, got.Rejected, want)
		}
	}
}

func TestEstimateRecognizesTextAndToolDeltas(t *testing.T) {
	var chat map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"choices":[{"delta":{"content":"你好","tool_calls":[{"function":{"arguments":"abcd"}}]}}]}`), &chat); err != nil {
		t.Fatal(err)
	}
	if got := estimateRawOutput(chat, ProtocolChat, ""); got < 2.9 || got > 3.1 {
		t.Fatalf("estimate = %v", got)
	}
	var response map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"delta":"hello"}`), &response)
	if got := estimateRawOutput(response, ProtocolResponses, "response.output_text.delta"); got != 1.25 {
		t.Fatalf("response estimate = %v", got)
	}
	if estimateTextTokens("abcd") != estimateTextTokens("a")+estimateTextTokens("b")+estimateTextTokens("c")+estimateTextTokens("d") {
		t.Fatal("estimate changed when the same UTF-8 text was split across frames")
	}
	if got := estimateTextTokens("中"); got != 1 {
		t.Fatalf("CJK estimate = %v", got)
	}
}

func TestOutputRateDedupesCumulativeUsageAndMixesPerStreamEstimate(t *testing.T) {
	g := &Gateway{}
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	g.metrics.now = func() time.Time { return now }
	exact := g.metrics.begin(ProtocolResponses, true)
	g.metrics.attempt(exact)
	for _, output := range []uint64{10, 10, 15} {
		g.metrics.observe(exact, usage{Output: output, Total: output, hasOutput: true})
	}
	estimated := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(estimated)
	g.metrics.observeEstimated(estimated, 5)
	stats := g.Statistics()
	if stats.OutputRateBasis != "text_estimate" || !stats.OutputRateEstimated || stats.OutputTokensPerSecond != 2 {
		t.Fatalf("mixed output rate = %+v", stats)
	}
	var provider uint64
	for _, b := range g.metrics.outputEstimate {
		provider += b.provider
	}
	if provider != 5 {
		t.Fatalf("cumulative provider usage counted %d, want one incremental delta of 5", provider)
	}
}

func TestFinalOnlyUsageDoesNotCreateLiveOutputBurst(t *testing.T) {
	g := &Gateway{}
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	g.metrics.now = func() time.Time { return now }
	o := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(o)
	o.status, o.terminalSeen = 200, true
	o.usage = &usage{Output: 50, Total: 50, hasOutput: true}
	g.metrics.finish(o, false)
	if stats := g.Statistics(); stats.OutputRateBasis != "unavailable" || stats.OutputTokensPerSecond != 0 {
		t.Fatalf("final-only usage created live rate: %+v", stats)
	}
	next := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(next)
	g.metrics.observeEstimated(next, 5)
	if stats := g.Statistics(); stats.OutputRateBasis != "text_estimate" || !stats.OutputRateEstimated {
		t.Fatalf("next final-only stream lost estimate after prior final usage: %+v", stats)
	}
	now = now.Add(6 * time.Second)
	if stats := g.Statistics(); stats.OutputRateBasis != "text_estimate" || stats.OutputTokensPerSecond != 0 {
		t.Fatalf("known idle output should be valid zero: %+v", stats)
	}
	unknown := (&Gateway{}).Statistics()
	if unknown.OutputRateBasis != "unavailable" {
		t.Fatalf("unknown output source should remain unavailable: %+v", unknown)
	}
}

func TestUsageBodyFinalUsageCountsOnceAndKeepsEstimate(t *testing.T) {
	g := &Gateway{}
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	g.metrics.now = func() time.Time { return now }
	o := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(o)
	wire := "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":3,\"total_tokens\":5}}\n\n" +
		"data: [DONE]\n\n"
	b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(wire)), o: o, protocol: ProtocolChat, sse: true}
	_, _ = io.Copy(io.Discard, b)
	o.responseBytes = b.observed
	o.status = 200
	g.metrics.finish(o, false)
	stats := g.Statistics()
	if stats.TotalTokens != 5 || stats.UsageReported != 1 {
		t.Fatalf("final usage settlement = %+v", stats)
	}
	if recent := g.metrics.recentUsage(now.Add(-60*time.Second), now); recent.TotalTokens != 5 {
		t.Fatalf("final usage recent window = %+v", recent)
	}
	if stats.OutputRateBasis != "text_estimate" || !stats.OutputRateEstimated {
		t.Fatalf("final usage incorrectly became live exact rate: %+v", stats)
	}
}

func TestChatFinishUsageWithoutDoneRemainsUnknownOutcome(t *testing.T) {
	g := &Gateway{}
	o := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(o)
	wire := "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":3,\"total_tokens\":5}}\n\n"
	b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(wire)), o: o, protocol: ProtocolChat, sse: true}
	_, _ = io.Copy(io.Discard, b)
	o.responseBytes = b.observed
	o.status = 200
	g.metrics.finish(o, false)
	stats := g.Statistics()
	if stats.OutcomeUnknown != 1 || stats.Succeeded != 0 || stats.TotalTokens != 5 {
		t.Fatalf("missing DONE outcome/usage = %+v", stats)
	}
}

func TestAnthropicTerminalUsageAndMissingMessageStop(t *testing.T) {
	for _, withStop := range []bool{true, false} {
		g := &Gateway{}
		o := g.metrics.begin(ProtocolAnthropic, true)
		g.metrics.attempt(o)
		wire := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"thinking\":\"reason\"}}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n"
		if withStop {
			wire += "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		}
		b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(wire)), o: o, protocol: ProtocolAnthropic, sse: true}
		_, _ = io.Copy(io.Discard, b)
		o.responseBytes = b.observed
		o.status = 200
		g.metrics.finish(o, false)
		stats := g.Statistics()
		if stats.TotalTokens != 3 || stats.UsageReported != 1 {
			t.Fatalf("anthropic usage withStop=%v: %+v", withStop, stats)
		}
		if stats.OutputRateBasis != "text_estimate" || !stats.OutputRateEstimated {
			t.Fatalf("anthropic final estimate basis withStop=%v: %+v", withStop, stats)
		}
		if withStop && stats.Succeeded != 1 || !withStop && stats.OutcomeUnknown != 1 {
			t.Fatalf("anthropic terminal outcome withStop=%v: %+v", withStop, stats)
		}
	}
}

func TestResponsesFinalOnlyUsageDoesNotBecomeLiveRate(t *testing.T) {
	g := &Gateway{}
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	g.metrics.now = func() time.Time { return now }
	o := g.metrics.begin(ProtocolResponses, true)
	g.metrics.attempt(o)
	wire := "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":2,\"output_tokens\":4,\"total_tokens\":6}}}\n\n"
	b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(wire)), o: o, protocol: ProtocolResponses, sse: true}
	_, _ = io.Copy(io.Discard, b)
	o.responseBytes = b.observed
	o.status = 200
	g.metrics.finish(o, false)
	stats := g.Statistics()
	if stats.TotalTokens != 6 || stats.OutputRateBasis != "unavailable" || stats.OutputTokensPerSecond != 0 {
		t.Fatalf("responses final-only rate = %+v", stats)
	}
	if recent := g.metrics.recentUsage(now.Add(-60*time.Second), now); recent.TotalTokens != 6 {
		t.Fatalf("responses final usage recent window = %+v", recent)
	}
}

func TestUnknownNewStreamIsNotHistoricalZero(t *testing.T) {
	g := &Gateway{}
	known := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(known)
	g.metrics.observeEstimated(known, 4)
	known.status, known.terminalSeen = 200, true
	g.metrics.finish(known, false)
	now := time.Now().UTC()
	g.metrics.now = func() time.Time { return now }
	// Move the known contribution out of the five-second live window before
	// checking the genuinely unknown-only case.
	now = now.Add(6 * time.Second)
	unknown := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(unknown)
	if stats := g.Statistics(); stats.OutputRateBasis != "unavailable" {
		t.Fatalf("unknown active stream inherited historical source: %+v", stats)
	}
}

func TestKnownOutputRateMarksPartialWhenAnotherStreamIsUnknown(t *testing.T) {
	g := &Gateway{}
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	g.metrics.now = func() time.Time { return now }
	known := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(known)
	g.metrics.observeEstimated(known, 5)
	unknown := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(unknown)
	stats := g.Statistics()
	if stats.OutputRateBasis != "text_estimate" || stats.OutputTokensPerSecond != 1 || !stats.OutputRatePartial {
		t.Fatalf("mixed known/unknown rate = %+v", stats)
	}
}

func TestUsageDayBucketsUseLocalDSTMidnights(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{}
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	g.metrics.now = func() time.Time { return now }
	g.metrics.value.Since = time.Date(2026, 11, 1, 0, 0, 0, 0, loc).UTC()
	for _, at := range []time.Time{
		time.Date(2026, 11, 1, 10, 0, 0, 0, loc).UTC(),
		time.Date(2026, 11, 2, 10, 0, 0, 0, loc).UTC(),
	} {
		minute := at.Unix() / 60
		g.metrics.usage[usageIndex(minute)] = usageBucket{minute: minute, UsageBucket: UsageBucket{Start: at, TotalTokens: 1}}
	}
	period := g.Usage(UsageQuery{Period: "custom", Bucket: "day", Start: time.Date(2026, 11, 1, 0, 0, 0, 0, loc).UTC(), End: now, Location: loc, Timezone: loc.String()})
	var starts []time.Time
	var nonzero []time.Time
	for _, b := range period.Buckets {
		starts = append(starts, b.Start)
		if b.TotalTokens != 0 {
			nonzero = append(nonzero, b.Start)
		}
	}
	if len(starts) != 3 || starts[1].Sub(starts[0]) != 25*time.Hour || len(nonzero) != 2 {
		t.Fatalf("local day starts = %v nonzero=%v", starts, nonzero)
	}
}

func TestStatisticsPersistenceRoundTripAndCorruptIsBlocked(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "statistics.json")
	g := &Gateway{}
	if err := g.ConfigureStatistics(path); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	g.metrics.now = func() time.Time { return now }
	o := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(o)
	o.status = 200
	o.terminalSeen = true
	o.usage = &usage{Input: 2, Output: 3, Total: 5, hasInput: true, hasOutput: true}
	g.metrics.finish(o, false)
	if err := g.FlushStatistics(); err != nil {
		t.Fatal(err)
	}
	_ = g.CloseStatistics()
	g2 := &Gateway{}
	if err := g2.ConfigureStatistics(path); err != nil {
		t.Fatal(err)
	}
	if got := g2.Statistics().TotalTokens; got != 5 {
		t.Fatalf("restored total = %d", got)
	}
	_ = g2.CloseStatistics()
	if err := os.WriteFile(path, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	g3 := &Gateway{}
	if err := g3.ConfigureStatistics(path); err != nil {
		t.Fatal(err)
	}
	if g3.Statistics().PersistenceError == "" || g3.Statistics().PersistenceLoaded {
		t.Fatalf("corrupt state status = %+v", g3.Statistics())
	}
	_ = g3.CloseStatistics()
	if got, err := os.ReadFile(path); err != nil || string(got) != "{broken" {
		t.Fatalf("corrupt snapshot was overwritten: %q err=%v", got, err)
	}
}

func TestStatisticsPersistenceFullRetentionAndWriteLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "statistics.json")
	g := &Gateway{}
	if err := g.ConfigureStatistics(path); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC).Add(-32 * 24 * time.Hour)
	g.metrics.mu.Lock()
	g.metrics.value.Since = base
	for i := range g.metrics.usage {
		at := base.Add(time.Duration(i) * time.Minute)
		minute := at.Unix() / 60
		g.metrics.usage[usageIndex(minute)] = usageBucket{minute: minute, UsageBucket: UsageBucket{Start: at, Requests: 1, TotalTokens: 1}}
	}
	g.metrics.markPersistenceDirty()
	g.metrics.mu.Unlock()
	if err := g.FlushStatistics(); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil || len(original) >= 32<<20 {
		t.Fatalf("full retention snapshot size=%d err=%v", len(original), err)
	}
	g.metrics.mu.Lock()
	g.metrics.value.LastModel = strings.Repeat("x", 33<<20)
	g.metrics.markPersistenceDirty()
	g.metrics.mu.Unlock()
	if err := g.FlushStatistics(); err == nil {
		t.Fatal("oversize persistence write unexpectedly succeeded")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatalf("oversize write replaced previous snapshot: err=%v", err)
	}
	_ = g.CloseStatistics()
	g2 := &Gateway{}
	if err := g2.ConfigureStatistics(path); err != nil {
		t.Fatal(err)
	}
	if !g2.Statistics().PersistenceLoaded {
		t.Fatalf("full retention snapshot did not reload: %+v", g2.Statistics())
	}
	_ = g2.CloseStatistics()
}
