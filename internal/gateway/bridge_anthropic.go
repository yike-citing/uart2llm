package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"uart2llm/internal/config"
)

type anthropicMessageReq struct {
	Model         string            `json:"model"`
	System        json.RawMessage   `json:"system,omitempty"`
	Messages      []anthropicMsg    `json:"messages"`
	MaxTokens     int               `json:"max_tokens,omitempty"`
	Temperature   *float64          `json:"temperature,omitempty"`
	TopP          *float64          `json:"top_p,omitempty"`
	StopSequences []string          `json:"stop_sequences,omitempty"`
	Stream        bool              `json:"stream,omitempty"`
	Tools         []anthropicTool   `json:"tools,omitempty"`
	ToolChoice    json.RawMessage   `json:"tool_choice,omitempty"`
	Thinking      json.RawMessage   `json:"thinking,omitempty"`
	Metadata      map[string]any    `json:"metadata,omitempty"`
}

type anthropicMsg struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Source    *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	} `json:"source,omitempty"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

func (g *Gateway) serveBridgedAnthropic(
	w http.ResponseWriter,
	r *http.Request,
	cfg config.Host,
	selected route,
	provider config.Provider,
	upstreamModel string,
	publicModel string,
	key string,
	target *url.URL,
	discoveredPath string,
	tr *http.Transport,
	o *observation,
	ledger *requestLedger,
) {
	bodyBytes, err := readBoundedRequestBody(r, 2<<20)
	if err != nil {
		status, code := http.StatusBadRequest, "invalid_request"
		if errors.Is(err, errRequestBodyTooLarge) {
			status, code = http.StatusRequestEntityTooLarge, "request_too_large"
		}
		g.writeError(w, ProtocolAnthropic, status, code, err.Error())
		return
	}
	if selected.upstream == "/messages/count_tokens" {
		est := len(bodyBytes) / 4
		if est < 1 {
			est = 1
		}
		o.status = http.StatusOK
		o.terminalSeen = true
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"input_tokens": est})
		return
	}

	var req anthropicMessageReq
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		g.writeError(w, ProtocolAnthropic, http.StatusBadRequest, "invalid_request", "invalid Anthropic JSON request")
		return
	}
	if publicModel == "" {
		publicModel = upstreamModel
	}
	o.generation = true
	o.sse = req.Stream
	o.model = upstreamModel
	if ledger != nil {
		ledger.record.Bridged = true
		ledger.record.Streaming = req.Stream
		ledger.record.MessageTurns = len(req.Messages)
	}

	openAIReq, err := convertAnthropicToOpenAI(req, upstreamModel)
	if err != nil {
		g.writeError(w, ProtocolAnthropic, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	encoded, err := json.Marshal(openAIReq)
	if err != nil {
		g.writeError(w, ProtocolAnthropic, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	upURL := *target
	if discoveredPath != "" {
		upURL.Path = discoveredPath
	} else {
		base := strings.TrimRight(upURL.Path, "/")
		if base == "" {
			upURL.Path = "/v1/chat/completions"
		} else {
			upURL.Path = base + "/chat/completions"
		}
	}
	upURL.RawPath = ""
	upURL.RawQuery = ""

	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, upURL.String(), bytes.NewReader(encoded))
	if err != nil {
		g.writeError(w, ProtocolAnthropic, http.StatusInternalServerError, "invalid_upstream", err.Error())
		return
	}
	upReq.GetBody = nil
	upReq.ContentLength = int64(len(encoded))
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("Authorization", "Bearer "+key)
	if req.Stream {
		upReq.Header.Set("Accept", "text/event-stream")
	} else {
		upReq.Header.Set("Accept", "application/json")
	}
	for name, value := range provider.Headers {
		upReq.Header.Set(name, value)
	}

	o.upstreamAttempted = true
	if ledger != nil {
		ledger.forwarded = true
	}
	g.metrics.attempt(o)

	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(upReq)
	if err != nil {
		g.Failures.Add(1)
		if g.LogFailure != nil {
			g.LogFailure("bridged upstream connection failed before response headers")
		}
		status, code := http.StatusBadGateway, "upstream_transport_error"
		if errors.Is(err, context.DeadlineExceeded) {
			status, code = http.StatusGatewayTimeout, "upstream_timeout"
		}
		g.writeError(w, ProtocolAnthropic, status, code, "upstream connection failed; inspect local diagnostics")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		msg := extractUpstreamErrorMessage(errBytes, resp.Status)
		g.writeError(w, ProtocolAnthropic, resp.StatusCode, "upstream_error", msg)
		return
	}

	if !req.Stream {
		g.writeBridgedJSONResponse(w, resp.Body, publicModel, o, ledger)
		return
	}
	g.streamBridgedSSEResponse(w, resp.Body, publicModel, o, ledger)
}

func convertAnthropicToOpenAI(req anthropicMessageReq, upstreamModel string) (map[string]any, error) {
	messages := make([]map[string]any, 0, len(req.Messages)+1)
	if sys := extractAnthropicSystemText(req.System); sys != "" {
		messages = append(messages, map[string]any{"role": "system", "content": sys})
	}
	for _, msg := range req.Messages {
		converted, err := convertAnthropicMessage(msg)
		if err != nil {
			return nil, err
		}
		messages = append(messages, converted...)
	}

	out := map[string]any{
		"model":    upstreamModel,
		"messages": messages,
		"stream":   req.Stream,
	}
	if req.Stream {
		out["stream_options"] = map[string]any{"include_usage": true}
	}
	if req.MaxTokens > 0 {
		lower := strings.ToLower(upstreamModel)
		if strings.HasPrefix(lower, "o1") || strings.HasPrefix(lower, "o3") || strings.HasPrefix(lower, "o4") || strings.HasPrefix(lower, "gpt-5") {
			out["max_completion_tokens"] = req.MaxTokens
		} else {
			out["max_tokens"] = req.MaxTokens
		}
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if len(req.StopSequences) > 0 {
		out["stop"] = req.StopSequences
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := t.InputSchema
			if len(bytes.TrimSpace(params)) == 0 {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			fn := map[string]any{
				"name":       t.Name,
				"parameters": params,
			}
			if t.Description != "" {
				fn["description"] = t.Description
			}
			tools = append(tools, map[string]any{"type": "function", "function": fn})
		}
		out["tools"] = tools
	}
	if len(bytes.TrimSpace(req.ToolChoice)) > 0 {
		if tc := convertAnthropicToolChoice(req.ToolChoice); tc != nil {
			out["tool_choice"] = tc
		}
	}
	return out, nil
}

func extractAnthropicSystemText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	var blocks []anthropicContentBlock
	if json.Unmarshal(trimmed, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

func convertAnthropicMessage(msg anthropicMsg) ([]map[string]any, error) {
	trimmed := bytes.TrimSpace(msg.Content)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return []map[string]any{{"role": msg.Role, "content": ""}}, nil
	}
	var text string
	if json.Unmarshal(trimmed, &text) == nil {
		return []map[string]any{{"role": msg.Role, "content": text}}, nil
	}
	var blocks []anthropicContentBlock
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return nil, errors.New("unsupported Anthropic message content")
	}

	if msg.Role == "user" {
		var out []map[string]any
		var parts []map[string]any
		var textOnly []string
		hasImage := false
		for _, b := range blocks {
			switch b.Type {
			case "tool_result":
				content := extractToolResultContent(b.Content)
				if b.IsError && !strings.HasPrefix(strings.ToLower(content), "error") {
					if content == "" {
						content = "Tool execution failed"
					} else {
						content = "Error: " + content
					}
				}
				out = append(out, map[string]any{
					"role":         "tool",
					"tool_call_id": b.ToolUseID,
					"content":      content,
				})
			case "text":
				textOnly = append(textOnly, b.Text)
				parts = append(parts, map[string]any{"type": "text", "text": b.Text})
			case "image":
				if b.Source != nil {
					imgURL := b.Source.URL
					if b.Source.Type == "base64" && b.Source.Data != "" {
						mt := b.Source.MediaType
						if mt == "" {
							mt = "image/png"
						}
						imgURL = "data:" + mt + ";base64," + b.Source.Data
					}
					if imgURL != "" {
						hasImage = true
						parts = append(parts, map[string]any{
							"type":      "image_url",
							"image_url": map[string]any{"url": imgURL},
						})
					}
				}
			}
		}
		if len(parts) > 0 {
			if hasImage {
				out = append(out, map[string]any{"role": "user", "content": parts})
			} else {
				out = append(out, map[string]any{"role": "user", "content": strings.Join(textOnly, "\n")})
			}
		}
		if len(out) == 0 {
			out = append(out, map[string]any{"role": "user", "content": ""})
		}
		return out, nil
	}

	// Assistant turn
	var textParts []string
	var toolCalls []map[string]any
	for _, b := range blocks {
		switch b.Type {
		case "text":
			textParts = append(textParts, b.Text)
		case "tool_use":
			args := "{}"
			if len(bytes.TrimSpace(b.Input)) > 0 {
				args = string(bytes.TrimSpace(b.Input))
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":   b.ID,
				"type": "function",
				"function": map[string]any{
					"name":      b.Name,
					"arguments": args,
				},
			})
		}
	}
	assistant := map[string]any{"role": "assistant"}
	if len(textParts) > 0 {
		assistant["content"] = strings.Join(textParts, "")
	} else if len(toolCalls) == 0 {
		assistant["content"] = ""
	} else {
		assistant["content"] = nil
	}
	if len(toolCalls) > 0 {
		assistant["tool_calls"] = toolCalls
	}
	return []map[string]any{assistant}, nil
}

func extractToolResultContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	var blocks []anthropicContentBlock
	if json.Unmarshal(trimmed, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(trimmed)
}

func convertAnthropicToolChoice(raw json.RawMessage) any {
	var tc struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &tc) != nil {
		return nil
	}
	switch tc.Type {
	case "auto":
		return "auto"
	case "any":
		return "required"
	case "none":
		return "none"
	case "tool":
		if tc.Name != "" {
			return map[string]any{"type": "function", "function": map[string]any{"name": tc.Name}}
		}
	}
	return nil
}

func extractUpstreamErrorMessage(body []byte, fallback string) string {
	var envelope struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		if envelope.Error != nil && envelope.Error.Message != "" {
			return envelope.Error.Message
		}
		if envelope.Message != "" {
			return envelope.Message
		}
	}
	if len(bytes.TrimSpace(body)) > 0 && len(body) <= 512 {
		return strings.TrimSpace(string(body))
	}
	return fallback
}

type openAIChatResp struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ToolCalls        []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *openAIUsagePayload `json:"usage"`
}

type openAIUsagePayload struct {
	PromptTokens        uint64 `json:"prompt_tokens"`
	CompletionTokens    uint64 `json:"completion_tokens"`
	TotalTokens         uint64 `json:"total_tokens"`
	PromptTokensDetails *struct {
		CachedTokens uint64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens uint64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func mapStopReason(finishReason string) string {
	switch finishReason {
	case "tool_calls":
		return "tool_use"
	case "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}

func (g *Gateway) writeBridgedJSONResponse(w http.ResponseWriter, body io.Reader, publicModel string, o *observation, ledger *requestLedger) {
	raw, err := io.ReadAll(io.LimitReader(body, 16<<20))
	if err != nil {
		g.writeError(w, ProtocolAnthropic, http.StatusBadGateway, "upstream_transport_error", "failed reading upstream response")
		return
	}
	var resp openAIChatResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		g.writeError(w, ProtocolAnthropic, http.StatusBadGateway, "upstream_invalid_response", "upstream did not return valid chat completion JSON")
		return
	}
	if resp.Model != "" {
		o.model = resp.Model
		o.responseModel = resp.Model
	}
	blocks := make([]map[string]any, 0, 4)
	stopReason := "end_turn"
	if len(resp.Choices) > 0 {
		ch := resp.Choices[0]
		stopReason = mapStopReason(ch.FinishReason)
		thinking := ch.Message.ReasoningContent
		if thinking == "" {
			thinking = ch.Message.Reasoning
		}
		if thinking != "" {
			blocks = append(blocks, map[string]any{"type": "thinking", "thinking": thinking})
		}
		if ch.Message.Content != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": ch.Message.Content})
		}
		for _, tc := range ch.Message.ToolCalls {
			var input any = map[string]any{}
			if strings.TrimSpace(tc.Function.Arguments) != "" {
				var parsed any
				if json.Unmarshal([]byte(tc.Function.Arguments), &parsed) == nil {
					input = parsed
				}
			}
			blocks = append(blocks, map[string]any{
				"type":  "tool_use",
				"id":    tc.ID,
				"name":  tc.Function.Name,
				"input": input,
			})
			if ledger != nil {
				ledger.toolCalls.Add(1)
			}
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": ""})
	}
	var inputTok, cachedTok, outputTok, reasoningTok uint64
	if resp.Usage != nil {
		inputTok = resp.Usage.PromptTokens
		outputTok = resp.Usage.CompletionTokens
		if resp.Usage.PromptTokensDetails != nil {
			cachedTok = resp.Usage.PromptTokensDetails.CachedTokens
		}
		if resp.Usage.CompletionTokensDetails != nil {
			reasoningTok = resp.Usage.CompletionTokensDetails.ReasoningTokens
		}
		fresh := inputTok
		if cachedTok <= fresh {
			fresh -= cachedTok
		} else {
			fresh = 0
		}
		total := resp.Usage.TotalTokens
		if total == 0 {
			total = inputTok + outputTok
		}
		o.setUsage(usage{
			Input:      inputTok,
			FreshInput: fresh,
			CacheRead:  cachedTok,
			Output:     outputTok,
			Reasoning:  reasoningTok,
			Total:      total,
			hasInput:   true,
			hasOutput:  true,
		})
	}
	o.markFirstOutput()
	o.status = http.StatusOK
	msgID := resp.ID
	if msgID == "" {
		msgID = fmt.Sprintf("msg_%d", time.Now().UnixNano())
	}
	freshInput := inputTok
	if cachedTok <= freshInput {
		freshInput -= cachedTok
	}
	out := map[string]any{
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"model":         publicModel,
		"content":       blocks,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":            freshInput,
			"cache_read_input_tokens": cachedTok,
			"output_tokens":           outputTok,
		},
	}
	o.terminalSeen = true
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(out)
}

func writeSSEEvent(w io.Writer, flusher http.Flusher, event string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

func (g *Gateway) streamBridgedSSEResponse(w http.ResponseWriter, body io.Reader, publicModel string, o *observation, ledger *requestLedger) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	msgID := fmt.Sprintf("msg_%d", time.Now().UnixNano())
	started := false
	nextIdx := 0
	activeIdx := -1
	activeKind := ""
	activeToolIdx := -1
	stopReason := "end_turn"
	var finalUsage *openAIUsagePayload
	sawDone := false

	emitStart := func() {
		if started {
			return
		}
		started = true
		_ = writeSSEEvent(w, flusher, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":            msgID,
				"type":          "message",
				"role":          "assistant",
				"content":       []any{},
				"model":         publicModel,
				"stop_reason":   nil,
				"stop_sequence": nil,
				"usage": map[string]any{
					"input_tokens":  0,
					"output_tokens": 0,
				},
			},
		})
	}

	closeActiveBlock := func() {
		if activeIdx >= 0 {
			_ = writeSSEEvent(w, flusher, "content_block_stop", map[string]any{
				"type":  "content_block_stop",
				"index": activeIdx,
			})
			activeIdx = -1
			activeKind = ""
			activeToolIdx = -1
		}
	}

	openBlock := func(kind string, block map[string]any, toolIdx int) {
		emitStart()
		closeActiveBlock()
		activeIdx = nextIdx
		nextIdx++
		activeKind = kind
		activeToolIdx = toolIdx
		_ = writeSSEEvent(w, flusher, "content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         activeIdx,
			"content_block": block,
		})
		o.markFirstOutput()
	}

	reader := bufio.NewReaderSize(body, 32*1024)
	var dataBuf []string
	processEvent := func() bool {
		if len(dataBuf) == 0 {
			return true
		}
		raw := strings.TrimSpace(strings.Join(dataBuf, "\n"))
		dataBuf = dataBuf[:0]
		if raw == "" {
			return true
		}
		if raw == "[DONE]" {
			sawDone = true
			return false
		}
		var chunk struct {
			ID      string `json:"id"`
			Model   string `json:"model"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *openAIUsagePayload `json:"usage"`
		}
		if json.Unmarshal([]byte(raw), &chunk) != nil {
			return true
		}
		if chunk.ID != "" && !started {
			msgID = chunk.ID
		}
		if chunk.Model != "" {
			o.model = chunk.Model
			o.responseModel = chunk.Model
		}
		if chunk.Usage != nil {
			finalUsage = chunk.Usage
		}
		emitStart()
		if len(chunk.Choices) > 0 {
			ch := chunk.Choices[0]
			if ch.FinishReason != "" {
				stopReason = mapStopReason(ch.FinishReason)
			}
			thinking := ch.Delta.ReasoningContent
			if thinking == "" {
				thinking = ch.Delta.Reasoning
			}
			if thinking != "" {
				if activeKind != "thinking" {
					openBlock("thinking", map[string]any{"type": "thinking", "thinking": ""}, -1)
				}
				_ = writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": activeIdx,
					"delta": map[string]any{"type": "thinking_delta", "thinking": thinking},
				})
			}
			if ch.Delta.Content != "" {
				if activeKind != "text" {
					openBlock("text", map[string]any{"type": "text", "text": ""}, -1)
				}
				_ = writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": activeIdx,
					"delta": map[string]any{"type": "text_delta", "text": ch.Delta.Content},
				})
			}
			for _, tc := range ch.Delta.ToolCalls {
				if activeKind != "tool_use" || activeToolIdx != tc.Index {
					id := tc.ID
					if id == "" {
						id = "toolu_" + strconv.Itoa(tc.Index)
					}
					openBlock("tool_use", map[string]any{
						"type":  "tool_use",
						"id":    id,
						"name":  tc.Function.Name,
						"input": map[string]any{},
					}, tc.Index)
					if ledger != nil {
						ledger.toolCalls.Add(1)
					}
				}
				if tc.Function.Arguments != "" {
					_ = writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": activeIdx,
						"delta": map[string]any{"type": "input_json_delta", "partial_json": tc.Function.Arguments},
					})
				}
			}
		}
		return true
	}

	var readErr error
	for {
		line, err := reader.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if !processEvent() {
				break
			}
		} else if strings.HasPrefix(trimmed, "data:") {
			dataBuf = append(dataBuf, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
		}
		if err != nil {
			if len(dataBuf) > 0 {
				processEvent()
			}
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
	}

	if readErr != nil && !sawDone {
		_ = writeSSEEvent(w, flusher, "error", map[string]any{
			"type":  "error",
			"error": map[string]string{"type": "api_error", "message": "upstream stream interrupted"},
		})
		return
	}

	emitStart()
	closeActiveBlock()
	var inputTok, cachedTok, outputTok, reasoningTok uint64
	if finalUsage != nil {
		inputTok = finalUsage.PromptTokens
		outputTok = finalUsage.CompletionTokens
		if finalUsage.PromptTokensDetails != nil {
			cachedTok = finalUsage.PromptTokensDetails.CachedTokens
		}
		if finalUsage.CompletionTokensDetails != nil {
			reasoningTok = finalUsage.CompletionTokensDetails.ReasoningTokens
		}
		fresh := inputTok
		if cachedTok <= fresh {
			fresh -= cachedTok
		} else {
			fresh = 0
		}
		total := finalUsage.TotalTokens
		if total == 0 {
			total = inputTok + outputTok
		}
		o.setUsage(usage{
			Input:      inputTok,
			FreshInput: fresh,
			CacheRead:  cachedTok,
			Output:     outputTok,
			Reasoning:  reasoningTok,
			Total:      total,
			hasInput:   true,
			hasOutput:  true,
		})
	}
	o.markFirstOutput()
	o.status = http.StatusOK
	freshInput := inputTok
	if cachedTok <= freshInput {
		freshInput -= cachedTok
	}
	_ = writeSSEEvent(w, flusher, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
		"usage": map[string]any{
			"input_tokens":            freshInput,
			"cache_read_input_tokens": cachedTok,
			"output_tokens":           outputTok,
		},
	})
	_ = writeSSEEvent(w, flusher, "message_stop", map[string]any{"type": "message_stop"})
	o.terminalSeen = true
}
