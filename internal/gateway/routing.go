package gateway

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"uart2llm/internal/config"
)

type Protocol string

const (
	ProtocolChat      Protocol = "chat"
	ProtocolResponses Protocol = "responses"
	ProtocolAnthropic Protocol = "anthropic"
)

type route struct {
	protocol    Protocol
	upstream    string
	generation  bool
	pathAllowed bool
}

func routeRequest(method, path string) (route, bool, bool) {
	if r, matched, allowed := routeResponses(method, path); matched {
		return r, true, allowed
	}
	if r, matched, allowed := routeAnthropic(method, path); matched {
		return r, true, allowed
	}
	if r, matched, allowed := routeChat(method, path); matched {
		return r, true, allowed
	}
	return route{}, false, false
}

func routeResponses(method, path string) (route, bool, bool) {
	r := route{protocol: ProtocolResponses}
	switch path {
	case "/v1/responses":
		r.upstream, r.generation, r.pathAllowed = "/responses", method == http.MethodPost, true
		return r, true, method == http.MethodPost
	case "/v1/responses/compact":
		r.upstream, r.generation, r.pathAllowed = "/responses/compact", method == http.MethodPost, true
		return r, true, method == http.MethodPost
	case "/v1/responses/input_tokens":
		r.upstream, r.pathAllowed = "/responses/input_tokens", true
		return r, true, method == http.MethodPost
	}
	const prefix = "/v1/responses/"
	if !strings.HasPrefix(path, prefix) {
		return route{}, false, false
	}
	tail := strings.TrimPrefix(path, prefix)
	parts := strings.Split(tail, "/")
	if parts[0] == "" {
		return r, true, false
	}
	r.upstream = "/responses/" + tail
	if len(parts) == 1 {
		r.pathAllowed = true
		return r, true, method == http.MethodGet || method == http.MethodDelete
	}
	if len(parts) == 2 && parts[1] == "cancel" {
		r.pathAllowed = true
		return r, true, method == http.MethodPost
	}
	if len(parts) == 2 && parts[1] == "input_items" {
		r.pathAllowed = true
		return r, true, method == http.MethodGet
	}
	return r, true, false
}

func routeAnthropic(method, path string) (route, bool, bool) {
	r := route{protocol: ProtocolAnthropic}
	canonical := strings.HasPrefix(path, "/anthropic/v1/")
	alias := strings.HasPrefix(path, "/v1/messages")
	if !canonical && !alias {
		return route{}, false, false
	}
	var tail string
	if canonical {
		tail = strings.TrimPrefix(path, "/anthropic/v1")
	} else {
		tail = strings.TrimPrefix(path, "/v1")
	}
	r.upstream = tail
	switch tail {
	case "/messages":
		r.generation, r.pathAllowed = method == http.MethodPost, true
		return r, true, method == http.MethodPost
	case "/messages/count_tokens":
		r.pathAllowed = true
		return r, true, method == http.MethodPost
	}
	if alias {
		return r, true, false
	}
	if tail == "/models" {
		r.pathAllowed = true
		return r, true, method == http.MethodGet
	}
	if strings.HasPrefix(tail, "/models/") && singleSegment(strings.TrimPrefix(tail, "/models/")) {
		r.pathAllowed = true
		return r, true, method == http.MethodGet
	}
	if tail == "/files" {
		r.pathAllowed = true
		return r, true, method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(tail, "/files/") {
		parts := strings.Split(strings.TrimPrefix(tail, "/files/"), "/")
		if len(parts) == 1 && parts[0] != "" {
			r.pathAllowed = true
			return r, true, method == http.MethodGet || method == http.MethodDelete
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "content" {
			r.pathAllowed = true
			return r, true, method == http.MethodGet
		}
	}
	return r, true, false
}

func routeChat(method, path string) (route, bool, bool) {
	r := route{protocol: ProtocolChat, upstream: path, generation: method == http.MethodPost && path == "/v1/chat/completions"}
	// Preserve the established Chat/files/models/jobs contract exactly. These
	// families predate the native protocol registry and intentionally allow
	// provider-defined methods and resource subpaths within the family boundary.
	for _, prefix := range []string{"/v1/chat/completions", "/v1/fine_tuning/jobs", "/v1/files", "/v1/models"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			r.pathAllowed = true
			return r, true, true
		}
	}
	return route{}, false, false
}

func singleSegment(value string) bool { return value != "" && !strings.Contains(value, "/") }

func protocolEnabled(cfg config.Host, protocol Protocol) bool {
	switch protocol {
	case ProtocolResponses:
		return cfg.OpenAIUnified || cfg.ResponsesEnabled
	case ProtocolAnthropic:
		return cfg.AnthropicEnabled
	default:
		return true
	}
}

func localAuthorized(r *http.Request, token string, protocol Protocol) bool {
	if protocol != ProtocolAnthropic {
		return Authorized(r.Header.Get("Authorization"), token)
	}
	bearer, apiKey := r.Header.Get("Authorization"), r.Header.Get("x-api-key")
	if bearer == "" && apiKey == "" {
		return false
	}
	if bearer != "" && !Authorized(bearer, token) {
		return false
	}
	return apiKey == "" || (token != "" && subtle.ConstantTimeCompare([]byte(apiKey), []byte(token)) == 1)
}
