package gateway

import (
	"io"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestUsageQueryPeriodsAndValidation(t *testing.T) {
	now := time.Date(2026, 9, 21, 12, 34, 56, 0, time.UTC)
	q, err := ParseUsageQuery(url.Values{"period": {"today"}, "bucket": {"hour"}}, now)
	if err != nil || !q.Start.Equal(time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC)) || q.Bucket != "hour" {
		t.Fatalf("query=%+v err=%v", q, err)
	}
	cases := []struct {
		name  string
		start time.Time
		end   time.Time
	}{
		{"start-equals-now", now, now.Add(time.Hour)},
		{"entirely-future", now.Add(time.Second), now.Add(time.Hour)},
		{"older-than-retention", now.Add(-31*24*time.Hour - time.Minute), now.Add(-31 * 24 * time.Hour)},
		{"range-over-retention", now.Add(-31*24*time.Hour - time.Second), now},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := url.Values{"period": {"custom"}, "start": {tc.start.Format(time.RFC3339)}, "end": {tc.end.Format(time.RFC3339)}}
			if _, err := ParseUsageQuery(values, now); err == nil {
				t.Fatal("invalid custom period accepted")
			}
		})
	}
	for value, want := range map[uint64]string{999999: "999999", 1000000: "1M", 1200000: "1.2M", 1000000000: "1B"} {
		if got := FormatTokenCount(value); got != want {
			t.Errorf("format %d=%q want %q", value, got, want)
		}
	}
}

func TestLiveRateUsesExactSettlementWindowAndAvailability(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := base
	g := &Gateway{}
	g.metrics.now = func() time.Time { return now }

	if stats := g.Statistics(); stats.RateAvailable || stats.TokensPerSecond != 0 {
		t.Fatalf("rate available without provider usage: %+v", stats)
	}
	o := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(o)
	o.status = 200
	o.usage = &usage{Input: 40, Output: 20, Total: 60}
	g.metrics.finish(o, false)

	now = base.Add(59 * time.Second)
	stats := g.Statistics()
	if !stats.RateAvailable || stats.TokensPerSecond != 60.0/59.0 || stats.RateWindowSeconds != 59 || stats.RateBasis != rateBasis {
		t.Fatalf("59-second rate mismatch: %+v", stats)
	}
	now = base.Add(60 * time.Second)
	stats = g.Statistics()
	if !stats.RateAvailable || stats.TokensPerSecond != 0 || stats.RateWindowSeconds != 60 {
		t.Fatalf("60-second boundary retained settlement: %+v", stats)
	}
}

func TestLiveRateKeepsStableWindowAfterSparseSettlement(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := base
	g := &Gateway{}
	g.metrics.now = func() time.Time { return now }
	settle := func(total uint64) {
		o := g.metrics.begin(ProtocolChat, true)
		g.metrics.attempt(o)
		o.status, o.usage = 200, &usage{Total: total}
		g.metrics.finish(o, false)
	}
	settle(60)
	now = base.Add(59 * time.Second)
	settle(60)
	now = base.Add(60 * time.Second)
	stats := g.Statistics()
	if stats.TokensPerSecond != 1 || stats.RateWindowSeconds != 60 {
		t.Fatalf("sparse settlement inflated rate: %+v", stats)
	}
}

func TestLongRequestUsageSettlesAtCompletionAndTotalsAgree(t *testing.T) {
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	now := base
	g := &Gateway{}
	g.metrics.now = func() time.Time { return now }
	o := g.metrics.begin(ProtocolResponses, true)
	g.metrics.attempt(o)
	o.status = 200
	o.terminalSeen = true
	o.usage = &usage{Input: 5, Output: 2, Total: 7}
	now = base.Add(2*time.Minute + 5*time.Second)
	g.metrics.finish(o, false)

	result := g.Usage(UsageQuery{Period: "custom", Bucket: "minute", Start: base, End: now.Add(time.Minute)})
	stats := g.Statistics()
	if result.Requests != stats.Requests || result.TotalTokens != stats.TotalTokens || result.TotalTokens != 7 {
		t.Fatalf("query and cumulative totals differ: usage=%+v stats=%+v", result, stats)
	}
	var settlement *UsageBucket
	for i := range result.Buckets {
		if result.Buckets[i].TotalTokens != 0 {
			settlement = &result.Buckets[i]
		}
	}
	wantMinute := now.Truncate(time.Minute)
	if settlement == nil || !settlement.Start.Equal(wantMinute) {
		t.Fatalf("tokens not attributed to settlement minute %v: %+v", wantMinute, result.Buckets)
	}
}

func TestUsageRateIndependentOfSelectedPeriodAndCoverage(t *testing.T) {
	base := time.Date(2026, 1, 2, 10, 0, 30, 0, time.UTC)
	now := base
	g := &Gateway{}
	g.metrics.now = func() time.Time { return now }
	o := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(o)
	o.status = 200
	o.usage = &usage{Input: 6, Output: 4, Total: 10}
	now = base.Add(10 * time.Second)
	g.metrics.finish(o, false)
	now = base.Add(20 * time.Second)

	result := g.Usage(UsageQuery{Period: "custom", Bucket: "minute", Start: base.Add(-time.Hour), End: base.Add(-30 * time.Minute)})
	if !result.RateAvailable || result.TokensPerSecond != 0.5 || result.RateWindowSeconds != 20 || result.RateBasis != rateBasis {
		t.Fatalf("historical selection changed live rate: %+v", result)
	}
	if result.Persistent || result.RetentionSeconds != int64(usageRetention/time.Second) {
		t.Fatalf("retention metadata mismatch: %+v", result)
	}
	if len(result.Buckets) != 0 || result.CoverageAvailable || !result.CoverageStart.IsZero() || !result.CoverageEnd.IsZero() {
		t.Fatalf("history before process start was fabricated: %+v", result)
	}

	covered := g.Usage(UsageQuery{Period: "custom", Bucket: "minute", Start: base.Add(-time.Hour), End: base.Add(3 * time.Minute)})
	if !covered.CoverageAvailable || !covered.CoverageStart.Equal(base) || covered.CoverageEnd.IsZero() || covered.ResolutionSeconds != 60 {
		t.Fatalf("coverage metadata mismatch: %+v", covered)
	}
	for _, bucket := range covered.Buckets {
		if bucket.Start.Before(base.Truncate(time.Minute)) {
			t.Fatalf("zero gap fabricated before process coverage: %+v", covered.Buckets)
		}
	}
}

func TestRepeatedCumulativeUsageCountsOnceInPeriod(t *testing.T) {
	base := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	now := base
	g := &Gateway{}
	g.metrics.now = func() time.Time { return now }
	o := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(o)
	o.status, o.sse = 200, true
	wire := "data: {\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n" +
		"data: {\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":4,\"total_tokens\":7}}\n\n" +
		"data: [DONE]\n\n"
	body := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(wire)), o: o, protocol: ProtocolChat, sse: true}
	if _, err := io.ReadAll(body); err != nil {
		t.Fatal(err)
	}
	now = base.Add(time.Second)
	g.metrics.finish(o, false)
	result := g.Usage(UsageQuery{Period: "custom", Bucket: "minute", Start: base, End: base.Add(time.Minute)})
	if result.TotalTokens != 7 || result.InputTokens != 3 || result.OutputTokens != 4 || result.TotalTokens != g.Statistics().TotalTokens {
		t.Fatalf("cumulative usage duplicated: %+v", result)
	}
}
