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
		Tokens: total.Tokens, CostByCurrency: total.CostByCurrency,
		Groups: make([]Group, 0, len(groups)), Status: s.statusLocked(),
	}
	for _, g := range groups {
		summary.Groups = append(summary.Groups, *g)
	}
	sort.Slice(summary.Groups, func(i, j int) bool { return summary.Groups[i].Key < summary.Groups[j].Key })
	return summary
}

func addCost(dst *map[string]int64, cost *int64, currency string) {
	if cost == nil || currency == "" || *cost <= 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string]int64, 2)
	}
	(*dst)[currency] += *cost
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
	addCost(&g.CostByCurrency, r.CostMicros, r.Currency)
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

// Facets returns distinct attribute values across retained records within [Start, End).
func (s *Store) Facets(q Query) Facets {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	q = normalizeQuery(q, now)
	provSet, modelSet, clientSet, protoSet, outcomeSet := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, item := range s.records {
		r := item.record
		if r.FinishedAt.Before(q.Start) || !r.FinishedAt.Before(q.End) {
			continue
		}
		if r.ProviderID != "" {
			provSet[r.ProviderID] = true
		}
		if r.PublicModel != "" {
			modelSet[r.PublicModel] = true
		}
		if r.ClientID != "" {
			clientSet[r.ClientID] = true
		}
		if r.Protocol != "" {
			protoSet[r.Protocol] = true
		}
		if r.Outcome != "" {
			outcomeSet[r.Outcome] = true
		}
	}
	return Facets{
		Providers: sortedKeys(provSet),
		Models:    sortedKeys(modelSet),
		Clients:   sortedKeys(clientSet),
		Protocols: sortedKeys(protoSet),
		Outcomes:  sortedKeys(outcomeSet),
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Series aggregates matching records into chronological time buckets.
func (s *Store) Series(q Query, bucket string) SeriesResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	q = normalizeQuery(q, now)
	span := q.End.Sub(q.Start)
	if bucket == "" {
		switch {
		case span <= 2*time.Hour:
			bucket = "minute"
		case span <= 48*time.Hour:
			bucket = "hour"
		default:
			bucket = "day"
		}
	}
	if bucket != "minute" && bucket != "hour" && bucket != "day" {
		bucket = "hour"
	}
	step := time.Hour
	switch bucket {
	case "minute":
		step = time.Minute
	case "day":
		step = 24 * time.Hour
	}

	type acc struct {
		bucket  SeriesBucket
		ttftSum float64
		ttftCnt int
	}
	byStart := make(map[int64]*acc)
	for _, item := range s.records {
		r := item.record
		if !matches(r, q) {
			continue
		}
		t := r.FinishedAt.UTC().Truncate(step)
		key := t.Unix()
		entry := byStart[key]
		if entry == nil {
			entry = &acc{bucket: SeriesBucket{Start: t}}
			byStart[key] = entry
		}
		entry.bucket.Requests++
		switch r.Outcome {
		case "succeeded":
			entry.bucket.Succeeded++
		case "failed":
			entry.bucket.Failed++
		}
		if r.Tokens != nil {
			entry.bucket.InputTokens = saturatingAdd(entry.bucket.InputTokens, r.Tokens.Input)
			entry.bucket.CacheReadTokens = saturatingAdd(entry.bucket.CacheReadTokens, r.Tokens.CacheRead)
			entry.bucket.OutputTokens = saturatingAdd(entry.bucket.OutputTokens, r.Tokens.Output)
			entry.bucket.TotalTokens = saturatingAdd(entry.bucket.TotalTokens, r.Tokens.Total)
		}
		if r.TTFTMS != nil {
			entry.ttftSum += *r.TTFTMS
			entry.ttftCnt++
		}
		addCost(&entry.bucket.CostByCurrency, r.CostMicros, r.Currency)
	}
	buckets := make([]SeriesBucket, 0, len(byStart))
	for _, entry := range byStart {
		b := entry.bucket
		if entry.ttftCnt > 0 {
			avg := entry.ttftSum / float64(entry.ttftCnt)
			b.AvgTTFTMS = &avg
		}
		buckets = append(buckets, b)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Start.Before(buckets[j].Start) })
	if len(buckets) > 240 {
		buckets = buckets[len(buckets)-240:]
	}
	return SeriesResult{Start: q.Start.UTC(), End: q.End.UTC(), Bucket: bucket, Buckets: buckets}
}

// Sessions groups retained generation records by non-empty SessionID, newest last-activity first.
func (s *Store) Sessions(q Query) SessionsPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	q = normalizeQuery(q, now)

	type sessAcc struct {
		summary   SessionSummary
		models    map[string]bool
		providers map[string]bool
		ttftSum   float64
		ttftCnt   int
	}
	byID := make(map[string]*sessAcc)
	for _, item := range s.records {
		r := item.record
		if r.SessionID == "" || !matches(r, q) {
			continue
		}
		acc := byID[r.SessionID]
		if acc == nil {
			acc = &sessAcc{
				summary:   SessionSummary{SessionID: r.SessionID, ClientID: r.ClientID, StartedAt: r.StartedAt, LastAt: r.FinishedAt},
				models:    make(map[string]bool),
				providers: make(map[string]bool),
			}
			byID[r.SessionID] = acc
		}
		if acc.summary.ClientID == "" {
			acc.summary.ClientID = r.ClientID
		}
		if r.StartedAt.Before(acc.summary.StartedAt) {
			acc.summary.StartedAt = r.StartedAt
		}
		if !r.FinishedAt.Before(acc.summary.LastAt) {
			acc.summary.LastAt = r.FinishedAt
			if r.PublicModel != "" {
				acc.summary.PrimaryModel = r.PublicModel
			}
		}
		if r.PublicModel != "" {
			acc.models[r.PublicModel] = true
			if acc.summary.PrimaryModel == "" {
				acc.summary.PrimaryModel = r.PublicModel
			}
		}
		if r.ProviderName != "" {
			acc.providers[r.ProviderName] = true
		} else if r.ProviderID != "" {
			acc.providers[r.ProviderID] = true
		}
		acc.summary.Turns++
		acc.summary.ToolCalls += r.ToolCalls
		if r.Bridged {
			acc.summary.BridgedCount++
		}
		if r.Outcome == "failed" || r.Outcome == "rejected" {
			acc.summary.ErrorCount++
		}
		if r.Tokens != nil {
			acc.summary.InputTokens = saturatingAdd(acc.summary.InputTokens, r.Tokens.Input)
			acc.summary.CacheReadTokens = saturatingAdd(acc.summary.CacheReadTokens, r.Tokens.CacheRead)
			acc.summary.OutputTokens = saturatingAdd(acc.summary.OutputTokens, r.Tokens.Output)
			acc.summary.TotalTokens = saturatingAdd(acc.summary.TotalTokens, r.Tokens.Total)
		}
		if r.TTFTMS != nil {
			acc.ttftSum += *r.TTFTMS
			acc.ttftCnt++
		}
		addCost(&acc.summary.CostByCurrency, r.CostMicros, r.Currency)
	}
	all := make([]SessionSummary, 0, len(byID))
	for _, acc := range byID {
		sSum := acc.summary
		sSum.Models = sortedKeys(acc.models)
		sSum.ProviderNames = sortedKeys(acc.providers)
		if acc.ttftCnt > 0 {
			avg := acc.ttftSum / float64(acc.ttftCnt)
			sSum.AvgTTFTMS = &avg
		}
		all = append(all, sSum)
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].LastAt.Equal(all[j].LastAt) {
			return all[i].LastAt.After(all[j].LastAt)
		}
		return all[i].SessionID > all[j].SessionID
	})
	page := SessionsPage{Items: []SessionSummary{}, Total: len(all), Offset: q.Offset, Limit: q.Limit, Status: s.statusLocked()}
	if q.Offset < len(all) {
		end := q.Offset + q.Limit
		if end > len(all) {
			end = len(all)
		}
		page.Items = append(page.Items, all[q.Offset:end]...)
	}
	return page
}

// SessionDetail returns summary and chronological turns for a specific SessionID.
func (s *Store) SessionDetail(sessionID string) (SessionDetail, bool) {
	if sessionID == "" {
		return SessionDetail{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	var records []Record
	models, providers := map[string]bool{}, map[string]bool{}
	var sum SessionSummary
	var ttftSum float64
	var ttftCnt int
	for _, item := range s.records {
		r := item.record
		if r.SessionID != sessionID {
			continue
		}
		if len(records) == 0 {
			sum = SessionSummary{SessionID: sessionID, ClientID: r.ClientID, StartedAt: r.StartedAt, LastAt: r.FinishedAt}
		}
		if sum.ClientID == "" {
			sum.ClientID = r.ClientID
		}
		if r.StartedAt.Before(sum.StartedAt) {
			sum.StartedAt = r.StartedAt
		}
		if !r.FinishedAt.Before(sum.LastAt) {
			sum.LastAt = r.FinishedAt
			if r.PublicModel != "" {
				sum.PrimaryModel = r.PublicModel
			}
		}
		if r.PublicModel != "" {
			models[r.PublicModel] = true
		}
		if r.ProviderName != "" {
			providers[r.ProviderName] = true
		} else if r.ProviderID != "" {
			providers[r.ProviderID] = true
		}
		sum.Turns++
		sum.ToolCalls += r.ToolCalls
		if r.Bridged {
			sum.BridgedCount++
		}
		if r.Outcome == "failed" || r.Outcome == "rejected" {
			sum.ErrorCount++
		}
		if r.Tokens != nil {
			sum.InputTokens = saturatingAdd(sum.InputTokens, r.Tokens.Input)
			sum.CacheReadTokens = saturatingAdd(sum.CacheReadTokens, r.Tokens.CacheRead)
			sum.OutputTokens = saturatingAdd(sum.OutputTokens, r.Tokens.Output)
			sum.TotalTokens = saturatingAdd(sum.TotalTokens, r.Tokens.Total)
		}
		if r.TTFTMS != nil {
			ttftSum += *r.TTFTMS
			ttftCnt++
		}
		addCost(&sum.CostByCurrency, r.CostMicros, r.Currency)
		records = append(records, cloneRecord(r))
	}
	if len(records) == 0 {
		return SessionDetail{}, false
	}
	sum.Models = sortedKeys(models)
	sum.ProviderNames = sortedKeys(providers)
	if ttftCnt > 0 {
		avg := ttftSum / float64(ttftCnt)
		sum.AvgTTFTMS = &avg
	}
	return SessionDetail{Summary: sum, Records: records}, true
}
