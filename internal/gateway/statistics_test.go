package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type terminalErrorReader struct {
	data []byte
	err  error
	done bool
}

func (r *terminalErrorReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	return copy(p, r.data), r.err
}
func (*terminalErrorReader) Close() error { return nil }

func TestUsageObserverConcurrentCloseDoesNotMutateReaderBuffers(t *testing.T) {
	b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(strings.Repeat("x", 256*1024))), o: &observation{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		p := make([]byte, 1)
		for {
			if _, err := b.Read(p); err != nil {
				return
			}
		}
	}()
	for i := 0; i < 10000; i++ {
		_ = b.Close()
	}
	<-done
}

func TestTerminalBytesReturnedWithCancellationRequireDelivery(t *testing.T) {
	terminal := []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	o := &observation{protocol: ProtocolResponses, generation: true, sse: true, status: 200}
	b := &usageBody{ReadCloser: &terminalErrorReader{data: terminal, err: context.Canceled}, o: o, protocol: ProtocolResponses, sse: true}
	buffer := make([]byte, len(terminal))
	n, err := b.Read(buffer)
	if n != len(terminal) || !errors.Is(err, context.Canceled) || !o.terminalSeen || o.streamError || !o.readCancelled {
		t.Fatalf("terminal+cancel read was not parsed before classification: n=%d err=%v observation=%+v", n, err, o)
	}
	o.responseBytes = o.terminalOffset
	if o.cancelled(http.ErrAbortHandler, context.Canceled) {
		t.Fatal("fully delivered terminal event counted as cancelled")
	}
	o.responseBytes--
	if !o.cancelled(http.ErrAbortHandler, context.Canceled) {
		t.Fatal("partially delivered terminal event counted as successful")
	}
}

func TestTerminalBytesWithRealReadErrorRemainFailure(t *testing.T) {
	terminal := []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	o := &observation{protocol: ProtocolResponses, generation: true, sse: true, status: 200}
	b := &usageBody{ReadCloser: &terminalErrorReader{data: terminal, err: io.ErrUnexpectedEOF}, o: o, protocol: ProtocolResponses, sse: true}
	buffer := make([]byte, len(terminal))
	_, _ = b.Read(buffer)
	o.responseBytes = o.terminalOffset
	if !o.streamError || o.cancelled(nil, nil) {
		t.Fatalf("real read error was converted to cancellation/success: %+v", o)
	}
	g := &Gateway{}
	g.metrics.finish(o, false)
	p := g.Statistics().Protocols["responses"]
	if p.Failed != 1 || p.StreamErrors != 1 || p.Succeeded != 0 {
		t.Fatalf("real read error metrics mismatch: %+v", p)
	}
}

func TestUsageObserverPreservesFragmentedStreamAndCountsLastUsage(t *testing.T) {
	wire := "data: {\"model\":\"real-model\",\"choices\":[{\"delta\":{\"content\":\"金额€\"}}]}\r\n\r\n" +
		"data: {\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n\n" +
		"data: {\n" + "data: \"usage\":{\"prompt_tokens\":5,\"completion_tokens\":3,\"total_tokens\":8,\"prompt_tokens_details\":{\"cached_tokens\":2}}}\n\n" +
		"data: [DONE]\n\n"
	g := &Gateway{}
	o := g.metrics.begin(ProtocolChat, true)
	g.metrics.attempt(o)
	b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(wire)), o: o, protocol: ProtocolChat, sse: true}
	var got bytes.Buffer
	p := make([]byte, 1)
	for {
		n, err := b.Read(p)
		got.Write(p[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if got.String() != wire {
		t.Fatal("stream changed")
	}
	o.status = 200
	g.metrics.finish(o, false)
	s := g.Statistics()
	if s.TotalTokens != 8 || s.PromptTokens != 5 || s.CompletionTokens != 3 || s.CachedTokens != 2 || s.UsageReported != 1 || s.LastModel != "real-model" {
		t.Fatalf("usage mismatch: %+v", s)
	}
}

func observeGeneration(t *testing.T, protocol Protocol, wire string, sse bool) Statistics {
	t.Helper()
	g := &Gateway{}
	o := g.metrics.begin(protocol, true)
	g.metrics.attempt(o)
	o.status, o.sse = 200, sse
	b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(wire)), o: o, protocol: protocol, sse: sse}
	got, err := io.ReadAll(b)
	if err != nil || string(got) != wire {
		t.Fatalf("observer changed bytes or failed: %v", err)
	}
	g.metrics.finish(o, false)
	return g.Statistics()
}

func TestResponsesObserverRequiresTerminalAndCountsCumulativeUsageOnce(t *testing.T) {
	wire := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\",\"model\":\"reasoner\"}}\n\n" +
		"event: vendor.unknown\ndata: {\"extension\":true}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"model\":\"reasoner\",\"usage\":{\"input_tokens\":12,\"output_tokens\":7,\"total_tokens\":19,\"input_tokens_details\":{\"cached_tokens\":4},\"output_tokens_details\":{\"reasoning_tokens\":3}}}}\n\n"
	s := observeGeneration(t, ProtocolResponses, wire, true)
	p := s.Protocols["responses"]
	if p.Succeeded != 1 || p.Failed != 0 || p.UsageReported != 1 || p.InputTokens != 12 || p.FreshInputTokens != 8 || p.CacheReadTokens != 4 || p.OutputTokens != 7 || p.ReasoningTokens != 3 || p.TotalTokens != 19 {
		t.Fatalf("responses metrics mismatch: %+v", p)
	}
}

func TestResponsesObserverDistinguishesErrorIncompleteAndUnobserved(t *testing.T) {
	cases := []struct {
		name, wire                                 string
		wantErrors, wantIncomplete, wantUnobserved uint64
	}{
		{"error", "event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"failed\"}}\n\n", 1, 0, 0},
		{"incomplete", "event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\"}}\n\n", 0, 1, 0},
		{"eof-without-terminal", "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\"}}\n\n", 0, 0, 1},
		{"oversize-terminal", "event: response.completed\ndata: " + strings.Repeat("x", 70000) + "\n\n", 0, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := observeGeneration(t, ProtocolResponses, tc.wire, true).Protocols["responses"]
			wantFailed, wantUnknown := uint64(1), uint64(0)
			if tc.wantUnobserved != 0 {
				wantFailed, wantUnknown = 0, 1
			}
			if p.Succeeded != 0 || p.Failed != wantFailed || p.OutcomeUnknown != wantUnknown || p.StreamErrors != tc.wantErrors || p.StreamIncomplete != tc.wantIncomplete || p.TerminalUnobserved != tc.wantUnobserved {
				t.Fatalf("outcome mismatch: %+v", p)
			}
		})
	}
}

func TestResponsesNonStreamFailureAndCompactionTerminal(t *testing.T) {
	failed := observeGeneration(t, ProtocolResponses, `{"object":"response","status":"failed","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`, false).Protocols["responses"]
	if failed.Succeeded != 0 || failed.StreamErrors != 1 {
		t.Fatalf("failed JSON counted successful: %+v", failed)
	}
	compact := observeGeneration(t, ProtocolResponses, `{"object":"response.compaction","usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`, false).Protocols["responses"]
	if compact.Succeeded != 1 || compact.TerminalUnobserved != 0 || compact.TotalTokens != 5 {
		t.Fatalf("compaction outcome mismatch: %+v", compact)
	}
}

func TestAnthropicObserverMergesAsymmetricCumulativeUsage(t *testing.T) {
	wire := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-test\",\"usage\":{\"input_tokens\":5,\"cache_read_input_tokens\":2,\"cache_creation_input_tokens\":1}}}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n\n" +
		"event: vendor_extension\ndata: {\"usage\":{\"vendor_field\":9}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	p := observeGeneration(t, ProtocolAnthropic, wire, true).Protocols["anthropic"]
	if p.Succeeded != 1 || p.UsageReported != 1 || p.InputTokens != 8 || p.FreshInputTokens != 5 || p.CacheReadTokens != 2 || p.CacheWriteTokens != 1 || p.OutputTokens != 3 || p.TotalTokens != 11 {
		t.Fatalf("anthropic cumulative usage mismatch: %+v", p)
	}
}

func TestStatisticsProtocolSnapshotsAreIndependentAndConcurrentSafe(t *testing.T) {
	g := &Gateway{}
	o := g.metrics.begin(ProtocolChat, false)
	o.status = 200
	g.metrics.finish(o, false)
	first := g.Statistics()
	chat := first.Protocols["chat"]
	chat.Requests = 999
	first.Protocols["chat"] = chat
	if got := g.Statistics().Protocols["chat"].Requests; got != 1 {
		t.Fatalf("caller mutated live protocol statistics: %d", got)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			o := g.metrics.begin(ProtocolResponses, false)
			o.status = 200
			g.metrics.finish(o, false)
		}
	}()
	for i := 0; i < 100; i++ {
		if _, err := json.Marshal(g.Statistics()); err != nil {
			t.Fatal(err)
		}
	}
	<-done
	if got := g.Statistics().Protocols["responses"].Completed; got != 100 {
		t.Fatalf("lost concurrent protocol completions: %d", got)
	}
}
func TestUsageObservationBoundsAndUnknownUsage(t *testing.T) {
	for _, tc := range []struct {
		name, wire string
		sse        bool
		want       bool
	}{
		{"large-json", `{"content":"` + strings.Repeat("x", 300000) + `","usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`, false, false},
		{"large-event-recovery", "data: " + strings.Repeat("x", 100000) + "\n\ndata: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n", true, true},
		{"unknown", `{"usage":{"vendor_field":123}}`, false, false},
		{"negative", `{"usage":{"prompt_tokens":1,"completion_tokens":-2,"total_tokens":3}}`, false, false},
		{"null", `{"usage":{"prompt_tokens":null,"completion_tokens":2,"total_tokens":3}}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &observation{}
			b := &usageBody{ReadCloser: io.NopCloser(strings.NewReader(tc.wire)), o: o, sse: tc.sse}
			got, e := io.ReadAll(b)
			if e != nil || string(got) != tc.wire {
				t.Fatal("body changed")
			}
			if (o.usage != nil) != tc.want {
				t.Fatal("invalid usage coverage")
			}
			if len(b.buffer) > 256*1024 || len(b.event) > 65536 {
				t.Fatal("unbounded observation")
			}
		})
	}
}
func TestGatewayMetricsAndPauseDoNotInterruptExistingStream(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	g, proxy, _ := testGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"model\":\"model\"}\n\n")
		w.(http.Flusher).Flush()
		close(entered)
		<-release
		io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":3,\"total_tokens\":5}}\n\ndata: [DONE]\n\n")
	}))
	response, e := http.DefaultClient.Do(request("POST", proxy.URL+"/v1/chat/completions", strings.NewReader("fixture")))
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	g.SetUserPaused(true)
	r, e := http.DefaultClient.Do(request("GET", proxy.URL+"/v1/models", nil))
	if e != nil {
		t.Fatal(e)
	}
	r.Body.Close()
	if r.StatusCode != 503 {
		t.Fatal("paused request admitted")
	}
	close(release)
	data, e := io.ReadAll(response.Body)
	response.Body.Close()
	if e != nil || !strings.Contains(string(data), "[DONE]") {
		t.Fatal("pause interrupted existing stream")
	}
	deadline := time.Now().Add(time.Second)
	for g.Statistics().Completed < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	s := g.Statistics()
	if s.Succeeded != 1 || s.Rejected != 1 || s.TotalTokens != 5 || s.RequestBytes != 7 || s.ResponseBytes == 0 {
		t.Fatalf("metrics: %+v", s)
	}
	g.SetUserPaused(false)
	if g.UserPaused() {
		t.Fatal("resume failed")
	}
}
