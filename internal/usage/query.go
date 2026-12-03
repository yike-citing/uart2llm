package usage

import (
	"math"
	"sort"
	"time"
)

// normalizeQuery supplies defaults and bounds memory use for direct Go callers.
// HTTP callers validate invalid parameters at their API boundary (the frozen
// query API intentionally has no error return).
func normalizeQuery(q Query, now time.Time) Query {
	if q.End.IsZero() {
		q.End = now
	}
	if q.Start.IsZero() {
		q.Start = q.End.Add(-24 * time.Hour)
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	switch q.GroupBy {
	case "provider", "model", "client", "protocol":
	default:
		q.GroupBy = "provider"
	}
	return q
}

func matches(r Record, q Query) bool {
	return !r.FinishedAt.Before(q.Start) && r.FinishedAt.Before(q.End) &&
		(q.ProviderID == "" || r.ProviderID == q.ProviderID) &&
		(q.PublicModel == "" || r.PublicModel == q.PublicModel) &&
		(q.ClientID == "" || r.ClientID == q.ClientID) &&
		(q.Protocol == "" || r.Protocol == q.Protocol) &&
		(q.Outcome == "" || r.Outcome == q.Outcome)
}

// Records returns newest completion first, breaking timestamp ties by ID
// descending. Total counts every match before pagination. Returned pointers
// and slices are owned exclusively by the caller.
func (s *Store) Records(q Query) Page {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	q = normalizeQuery(q, now)
	page := Page{Items: make([]Record, 0, q.Limit), Offset: q.Offset, Limit: q.Limit}
	for i := len(s.records) - 1; i >= 0; i-- {
		r := s.records[i].record
		if !matches(r, q) {
			continue
		}
		if page.Total >= q.Offset && len(page.Items) < q.Limit {
			page.Items = append(page.Items, cloneRecord(r))
		}
		page.Total++
	}
	page.Status = s.statusLocked()
	return page
}

// Summary uses the same filters as Records and ignores pagination. Unknown,
// cancelled and rejected are separate from success/failure. Missing usage is
// counted separately and never synthesized as a reported zero-token request.
func (s *Store) Summary(q Query) Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	q = normalizeQuery(q, now)
	var total Group
	groups := make(map[string]*Group)
	for _, item := range s.records {
		r := item.record
		if !matches(r, q) {
			continue
		}
		key := groupKey(r, q.GroupBy)
		g := groups[key]
		if g == nil {
			g = &Group{Key: key}
			groups[key] = g
		}
		addRecord(&total, r)
		addRecord(g, r)
	}
	summary := Summary{
		Total: total.Total, Succeeded: total.Succeeded, Failed: total.Failed,
		Unknown: total.Unknown, Cancelled: total.Cancelled, Rejected: total.Rejected,
		UsageReported: total.UsageReported, UsageMissing: total.UsageMissing,
		Tokens: total.Tokens, Groups: make([]Group, 0, len(groups)), Status: s.statusLocked(),
	}
	for _, g := range groups {
		summary.Groups = append(summary.Groups, *g)
	}
	sort.Slice(summary.Groups, func(i, j int) bool { return summary.Groups[i].Key < summary.Groups[j].Key })
	return summary
}

func groupKey(r Record, by string) string {
	key := r.ProviderID
	switch by {
	case "model":
		key = r.PublicModel
	case "client":
		key = r.ClientID
	case "protocol":
		key = r.Protocol
	}
	// Empty attribution is its own key. A real provider/model named "unknown"
	// must never be merged with requests that have no attribution.
	return key
}

func addRecord(g *Group, r Record) {
	g.Total++ // bounded by MaxRecords
	switch r.Outcome {
	case "succeeded":
		g.Succeeded++
	case "failed":
		g.Failed++
	case "unknown":
		g.Unknown++
	case "cancelled":
		g.Cancelled++
	case "rejected":
		g.Rejected++
	}
	if r.Tokens == nil {
		g.UsageMissing++
		return
	}
	g.UsageReported++
	g.Tokens.Input = saturatingAdd(g.Tokens.Input, r.Tokens.Input)
	g.Tokens.FreshInput = saturatingAdd(g.Tokens.FreshInput, r.Tokens.FreshInput)
	g.Tokens.CacheRead = saturatingAdd(g.Tokens.CacheRead, r.Tokens.CacheRead)
	g.Tokens.CacheWrite = saturatingAdd(g.Tokens.CacheWrite, r.Tokens.CacheWrite)
	g.Tokens.Output = saturatingAdd(g.Tokens.Output, r.Tokens.Output)
	g.Tokens.Reasoning = saturatingAdd(g.Tokens.Reasoning, r.Tokens.Reasoning)
	g.Tokens.Total = saturatingAdd(g.Tokens.Total, r.Tokens.Total)
}

func saturatingAdd(a, b uint64) uint64 {
	if math.MaxUint64-a < b {
		return math.MaxUint64
	}
	return a + b
}
