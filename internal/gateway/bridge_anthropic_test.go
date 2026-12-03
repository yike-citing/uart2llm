package gateway

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"uart2llm/internal/config"
)

func TestBridgeAnthropicToOpenAIJSONAndStreaming(t *testing.T) {
	var seenPath, seenAuth string
	var seenBody map[string]any
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &seenBody)
		if stream, _ := seenBody["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"id\":\"chat_1\",\"model\":\"deepseek-chat\",\"choices\":[{\"delta\":{\"reasoning_content\":\"hmm\"}}]}\n\n")
			io.WriteString(w, "data: {\"id\":\"chat_1\",\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
			io.WriteString(w, "data: {\"id\":\"chat_1\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"bash\",\"arguments\":\"{\\\"cmd\\\":\\\"ls\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			io.WriteString(w, "data: {\"id\":\"chat_1\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15,\"prompt_tokens_details\":{\"cached_tokens\":4}}}\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"chat_2","model":"deepseek-chat","choices":[{"finish_reason":"stop","message":{"content":"ok"}}],"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11}}`)
	}))
	defer up.Close()
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	providers := []config.Provider{{
		ID: "ds", DisplayName: "DeepSeek", BaseURL: up.URL + "/v1", Protocol: "openai", CredentialRef: "ds-key", Enabled: true,
	}}
	mappings := []config.ModelMapping{{
		ID: "map-ds", SourceProvider: "ds", SourceModel: "deepseek-chat", DownstreamModel: "claude-sonnet-alias", Enabled: true,
	}}
	cfg := config.Default()
	cfg.Providers, cfg.ModelMappings = &providers, &mappings
	g := &Gateway{
		Config:      func() config.Host { return cfg },
		Dialer:      &testDial{},
		ProviderKey: func(string) (string, error) { return "ds-secret", nil },
		Token:       "local-secret",
		TLSConfig:   &tls.Config{RootCAs: roots},
	}
	proxy := httptest.NewServer(g)
	defer proxy.Close()

	// 1. Streaming bridged request
	reqBody := `{"model":"claude-sonnet-alias","system":"be concise","max_tokens":256,"stream":true,"tools":[{"name":"bash","description":"run","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hi"}]}`
	req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/anthropic/v1/messages", strings.NewReader(reqBody))
	req.Header.Set("x-api-key", "local-secret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || seenPath != "/v1/chat/completions" || seenAuth != "Bearer ds-secret" {
		t.Fatalf("bridge stream failed: status=%d path=%q auth=%q wire=%s", res.StatusCode, seenPath, seenAuth, wire)
	}
	s := string(wire)
	for _, want := range []string{"event: message_start", `"type":"thinking_delta"`, `"type":"text_delta"`, `"type":"tool_use"`, `"type":"input_json_delta"`, `"stop_reason":"tool_use"`, "event: message_stop"} {
		if !strings.Contains(s, want) {
			t.Fatalf("bridged SSE missing %s in:\n%s", want, s)
		}
	}

	// 2. Non-streaming bridged request
	req2, _ := http.NewRequest(http.MethodPost, proxy.URL+"/anthropic/v1/messages", strings.NewReader(`{"model":"claude-sonnet-alias","stream":false,"messages":[{"role":"user","content":"ping"}]}`))
	req2.Header.Set("x-api-key", "local-secret")
	res2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(res2.Body)
	res2.Body.Close()
	if res2.StatusCode != 200 || !strings.Contains(string(body2), `"type":"message"`) || !strings.Contains(string(body2), `"text":"ok"`) {
		t.Fatalf("bridged JSON failed: status=%d body=%s", res2.StatusCode, body2)
	}

	// 3. Token count endpoint
	req3, _ := http.NewRequest(http.MethodPost, proxy.URL+"/anthropic/v1/messages/count_tokens", strings.NewReader(`{"model":"claude-sonnet-alias","messages":[{"role":"user","content":"hello world"}]}`))
	req3.Header.Set("x-api-key", "local-secret")
	res3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	body3, _ := io.ReadAll(res3.Body)
	res3.Body.Close()
	if res3.StatusCode != 200 || !strings.Contains(string(body3), `"input_tokens":`) {
		t.Fatalf("count_tokens failed: status=%d body=%s", res3.StatusCode, body3)
	}
}
