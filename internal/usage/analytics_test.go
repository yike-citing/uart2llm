package usage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestAnalyticsFacetsSeriesSessionsAndCost(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Minute)
	ttft1, ttft2 := 120.0, 240.0
	cost1, cost2 := int64(1500), int64(2500)
	records := []Record{
		{
			ID: "r1", StartedAt: base, FinishedAt: base.Add(2 * time.Second),
			ProviderID: "p1", ProviderName: "DeepSeek", ClientID: "claude", Protocol: "anthropic",
			Endpoint: "/anthropic/v1/messages", PublicModel: "deepseek-chat", SourceModel: "deepseek-chat",
			Outcome: "succeeded", HTTPStatus: 200, DurationMS: 2000, FirstByteMS: &ttft1, TTFTMS: &ttft1,
			SessionID: "sess-a", ToolCalls: 2, Bridged: true, CostMicros: &cost1, Currency: "CNY",
			Tokens: &Tokens{Input: 100, FreshInput: 80, CacheRead: 20, Output: 50, Total: 150},
		},
		{
			ID: "r2", StartedAt: base.Add(10 * time.Minute), FinishedAt: base.Add(10*time.Minute + 3*time.Second),
			ProviderID: "p2", ProviderName: "Anthropic", ClientID: "codex", Protocol: "responses",
			Endpoint: "/responses", PublicModel: "claude-sonnet-4", SourceModel: "claude-sonnet-4",
			Outcome: "failed", HTTPStatus: 500, DurationMS: 3000, FirstByteMS: &ttft2, TTFTMS: &ttft2,
			SessionID: "sess-b", ToolCalls: 1, CostMicros: &cost2, Currency: "USD",
			Tokens: &Tokens{Input: 200, FreshInput: 200, Output: 100, Total: 300},
		},
	}
	for _, rec := range records {
		if !store.Append(rec) {
			t.Fatalf("append failed for %s", rec.ID)
		}
	}

	q := Query{Start: base.Add(-time.Minute), End: base.Add(time.Hour)}
	facets := store.Facets(q)
	if len(facets.Providers) != 2 || len(facets.Models) != 2 || len(facets.Clients) != 2 {
		t.Fatalf("unexpected facets: %+v", facets)
	}

	series := store.Series(q, "hour")
	if series.Bucket != "hour" || len(series.Buckets) != 1 || series.Buckets[0].TotalTokens != 450 {
		t.Fatalf("unexpected series: %+v", series)
	}
	if series.Buckets[0].CostByCurrency["CNY"] != 1500 || series.Buckets[0].CostByCurrency["USD"] != 2500 {
		t.Fatalf("unexpected series cost: %+v", series.Buckets[0].CostByCurrency)
	}

	sessPage := store.Sessions(q)
	if sessPage.Total != 2 || sessPage.Items[0].SessionID != "sess-b" || sessPage.Items[1].BridgedCount != 1 {
		t.Fatalf("unexpected sessions page: %+v", sessPage)
	}
	detail, ok := store.SessionDetail("sess-a")
	if !ok || len(detail.Records) != 1 || detail.Summary.ToolCalls != 2 {
		t.Fatalf("unexpected session detail: ok=%v detail=%+v", ok, detail)
	}
}
