package admin

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"uart2llm/internal/usage"
)

func boundedFilter(value string, maximum int) bool {
	return len(value) <= maximum && utf8.ValidString(value) && strings.TrimSpace(value) == value &&
		!strings.ContainsFunc(value, unicode.IsControl)
}

func parseLedgerQuery(values url.Values, now time.Time) (usage.Query, error) {
	q := usage.Query{End: now.UTC(), Limit: 50, GroupBy: "provider"}
	allowed := map[string]bool{"start": true, "end": true, "provider_id": true, "model": true,
		"client_id": true, "protocol": true, "outcome": true, "group_by": true, "offset": true, "limit": true}
	for key, value := range values {
		if !allowed[key] || len(value) != 1 || value[0] == "" {
			return q, errors.New("unknown, duplicate or empty usage query parameter")
		}
	}
	for _, field := range []struct {
		name string
		dest *time.Time
	}{{"end", &q.End}, {"start", &q.Start}} {
		if value := values.Get(field.name); value != "" {
			parsed, err := time.Parse(time.RFC3339Nano, value)
			_, offset := parsed.Zone()
			if err != nil || offset != 0 || parsed.IsZero() {
				return q, fmt.Errorf("%s must be an RFC3339 UTC timestamp", field.name)
			}
			*field.dest = parsed.UTC()
		}
	}
	if values.Get("start") == "" {
		q.Start = q.End.Add(-24 * time.Hour)
	}
	if !q.Start.Before(q.End) || q.End.Sub(q.Start) > 31*24*time.Hour {
		return q, errors.New("usage range must be increasing and at most 31 days")
	}
	q.ProviderID, q.PublicModel, q.ClientID = values.Get("provider_id"), values.Get("model"), values.Get("client_id")
	if !boundedFilter(q.ProviderID, 64) || !boundedFilter(q.PublicModel, 256) || !boundedFilter(q.ClientID, 64) {
		return q, errors.New("invalid usage filter")
	}
	q.Protocol, q.Outcome = values.Get("protocol"), values.Get("outcome")
	if q.Protocol != "" && q.Protocol != "chat" && q.Protocol != "responses" && q.Protocol != "anthropic" {
		return q, errors.New("protocol must be chat, responses or anthropic")
	}
	switch q.Outcome {
	case "", "succeeded", "failed", "unknown", "cancelled", "rejected":
	default:
		return q, errors.New("invalid usage outcome")
	}
	if value := values.Get("group_by"); value != "" {
		q.GroupBy = value
	}
	switch q.GroupBy {
	case "provider", "model", "client", "protocol":
	default:
		return q, errors.New("group_by must be provider, model, client or protocol")
	}
	for _, field := range []struct {
		name string
		dest *int
	}{{"offset", &q.Offset}, {"limit", &q.Limit}} {
		if value := values.Get(field.name); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || (field.name == "limit" && (n < 1 || n > 100)) {
				return q, fmt.Errorf("invalid usage %s", field.name)
			}
			*field.dest = n
		}
	}
	return q, nil
}

func parseSeriesQuery(values url.Values, now time.Time) (usage.Query, string, error) {
	bucket := values.Get("bucket")
	if bucket != "" && bucket != "minute" && bucket != "hour" && bucket != "day" {
		return usage.Query{}, "", errors.New("bucket must be minute, hour or day")
	}
	if values.Has("bucket") {
		if len(values["bucket"]) != 1 || values.Get("bucket") == "" {
			return usage.Query{}, "", errors.New("invalid bucket query parameter")
		}
		cloned := make(url.Values, len(values))
		for k, v := range values {
			if k != "bucket" {
				cloned[k] = v
			}
		}
		values = cloned
	}
	q, err := parseLedgerQuery(values, now)
	return q, bucket, err
}
