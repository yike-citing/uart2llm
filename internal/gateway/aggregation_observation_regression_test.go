package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func aggregationObservationWire(t *testing.T, protocol Protocol, model string, stream bool) string {
	t.Helper()
	encoded, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	switch protocol {
	case ProtocolChat:
		body := fmt.Sprintf(`{"object":"chat.completion","choices":[],"model":%s,"usage":{"prompt_tokens":2,"completion_tokens":1}}`, encoded)
		if stream {
			return "data: " + body + "\n\ndata: [DONE]\n\n"
		}
		return body
	case ProtocolResponses:
		body := fmt.Sprintf(`{"object":"response","status":"completed","model":%s,"usage":{"input_tokens":2,"output_tokens":1}}`, encoded)
		if stream {
			return "event: response.completed\ndata: {\"response\":" + body + "}\n\n"
		}
		return body
	default:
		body := fmt.Sprintf(`{"type":"message","model":%s,"usage":{"input_tokens":2,"output_tokens":1}}`, encoded)
		if stream {
			return "event: message_start\ndata: {\"message\":" + body + "}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		}
		return body
	}
}

func TestAggregationObservationResponseModelBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, model, want string
	}{
		{"legacy-limit", strings.Repeat("m", 128), strings.Repeat("m", 128)},
		{"above-legacy-limit", strings.Repeat("m", 129), strings.Repeat("m", 129)},
		{"ledger-limit", strings.Repeat("m", 512), strings.Repeat("m", 512)},
		{"above-ledger-limit", strings.Repeat("m", 513), ""},
		{"utf8-limit", strings.Repeat("é", 256), strings.Repeat("é", 256)},
		{"utf8-over-limit", strings.Repeat("é", 257), ""},
		{"control-character", "model\tprivate", ""},
		{"newline", "model\nprivate", ""},
	} {
		for _, protocol := range []Protocol{ProtocolChat, ProtocolResponses, ProtocolAnthropic} {
			t.Run(string(protocol)+"/"+tc.name, func(t *testing.T) {
				o := &observation{model: "original-source"}
				b := &usageBody{o: o, protocol: protocol}
				b.metadata([]byte(aggregationObservationWire(t, protocol, tc.model, false)), "")
				if o.responseModel != tc.want {
					t.Errorf("response model bytes=%d want=%d", len(o.responseModel), len(tc.want))
				}
				// The old aggregate key retains its independent 128-byte limit.
				wantLegacy := "original-source"
				if len(tc.model) <= 128 && !strings.ContainsAny(tc.model, "\r\n\x00") {
					wantLegacy = tc.model
				}
				if o.model != wantLegacy {
					t.Errorf("legacy model=%q want=%q", o.model, wantLegacy)
				}
			})
		}
	}
}

func TestAggregationObservationLongModelLedgerAndPassthrough(t *testing.T) {
	for _, tc := range []struct {
		protocol                        Protocol
		path, public, provider, mapping string
	}{
		{ProtocolChat, "/v1/chat/completions", "public-one", "oa-one", "mapping-one"},
		{ProtocolResponses, "/v1/responses", "public-two", "oa-two", "mapping-two"},
		{ProtocolAnthropic, "/anthropic/v1/messages", "public-anth", "anth", "mapping-anth"},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream-%t", tc.protocol, stream), func(t *testing.T) {
				model := strings.Repeat("é", 256) // 512 UTF-8 bytes, not characters.
				wire := aggregationObservationWire(t, tc.protocol, model, stream)
				var calls atomic.Int32
				g := mappedLedgerGateway(t, func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodPost {
						w.WriteHeader(404)
						return
					}
					calls.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
					kind := "application/json"
					if stream {
						kind = "text/event-stream"
					}
					w.Header().Set("Content-Type", kind)
					_, _ = io.WriteString(w, wire)
				})
				r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(fmt.Sprintf(`{"model":%q,"stream":%t}`, tc.public, stream)))
				r.Header.Set("Authorization", "Bearer codex-local-secret")
				w := httptest.NewRecorder()
				g.ServeHTTP(w, r)
				if w.Code != 200 || w.Body.String() != wire || calls.Load() != 1 {
					t.Fatalf("status=%d preserved=%t calls=%d", w.Code, w.Body.String() == wire, calls.Load())
				}
				page := g.UsageLedger.Records(ledgerAllQuery())
				if page.Total != 1 {
					t.Fatalf("settlement count=%d", page.Total)
				}
				rec := page.Items[0]
				if rec.ResponseModel != model || rec.PublicModel != tc.public || rec.SourceModel != "same-source" || rec.ProviderID != tc.provider || rec.MappingID != tc.mapping || rec.ClientID != "codex" || rec.ConfigRevision != 71 || rec.Outcome != "succeeded" || rec.Tokens == nil || rec.Tokens.Total != 3 {
					t.Fatalf("record=%+v", rec)
				}
				stats := g.Statistics()
				if stats.LastModel != tc.public || stats.LastSourceModel != "same-source" || stats.Succeeded != 1 {
					t.Fatalf("legacy aggregate key changed: %+v", stats)
				}
			})
		}
	}
}

func TestAggregationObservationModelKeepsContextBounds(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream-%t", stream), func(t *testing.T) {
			wire := `{"status":"completed","model":"` + strings.Repeat("m", 512) + `","padding":"` + strings.Repeat("p", 256*1024) + `"}`
			if stream {
				wire = "event: response.completed\ndata: " + wire + "\n\n"
			}
			o := &observation{generation: true, protocol: ProtocolResponses, status: 200}
			b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(wire)), o: o, protocol: ProtocolResponses, sse: stream}
			out, err := io.ReadAll(b)
			if err != nil || string(out) != wire {
				t.Fatal("bounded observation changed passthrough", err)
			}
			success, unknown := o.outcome(false)
			if o.responseModel != "" || o.terminalSeen || success || !unknown {
				t.Fatalf("oversized context observed: model=%q terminal=%t success=%t unknown=%t", o.responseModel, o.terminalSeen, success, unknown)
			}
		})
	}
}

func TestAggregationObservationRedirectGenerationSettlement(t *testing.T) {
	for _, tc := range []struct {
		protocol     Protocol
		path, public string
	}{
		{ProtocolChat, "/v1/chat/completions", "public-one"},
		{ProtocolResponses, "/v1/responses", "public-two"},
		{ProtocolAnthropic, "/v1/messages", "public-anth"},
	} {
		for _, status := range []int{301, 302, 303, 304, 307, 308} {
			t.Run(fmt.Sprintf("%s/%d", tc.protocol, status), func(t *testing.T) {
				var calls, redirected atomic.Int32
				const location = "/redirected-paid-generation"
				wire := aggregationObservationWire(t, tc.protocol, "claimed-complete", false)
				if status == http.StatusNotModified {
					wire = "" // net/http suppresses 304 response bodies.
				}
				g := mappedLedgerGateway(t, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == location {
						redirected.Add(1)
					}
					if r.Method != http.MethodPost {
						w.WriteHeader(404)
						return
					}
					calls.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Location", "https://"+r.Host+location)
					w.Header().Set("Retry-After", "3")
					w.WriteHeader(status)
					_, _ = io.WriteString(w, wire)
				})
				r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(fmt.Sprintf(`{"model":%q}`, tc.public)))
				r.Header.Set("Authorization", "Bearer codex-local-secret")
				w := httptest.NewRecorder()
				g.ServeHTTP(w, r)
				if w.Code != status || w.Body.String() != wire || !strings.HasSuffix(w.Header().Get("Location"), location) || w.Header().Get("Retry-After") != "3" || calls.Load() != 1 || redirected.Load() != 0 {
					t.Fatalf("status=%d preserved=%t headers=%v calls=%d redirected=%d", w.Code, w.Body.String() == wire, w.Header(), calls.Load(), redirected.Load())
				}
				page := g.UsageLedger.Records(ledgerAllQuery())
				if page.Total != 1 {
					t.Fatalf("settlement count=%d", page.Total)
				}
				rec := page.Items[0]
				if rec.Outcome != "unknown" || rec.HTTPStatus != status || rec.Tokens != nil || rec.ErrorCode != "" {
					t.Errorf("redirect ledger=%+v", rec)
				}
				stats := g.Statistics()
				p := stats.Protocols[string(tc.protocol)]
				if stats.Completed != 1 || stats.Succeeded != 0 || stats.Failed != 0 || stats.OutcomeUnknown != 1 || p.Completed != 1 || p.Succeeded != 0 || p.Failed != 0 || p.OutcomeUnknown != 1 {
					t.Errorf("redirect metrics: succeeded=%d failed=%d unknown=%d protocol=%+v", stats.Succeeded, stats.Failed, stats.OutcomeUnknown, p)
				}
				now := time.Now().UTC()
				u := g.Usage(UsageQuery{Period: "live", Start: now.Add(-time.Minute), End: now.Add(time.Second)})
				if u.Succeeded != 0 || u.Failed != 0 || u.OutcomeUnknown != 1 {
					t.Errorf("redirect time-series=%+v", u)
				}
			})
		}
	}
}

func TestAggregationObservationRedirectOutcomePrecedence(t *testing.T) {
	for _, protocol := range []Protocol{ProtocolChat, ProtocolResponses, ProtocolAnthropic} {
		for _, tc := range []struct {
			name                        string
			change                      func(*observation)
			cancelled, success, unknown bool
		}{
			{"no-terminal", func(*observation) {}, false, false, true},
			{"claimed-terminal", func(o *observation) { o.terminalSeen = true }, false, false, true},
			{"failed-terminal", func(o *observation) { o.terminalFailure = true }, false, false, false},
			{"incomplete-terminal", func(o *observation) { o.terminalIncomplete = true }, false, false, false},
			{"stream-error", func(o *observation) { o.streamError = true }, false, false, false},
			{"handler-error", func(o *observation) { o.handlerFailure = true }, false, false, false},
			{"cancelled", func(*observation) {}, true, false, false},
			{"resource-redirect", func(o *observation) { o.generation = false }, false, true, false},
		} {
			t.Run(string(protocol)+"/"+tc.name, func(t *testing.T) {
				o := &observation{protocol: protocol, generation: true, status: http.StatusTemporaryRedirect}
				tc.change(o)
				success, unknown := o.outcome(tc.cancelled)
				if success != tc.success || unknown != tc.unknown {
					t.Fatalf("success=%t unknown=%t want=%t,%t", success, unknown, tc.success, tc.unknown)
				}
			})
		}
	}
}
