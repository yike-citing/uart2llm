package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"uart2llm/internal/config"
)

const (
	providerCatalogTimeout  = 20 * time.Second
	providerCatalogMaxBytes = 1 << 20
	providerCatalogMaxItems = config.MaxModelMappings
)

// CatalogError carries a safe local status without exposing an upstream body.
type CatalogError struct {
	Status int
	Err    error
}

func (e *CatalogError) Error() string { return e.Err.Error() }
func (e *CatalogError) Unwrap() error { return e.Err }

// FetchProviderModels loads one saved provider's OpenAI-compatible catalog
// through the ESP32 tunnel. It does not read or modify discovery state.
func (g *Gateway) FetchProviderModels(ctx context.Context, cfg config.Host, provider config.Provider) ([]string, string, error) {
	if provider.ID == "" {
		return nil, "", &CatalogError{Status: http.StatusBadRequest, Err: errors.New("provider is not configured")}
	}
	if g.ProviderKey == nil {
		return nil, "", &CatalogError{Status: http.StatusServiceUnavailable, Err: errors.New("provider credential store is unavailable")}
	}
	key, err := g.ProviderKey(provider.CredentialRef)
	if err != nil || strings.TrimSpace(key) == "" {
		return nil, "", &CatalogError{Status: http.StatusBadRequest, Err: errors.New("provider credential is not configured")}
	}
	if g.UserPaused() || g.maintenance.Load() {
		return nil, "", &CatalogError{Status: http.StatusServiceUnavailable, Err: errors.New("gateway is paused for configuration or maintenance")}
	}
	for {
		active := g.active.Load()
		if active >= int32(cfg.MaxConcurrent) {
			return nil, "", &CatalogError{Status: http.StatusServiceUnavailable, Err: errors.New("all upstream request slots are occupied")}
		}
		if g.active.CompareAndSwap(active, active+1) {
			break
		}
	}
	defer g.active.Add(-1)
	if g.UserPaused() || g.maintenance.Load() {
		return nil, "", &CatalogError{Status: http.StatusServiceUnavailable, Err: errors.New("gateway is paused for configuration or maintenance")}
	}

	round, cancel := context.WithTimeout(ctx, providerCatalogTimeout)
	defer cancel()
	target, err := url.Parse(provider.BaseURL)
	if err != nil || target.Scheme != "https" {
		return nil, "", &CatalogError{Status: http.StatusBadRequest, Err: errors.New("provider base URL is invalid")}
	}
	protocol := provider.NativeProtocol()
	basePath := strings.TrimRight(target.Path, "/")
	baseEscaped := strings.TrimRight(target.EscapedPath(), "/")
	if protocol == "anthropic" {
		basePath, baseEscaped = anthropicV1Base(basePath, baseEscaped)
	}
	target.Path = basePath + "/models"
	target.RawPath, target.RawQuery, target.Fragment = "", "", ""
	if protocol == "anthropic" && baseEscaped != basePath {
		target.RawPath = baseEscaped + "/models"
	}
	if protocol == "anthropic" {
		query := target.Query()
		query.Set("limit", "100")
		target.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(round, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, "", &CatalogError{Status: http.StatusBadRequest, Err: errors.New("provider catalog request is invalid")}
	}
	req.Header.Set("Accept", "application/json")
	if protocol == "anthropic" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for name, value := range provider.Headers {
		req.Header.Set(name, value)
	}

	connectTimeout := boundedDuration(time.Duration(cfg.ConnectTimeout)*time.Second, 10*time.Second)
	headerTimeout := boundedDuration(time.Duration(provider.TimeoutSeconds)*time.Second, 15*time.Second)
	idleTimeout := boundedDuration(time.Duration(cfg.IdleTimeout)*time.Second, 15*time.Second)
	newTransport := func() (*http.Transport, *requestConnections) {
		connections := newRequestConnections(g.Dialer, connectTimeout, idleTimeout)
		transport := &http.Transport{
			Proxy: nil, DisableKeepAlives: true, DisableCompression: true,
			ForceAttemptHTTP2: false, MaxConnsPerHost: 1,
			MaxResponseHeaderBytes: 32 << 10, ResponseHeaderTimeout: headerTimeout,
			TLSHandshakeTimeout: connectTimeout, TLSClientConfig: g.TLSConfig,
			DialContext: connections.dial,
		}
		return transport, connections
	}
	transport, connections := newTransport()
	defer func() { transport.CloseIdleConnections(); connections.close() }()
	response, err := transport.RoundTrip(req)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(round.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		return nil, "", &CatalogError{Status: status, Err: errors.New("provider catalog request failed")}
	}
	selectedPath := target.Path
	var prefetchedBody []byte
	if protocol == "openai" && strings.TrimRight(target.Path, "/") == "/models" {
		bodyClosed := false
		needsFallback := response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed
		if !needsFallback && response.StatusCode >= 200 && response.StatusCode < 300 {
			contentType := strings.ToLower(response.Header.Get("Content-Type"))
			if strings.Contains(contentType, "text/html") {
				needsFallback = true
			} else if response.ContentLength <= int64(providerCatalogMaxBytes) {
				body, readErr := io.ReadAll(io.LimitReader(response.Body, int64(providerCatalogMaxBytes)+1))
				response.Body.Close()
				bodyClosed = true
				if readErr == nil && int64(len(body)) <= int64(providerCatalogMaxBytes) {
					if !hasModelListArray(body) {
						needsFallback = true
					} else {
						prefetchedBody = body
					}
				} else {
					return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog response is too large or unreadable")}
				}
			}
		}
		if needsFallback {
			if !bodyClosed {
				response.Body.Close()
			}
			transport.CloseIdleConnections()
			connections.close()
			transport, connections = newTransport()
			target.Path = "/v1/models"
			fallback, requestErr := http.NewRequestWithContext(round, http.MethodGet, target.String(), nil)
			if requestErr != nil {
				return nil, "", &CatalogError{Status: http.StatusBadRequest, Err: errors.New("provider catalog request is invalid")}
			}
			fallback.Header = req.Header.Clone()
			response, err = transport.RoundTrip(fallback)
			if err != nil {
				status := http.StatusBadGateway
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(round.Err(), context.DeadlineExceeded) {
					status = http.StatusGatewayTimeout
				}
				return nil, "", &CatalogError{Status: status, Err: errors.New("provider catalog request failed")}
			}
			selectedPath = target.Path
		}
	}
	models := make([]string, 0)
	seen := make(map[string]bool)
	seenCursors := make(map[string]bool)
	afterID := ""
	bytesUsed := int64(0)
	pages := 0
	for {
		pages++
		if pages > providerCatalogMaxItems {
			response.Body.Close()
			return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog pagination exceeded limit")}
		}
		var body []byte
		if len(prefetchedBody) > 0 && pages == 1 {
			body = prefetchedBody
			bytesUsed += int64(len(body))
		} else {
			if response == nil {
				return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog response missing")}
			}
			if response.StatusCode < 200 || response.StatusCode >= 300 {
				response.Body.Close()
				return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: fmt.Errorf("provider catalog returned HTTP %d", response.StatusCode)}
			}
			if response.ContentLength > int64(providerCatalogMaxBytes) {
				response.Body.Close()
				return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog response is too large")}
			}
			remaining := int64(providerCatalogMaxBytes) - bytesUsed
			if remaining <= 0 {
				response.Body.Close()
				return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog response is too large")}
			}
			var readErr error
			body, readErr = io.ReadAll(io.LimitReader(response.Body, remaining+1))
			response.Body.Close()
			if readErr != nil || int64(len(body)) > remaining {
				return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog response could not be read")}
			}
			bytesUsed += int64(len(body))
		}
		var envelope struct {
			Data    json.RawMessage `json:"data"`
			HasMore bool            `json:"has_more"`
			LastID  string          `json:"last_id"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil || len(envelope.Data) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Data), []byte("null")) {
			return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog response is not a model-list envelope")}
		}
		var data []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(envelope.Data, &data); err != nil {
			return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog data must be an array")}
		}
		for _, item := range data {
			id := strings.TrimSpace(item.ID)
			if id == "" || len(id) > 256 || strings.ContainsAny(id, "\r\n") {
				return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog contains an invalid model id")}
			}
			if !seen[id] {
				if len(models) >= providerCatalogMaxItems {
					return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: fmt.Errorf("provider catalog exceeds the %d-model mapping limit", providerCatalogMaxItems)}
				}
				seen[id] = true
				models = append(models, id)
			}
		}
		if protocol != "anthropic" || !envelope.HasMore {
			break
		}
		if envelope.LastID == "" || envelope.LastID == afterID || seenCursors[envelope.LastID] {
			return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog pagination cursor is invalid")}
		}
		seenCursors[envelope.LastID] = true
		afterID = envelope.LastID
		transport.CloseIdleConnections()
		connections.close()
		transport, connections = newTransport()
		target, _ = url.Parse(provider.BaseURL)
		basePath = strings.TrimRight(target.Path, "/")
		baseEscaped = strings.TrimRight(target.EscapedPath(), "/")
		basePath, baseEscaped = anthropicV1Base(basePath, baseEscaped)
		target.Path, target.RawPath, target.Fragment = basePath+"/models", "", ""
		if baseEscaped != basePath {
			target.RawPath = baseEscaped + "/models"
		}
		query := target.Query()
		query.Set("limit", "100")
		query.Set("after_id", afterID)
		target.RawQuery = query.Encode()
		req, _ = http.NewRequestWithContext(round, http.MethodGet, target.String(), nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
		for name, value := range provider.Headers {
			req.Header.Set(name, value)
		}
		response, err = transport.RoundTrip(req)
		if err != nil {
			return nil, "", &CatalogError{Status: http.StatusBadGateway, Err: errors.New("provider catalog request failed")}
		}
	}
	sort.Strings(models)
	return models, selectedPath, nil
}

func boundedDuration(value, maximum time.Duration) time.Duration {
	if value <= 0 || value > maximum {
		return maximum
	}
	return value
}

func hasModelListArray(body []byte) bool {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || len(envelope.Data) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Data), []byte("null")) {
		return false
	}
	var data []struct {
		ID string `json:"id"`
	}
	return json.Unmarshal(envelope.Data, &data) == nil
}
