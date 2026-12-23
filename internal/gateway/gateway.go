package gateway

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"uart2llm/internal/config"
	"uart2llm/internal/inspector"
	usageledger "uart2llm/internal/usage"
)

type Dialer interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}

type legacyAnthropicBridgeKey struct{}

// WithLegacyAnthropicBridge marks an internal admin playground request so that
// when no model mappings are configured and Anthropic is disabled in legacy
// single-upstream mode, the gateway bridges the request onto UpstreamURL.
func WithLegacyAnthropicBridge(ctx context.Context) context.Context {
	return context.WithValue(ctx, legacyAnthropicBridgeKey{}, true)
}

func hasLegacyAnthropicBridge(ctx context.Context) bool {
	v, _ := ctx.Value(legacyAnthropicBridgeKey{}).(bool)
	return v
}

var errRequestBodyTooLarge = errors.New("request body exceeds 2097152 bytes")

type Gateway struct {
	Config         func() config.Host
	ConfigRevision func() uint64
	ConfigSnapshot func() (config.Host, uint64)
	Dialer         Dialer
	Key            func() (string, error)
	ResponsesKey   func() (string, error)
	AnthropicKey   func() (string, error)
	// ProviderKey resolves credential references from the OS credential store.
	// It is optional so existing single-upstream installations remain unchanged.
	ProviderKey        func(string) (string, error)
	Token              string
	UsageLedger        *usageledger.Store
	Inspector          *inspector.Store
	ResolveClientToken func(string) (string, bool)
	TLSConfig          *tls.Config
	LogFailure         func(string)
	active             atomic.Int32
	maintenance        atomic.Bool
	Requests, Failures atomic.Uint64
	userPaused         atomic.Bool
	metrics            statistics
	discovery          openAIDiscovery
	automaticWaiter    atomic.Bool
	providerWaiter     atomic.Bool
	discoveryRoundWait time.Duration
	discoveryProbeWait time.Duration
	providerDiscovery  providerDiscoveryCache
	pool               upstreamPool
	queued             atomic.Int32
	queueMu            sync.Mutex
	slotCond           *sync.Cond
}

func (g *Gateway) currentConfigRevision() uint64 {
	if g.ConfigRevision == nil {
		return 0
	}
	return g.ConfigRevision()
}

func (g *Gateway) currentConfigSnapshot() (config.Host, uint64) {
	if g.ConfigSnapshot != nil {
		return g.ConfigSnapshot()
	}
	return g.Config(), g.currentConfigRevision()
}

func (g *Gateway) UserPaused() bool          { return g.userPaused.Load() }
func (g *Gateway) SetUserPaused(paused bool) { g.userPaused.Store(paused) }

func (g *Gateway) Active() int32 { return g.active.Load() }
func (g *Gateway) Pause() bool {
	if !g.maintenance.CompareAndSwap(false, true) {
		return false
	}
	g.pool.closeAll()
	if g.active.Load() != 0 {
		g.maintenance.Store(false)
		return false
	}
	return true
}
func (g *Gateway) Resume() {
	g.maintenance.Store(false)
	g.signalSlotFree()
}
func (g *Gateway) CloseIdleConnections() {
	g.pool.closeAll()
}
func (g *Gateway) signalSlotFree() {
	g.queueMu.Lock()
	if g.slotCond != nil {
		g.slotCond.Broadcast()
	}
	g.queueMu.Unlock()
}
func Authorized(header, token string) bool {
	if token == "" || !strings.HasPrefix(header, "Bearer ") {
		return false
	}
	v := strings.TrimPrefix(header, "Bearer ")
	return subtle.ConstantTimeCompare([]byte(v), []byte(token)) == 1
}
func Allowed(path string) bool {
	_, matched, allowed := routeRequest(http.MethodGet, path)
	return matched && allowed
}
func WriteError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"type": "proxy_error", "code": code, "message": message}})
}
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cfg, revision := g.currentConfigSnapshot()
	route, matched, methodAllowed := routeRequest(r.Method, r.URL.Path)
	if !matched {
		if !g.localAuthorized(r, route.protocol) {
			WriteError(w, 401, "unauthorized", "local API token required")
			return
		}
		WriteError(w, 404, "unsupported_endpoint", "endpoint is outside the supported API families")
		return
	}
	if strings.Contains(r.URL.Path, "\\") || strings.Contains(r.URL.Path, "..") {
		if !g.localAuthorized(r, route.protocol) {
			g.writeError(w, route.protocol, 401, "unauthorized", "local API token required")
		} else {
			g.writeError(w, route.protocol, 404, "unsupported_endpoint", "endpoint is outside the supported API families")
		}
		return
	}
	if r.Method == http.MethodGet && mappedModelsAvailable(cfg, route.protocol, route.upstream) {
		if !g.localAuthorized(r, route.protocol) {
			g.writeError(w, route.protocol, 401, "unauthorized", "local API token required")
			return
		}
		g.writeMappedModels(w, cfg, route.protocol)
		return
	}
	if r.Method == http.MethodGet && mappedModelEndpoint(route, r.URL) && modelMappingsConfigured(cfg) {
		if !g.localAuthorized(r, route.protocol) {
			g.writeError(w, route.protocol, 401, "unauthorized", "local API token required")
			return
		}
		g.writeMappedModel(w, cfg, route.protocol, mappedModelID(route, r.URL))
		return
	}
	if r.Method != http.MethodGet && mappedModelEndpoint(route, r.URL) && modelMappingsConfigured(cfg) {
		if !g.localAuthorized(r, route.protocol) {
			g.writeError(w, route.protocol, 401, "unauthorized", "local API token required")
			return
		}
		g.writeError(w, route.protocol, http.StatusMethodNotAllowed, "mapped_model_resource_unsupported", "mapped model resources support GET only; resource IDs use the legacy service")
		return
	}
	g.serve(w, r, cfg, revision, route, methodAllowed)
}

// ServeModels runs a management model-list check through the same admission,
// TLS and device-dial path as public requests while fixing the selected target.
func (g *Gateway) ServeModels(w http.ResponseWriter, r *http.Request, protocol Protocol) {
	cfg, revision := g.currentConfigSnapshot()
	if mappedModelsAvailable(cfg, protocol, "/models") {
		if !g.localAuthorized(r, protocol) {
			g.writeError(w, protocol, 401, "unauthorized", "local API token required")
			return
		}
		g.writeMappedModels(w, cfg, protocol)
		return
	}
	var path string
	switch protocol {
	case ProtocolChat:
		path = "/v1/models"
	case ProtocolResponses, ProtocolAnthropic:
		path = "/models"
	default:
		WriteError(w, 400, "invalid_protocol", "protocol must be chat, responses or anthropic")
		return
	}
	g.serve(w, r, cfg, revision, route{protocol: protocol, upstream: path, pathAllowed: true}, true)
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, cfg config.Host, revision uint64, selected route, methodAllowed bool) {
	clientID, authenticated := g.resolveLocalClient(r, selected.protocol)
	if !authenticated {
		g.writeError(w, selected.protocol, 401, "unauthorized", "local API token required")
		return
	}
	if clientID == "legacy" && hasLegacyAnthropicBridge(r.Context()) {
		clientID = "web_chat"
	}
	var selectedProvider config.Provider
	var upstreamModel string
	var mapped bool
	var bridged bool
	// Every authenticated request gets one observation and one ledger settlement,
	// including requests rejected before upstream admission for an unsupported
	// path, method or transport.
	o := g.metrics.begin(selected.protocol, selected.generation)
	ledger := g.beginLedger(r, selected, revision, clientID)
	var insp *inspectCapture
	if g.Inspector != nil && g.Inspector.Enabled() {
		insp = newInspectCapture(r, clientID, selected.upstream)
		if r.Body != nil {
			r.Body = &inspectBody{ReadCloser: r.Body, c: insp}
		}
		w = &inspectWriter{ResponseWriter: w, c: insp}
	}
	w = &observedWriter{ResponseWriter: w, o: o}
	var observedKey string
	var observedAlternate bool
	var observedProvider config.Provider
	var observedProviderPath string
	defer func() {
		failure := recover()
		cancelled := o.cancelled(failure, r.Context().Err())
		success, _ := o.outcome(cancelled)
		g.metrics.finish(o, cancelled)
		g.finishLedger(ledger, o, cancelled)
		if insp != nil {
			insp.record(g.Inspector, o, selectedProvider.ID, o.publicModel, upstreamModel, bridged)
		}
		if observedKey != "" && selectedProvider.ID == "" && (selected.protocol == ProtocolChat || selected.protocol == ProtocolResponses) && selected.generation && o.upstreamAttempted {
			g.observeOpenAIRequest(cfg, revision, observedKey, selected.protocol, observedAlternate, o.status, success && o.terminalSeen)
		}
		wireProto := selected.protocol
		if bridged {
			wireProto = ProtocolChat
		}
		if observedKey != "" && observedProvider.ID != "" && selectedProvider.ID != "" && (wireProto == ProtocolChat || wireProto == ProtocolResponses) && selected.generation && o.upstreamAttempted {
			g.observeProviderOpenAIRequest(observedProvider, observedKey, revision, wireProto, observedProviderPath, o.status, success && o.terminalSeen)
			if !success {
				// A failed real request does not replay or switch providers. It may,
				// however, trigger the bounded OPTIONS discovery for the next request.
				g.scheduleProviderDiscovery(context.Background(), cfg, observedProvider, observedKey, revision)
			}
		}
		if failure != nil {
			panic(failure)
		}
	}()
	if !selected.pathAllowed {
		g.writeError(w, selected.protocol, 404, "unsupported_endpoint", "resource is not supported for this protocol")
		return
	}
	if !methodAllowed {
		g.writeError(w, selected.protocol, 405, "unsupported_method", "method is not supported for this endpoint")
		return
	}
	if r.Header.Get("Upgrade") != "" || r.Method == "CONNECT" {
		g.writeError(w, selected.protocol, 400, "unsupported_transport", "HTTP and SSE only")
		return
	}
	automaticDone := g.preemptAutomaticDiscovery()
	providerDone := g.preemptProviderDiscovery()
	if g.UserPaused() {
		o.rejected = true
		w.Header().Set("Retry-After", "1")
		g.writeError(w, selected.protocol, 503, "proxy_paused", "proxy is paused; resume from tray or management")
		return
	}
	if g.maintenance.Load() {
		o.rejected = true
		g.writeError(w, selected.protocol, 503, "maintenance", "device configuration or firmware maintenance in progress")
		return
	}
	if providerDone != nil {
		if !g.providerWaiter.CompareAndSwap(false, true) {
			o.rejected = true
			w.Header().Set("Retry-After", "1")
			g.writeError(w, selected.protocol, 503, "capacity_exceeded", "background discovery is stopping")
			return
		}
		select {
		case <-providerDone:
			g.providerWaiter.Store(false)
		case <-r.Context().Done():
			g.providerWaiter.Store(false)
			o.rejected = true
			return
		case <-time.After(automaticDiscoveryPreemptionTimeout):
			g.providerWaiter.Store(false)
			o.rejected = true
			w.Header().Set("Retry-After", "1")
			g.writeError(w, selected.protocol, 503, "capacity_exceeded", "background discovery is stopping")
			return
		}
	}
	acquired, cancelled, rejectReason := g.acquireSlot(r.Context(), cfg, automaticDone)
	if !acquired {
		o.rejected = true
		if cancelled {
			return
		}
		if rejectReason == "proxy_paused" {
			w.Header().Set("Retry-After", "1")
			g.writeError(w, selected.protocol, 503, "proxy_paused", "proxy is paused; resume from tray or management")
			return
		}
		if rejectReason == "maintenance" {
			g.writeError(w, selected.protocol, 503, "maintenance", "device configuration or firmware maintenance in progress")
			return
		}
		w.Header().Set("Retry-After", "1")
		g.writeError(w, selected.protocol, 503, "capacity_exceeded", "all upstream request slots are occupied")
		return
	}
	defer func() {
		g.active.Add(-1)
		g.signalSlotFree()
	}()
	if g.maintenance.Load() {
		o.rejected = true
		g.writeError(w, selected.protocol, 503, "maintenance", "device configuration or firmware maintenance in progress")
		return
	}
	// Enter admission before reading a model-bearing request body. This keeps a
	// slow local sender inside the same four-slot and idle-time bounds as the
	// eventual upstream operation.
	rc := http.NewResponseController(w)
	if e := rc.EnableFullDuplex(); e != nil && !errors.Is(e, http.ErrNotSupported) {
		g.writeError(w, selected.protocol, 500, "duplex_unavailable", "cannot enable streaming duplex transfer")
		return
	}
	r.Body = &idleBody{ReadCloser: &countedBody{ReadCloser: r.Body, o: o}, rc: rc, idle: time.Duration(cfg.IdleTimeout) * time.Second}
	if routeUsesModelMapping(selected) {
		_, mappings := configuredProviderMappings(cfg)
		if len(mappings) > 0 {
			if _, err := requestModel(r); err != nil {
				status, code := http.StatusBadRequest, "invalid_request"
				if errors.Is(err, errRequestBodyTooLarge) {
					status, code = http.StatusRequestEntityTooLarge, "request_too_large"
				}
				g.writeError(w, selected.protocol, status, code, err.Error())
				return
			}
		}
	}
	selectedProvider, upstreamModel, mapped, bridged = g.providerRoute(cfg, selected, r)
	legacyBridged := false
	if selectedProvider.ID == "" && !mapped && selected.protocol == ProtocolAnthropic && !protocolEnabled(cfg, selected.protocol) && hasLegacyAnthropicBridge(r.Context()) && strings.TrimSpace(cfg.UpstreamURL) != "" {
		if pm, modelErr := requestModel(r); modelErr == nil && strings.TrimSpace(pm) != "" {
			upstreamModel = strings.TrimSpace(pm)
			bridged = true
			legacyBridged = true
		}
	}
	if ledger != nil {
		ledger.route(cfg, selected, selectedProvider, upstreamModel, mapped, r)
	}
	// Legacy protocol switches apply only to the legacy single-upstream service.
	// A configured mapping selects its named provider and is gated by that
	// provider's native protocol instead of the old global switch.
	if selectedProvider.ID == "" && !mapped && !legacyBridged && !protocolEnabled(cfg, selected.protocol) {
		g.writeError(w, selected.protocol, 404, "protocol_disabled", string(selected.protocol)+" protocol is disabled")
		return
	}
	var publicModel string
	if mapped {
		if selectedProvider.ID == "" || upstreamModel == "" {
			g.writeError(w, selected.protocol, 404, "model_not_found", "no enabled provider mapping matches request model")
			return
		}
		if selectedProvider.BaseURL == "" {
			g.writeError(w, selected.protocol, 502, "provider_unavailable", "selected provider has no base URL")
			return
		}
		if pm, modelErr := requestModel(r); modelErr == nil {
			publicModel = pm
			o.publicModel = pm
		}
		o.model = upstreamModel
		if !bridged {
			if err := rewriteModelBody(r, upstreamModel); err != nil {
				status, code := http.StatusBadRequest, "invalid_request"
				if errors.Is(err, errRequestBodyTooLarge) {
					status, code = http.StatusRequestEntityTooLarge, "request_too_large"
				}
				g.writeError(w, selected.protocol, status, code, err.Error())
				return
			}
		}
	}
	g.Requests.Add(1)
	wireProtocol := selected.protocol
	if bridged {
		wireProtocol = ProtocolChat
	}
	key, e := g.keyForProvider(cfg, wireProtocol, selectedProvider)
	if e != nil || key == "" {
		g.writeError(w, selected.protocol, 503, "upstream_key_missing", "configure an upstream API key")
		return
	}
	targetURL := g.targetURLForProvider(cfg, wireProtocol, selectedProvider)
	target, e := url.Parse(targetURL)
	if e != nil || target.Scheme != "https" {
		g.writeError(w, selected.protocol, 500, "invalid_upstream", "invalid upstream configuration")
		return
	}
	if mapped && selected.protocol == ProtocolAnthropic && !bridged {
		base, escaped := anthropicV1Base(strings.TrimRight(target.Path, "/"), strings.TrimRight(target.EscapedPath(), "/"))
		target.Path = base
		target.RawPath = ""
		if escaped != base {
			target.RawPath = escaped
		}
	}
	if selectedProvider.ID == "" && cfg.OpenAIUnified && (wireProtocol == ProtocolChat || wireProtocol == ProtocolResponses) {
		observedKey = key
		if routeUsesOpenAIDiscovery(selected) {
			observedAlternate = g.selectedOpenAIAlternate(cfg, revision, key, wireProtocol)
		} else if legacyBridged {
			observedAlternate = g.selectedOpenAIAlternate(cfg, revision, key, ProtocolChat)
		}
	} else if selectedProvider.ID != "" && selectedProvider.NativeProtocol() == "openai" && (wireProtocol == ProtocolChat || wireProtocol == ProtocolResponses) && selected.generation {
		observedProvider, observedKey = selectedProvider, key
	}
	namedPath := ""
	if selectedProvider.ID != "" && selectedProvider.NativeProtocol() == "openai" && (wireProtocol == ProtocolChat || wireProtocol == ProtocolResponses) {
		namedPath = g.cachedProviderPath(selectedProvider, key, revision, wireProtocol)
		if selected.generation {
			obsRoute := selected
			obsURL := r.URL
			if bridged {
				obsRoute = route{protocol: ProtocolChat, upstream: "/v1/chat/completions", generation: true, pathAllowed: true}
				obsURL = &url.URL{Path: "/v1/chat/completions"}
			}
			observedProviderPath = providerObservationPath(target, obsURL, obsRoute)
			if namedPath != "" {
				observedProviderPath = namedPath
			}
		}
	} else if legacyBridged && observedAlternate {
		namedPath, _ = targetPathMode(target, &url.URL{Path: "/v1/chat/completions"}, route{protocol: ProtocolChat, upstream: "/v1/chat/completions"}, true)
	}
	headerTimeout := cfg.HeaderTimeout
	if mapped && selectedProvider.TimeoutSeconds > 0 {
		headerTimeout = selectedProvider.TimeoutSeconds
	}
	var tr *http.Transport
	if cfg.PoolEnabled {
		keyPool := poolKey{
			scheme:         target.Scheme,
			host:           target.Host,
			connectTimeout: cfg.ConnectTimeout,
			headerTimeout:  headerTimeout,
			idleTimeout:    cfg.IdleTimeout,
			queueTimeout:   cfg.QueueTimeout,
			tlsConfig:      g.TLSConfig,
		}
		tr = g.pool.transport(g.Dialer, keyPool)
	} else {
		// Unpooled fallback disables connection reuse and compression when explicitly requested.
		tr = &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, ForceAttemptHTTP2: false, MaxConnsPerHost: 1, ResponseHeaderTimeout: time.Duration(headerTimeout) * time.Second, TLSHandshakeTimeout: time.Duration(cfg.ConnectTimeout) * time.Second, TLSClientConfig: g.TLSConfig}
		connections := newRequestConnections(g.Dialer, time.Duration(cfg.ConnectTimeout)*time.Second, time.Duration(cfg.IdleTimeout)*time.Second)
		// net/http can close a non-reusable connection on its read goroutine after
		// ReverseProxy returns. Keep admission occupied through the serial CLOSE
		// barrier so a following turn cannot claim a slot that is still in use.
		defer connections.close()
		tr.DialContext = connections.dial
		defer tr.CloseIdleConnections()
	}
	if bridged {
		g.serveBridgedAnthropic(&idleWriter{ResponseWriter: w, idle: time.Duration(cfg.IdleTimeout) * time.Second}, r, cfg, selected, selectedProvider, upstreamModel, publicModel, key, target, namedPath, tr, o, ledger)
		return
	}
	p := &httputil.ReverseProxy{Transport: tr, FlushInterval: -1, BufferPool: buffers{}, ErrorLog: log.New(failureWriter{g}, "", 0), Rewrite: func(pr *httputil.ProxyRequest) {
		path, rawPath := targetPathMode(target, pr.In.URL, selected, observedAlternate)
		if namedPath != "" {
			path, rawPath = providerDiscoveredPath(namedPath, pr.In.URL, selected)
		}
		pr.Out.URL.Scheme = target.Scheme
		pr.Out.URL.Host = target.Host
		pr.Out.URL.Path = path
		pr.Out.URL.RawPath = rawPath
		pr.Out.Host = target.Host
		pr.Out.Header.Del("Authorization")
		pr.Out.Header.Del("x-api-key")
		if selected.protocol == ProtocolAnthropic {
			pr.Out.Header.Set("x-api-key", key)
		} else {
			pr.Out.Header.Set("Authorization", "Bearer "+key)
		}
		if cfg.PoolEnabled {
			// Let pooled Transport negotiate gzip and transparently gunzip responses
			// so UART TLS traffic shrinks while SSE/usage parsers read plain UTF-8.
			pr.Out.Header.Del("Accept-Encoding")
		}
		pr.Out.Header.Del("Cookie")
		pr.Out.Header.Del("Proxy-Authorization")
		pr.Out.Header.Del("X-Forwarded-For")
		pr.Out.Header.Del("Forwarded")
		pr.Out.Header.Del("X-Forwarded-Host")
		pr.Out.Header.Del("X-Forwarded-Proto")
		if mapped {
			for name, value := range selectedProvider.Headers {
				pr.Out.Header.Set(name, value)
			}
		}
		pr.Out.GetBody = nil
	}, ModifyResponse: func(response *http.Response) error {
		if o.generation && response.StatusCode >= 200 && response.StatusCode < 300 {
			kind := response.Header.Get("Content-Type")
			o.sse = strings.Contains(kind, "text/event-stream")
			if response.Header.Get("Content-Encoding") == "" && (o.sse || strings.Contains(kind, "application/json")) {
				response.Body = &usageBody{ReadCloser: response.Body, o: o, protocol: selected.protocol, sse: o.sse}
			}
		}
		return nil
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
		g.Failures.Add(1)
		if g.LogFailure != nil {
			g.LogFailure("upstream connection failed before response headers")
		}
		status := 502
		code := "upstream_transport_error"
		if errors.Is(err, context.DeadlineExceeded) {
			status = 504
			code = "upstream_timeout"
		}
		o.errorCode = code
		g.writeError(w, selected.protocol, status, code, "upstream connection failed; inspect local diagnostics")
	}}
	if ledger != nil {
		ledger.forwarded = true
	}
	g.metrics.attempt(o)
	p.ServeHTTP(&idleWriter{ResponseWriter: w, idle: time.Duration(cfg.IdleTimeout) * time.Second}, r)
}

func (g *Gateway) tryAcquireSlot(maxConcurrent int) bool {
	for {
		n := g.active.Load()
		if n >= int32(maxConcurrent) {
			return false
		}
		if g.active.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

func (g *Gateway) acquireSlot(ctx context.Context, cfg config.Host, automaticDone <-chan struct{}) (bool, bool, string) {
	const maxBurstQueued = 16
	for {
		if g.tryAcquireSlot(cfg.MaxConcurrent) {
			return true, false, ""
		}
		if automaticDone != nil && g.automaticWaiter.CompareAndSwap(false, true) {
			timer := time.NewTimer(automaticDiscoveryPreemptionTimeout)
			select {
			case <-automaticDone:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				g.automaticWaiter.Store(false)
				return false, true, ""
			}
			g.automaticWaiter.Store(false)
			automaticDone = nil
			continue
		}
		break
	}
	if cfg.QueueTimeout <= 0 {
		return false, false, "capacity_exceeded"
	}
	if q := g.queued.Add(1); q > maxBurstQueued {
		g.queued.Add(-1)
		return false, false, "capacity_exceeded"
	}
	defer g.queued.Add(-1)

	waitCtx, cancelWait := context.WithTimeout(ctx, time.Duration(cfg.QueueTimeout)*time.Second)
	stopWake := context.AfterFunc(waitCtx, g.signalSlotFree)
	defer func() {
		stopWake()
		cancelWait()
	}()

	g.queueMu.Lock()
	if g.slotCond == nil {
		g.slotCond = sync.NewCond(&g.queueMu)
	}
	for {
		if g.UserPaused() {
			g.queueMu.Unlock()
			return false, false, "proxy_paused"
		}
		if g.maintenance.Load() {
			g.queueMu.Unlock()
			return false, false, "maintenance"
		}
		if g.tryAcquireSlot(cfg.MaxConcurrent) {
			g.queueMu.Unlock()
			return true, false, ""
		}
		if waitCtx.Err() != nil {
			g.queueMu.Unlock()
			return false, ctx.Err() != nil, "capacity_exceeded"
		}
		g.slotCond.Wait()
	}
}

func routeUsesOpenAIDiscovery(selected route) bool {
	switch selected.protocol {
	case ProtocolChat:
		return selected.upstream == "/v1/chat/completions" || strings.HasPrefix(selected.upstream, "/v1/chat/completions/")
	case ProtocolResponses:
		return selected.upstream == "/responses" || strings.HasPrefix(selected.upstream, "/responses/")
	default:
		return false
	}
}

// providerDiscoveredPath swaps only the discovered API-family root and keeps
// resource suffixes such as Responses /compact and /input_tokens intact.
func providerDiscoveredPath(root string, incoming *url.URL, selected route) (string, string) {
	if selected.protocol == ProtocolResponses {
		suffix := strings.TrimPrefix(selected.upstream, "/responses")
		return strings.TrimRight(root, "/") + suffix, ""
	}
	return root, ""
}

func providerObservationPath(target, incoming *url.URL, selected route) string {
	rootRoute := selected
	if selected.protocol == ProtocolResponses {
		rootRoute.upstream = "/responses"
	}
	path, _ := targetPathMode(target, incoming, rootRoute, false)
	return path
}

func (g *Gateway) targetURL(cfg config.Host, protocol Protocol) string {
	switch protocol {
	case ProtocolResponses:
		if cfg.OpenAIUnified {
			return cfg.UpstreamURL
		}
		return cfg.ResponsesURL
	case ProtocolAnthropic:
		return cfg.AnthropicURL
	default:
		return cfg.UpstreamURL
	}
}

func (g *Gateway) targetURLForProvider(cfg config.Host, protocol Protocol, p config.Provider) string {
	if p.ID != "" {
		return p.BaseURL
	}
	return g.targetURL(cfg, protocol)
}

func (g *Gateway) keyForProvider(cfg config.Host, protocol Protocol, p config.Provider) (string, error) {
	if p.ID != "" {
		if g.ProviderKey != nil {
			return g.ProviderKey(p.CredentialRef)
		}
		// A named reference is intentionally never interpreted as a secret. This
		// compatibility exception permits existing shared slots during migration.
		if p.CredentialRef == "upstream-key" || p.CredentialRef == "responses-key" || p.CredentialRef == "anthropic-key" {
			return g.key(cfg, protocol)
		}
		return "", errors.New("provider credential unavailable")
	}
	return g.key(cfg, protocol)
}

func configuredProviderMappings(cfg config.Host) ([]config.Provider, []config.ModelMapping) {
	providers := []config.Provider{}
	mappings := []config.ModelMapping{}
	if cfg.Providers != nil {
		providers = *cfg.Providers
	}
	if cfg.ModelMappings != nil {
		mappings = *cfg.ModelMappings
	}
	return providers, mappings
}

func modelMappingsConfigured(cfg config.Host) bool {
	return cfg.ModelMappings != nil
}

func mappingProtocol(protocol Protocol) string {
	if protocol == ProtocolAnthropic {
		return "anthropic"
	}
	if protocol == ProtocolChat || protocol == ProtocolResponses {
		return "openai"
	}
	return ""
}

func mappedModelsAvailable(cfg config.Host, protocol Protocol, upstream string) bool {
	if protocol != ProtocolChat && protocol != ProtocolResponses && protocol != ProtocolAnthropic {
		return false
	}
	if upstream != "/v1/models" && upstream != "/models" {
		return false
	}
	providers, mappings := configuredProviderMappings(cfg)
	// Once mappings exist, the configured catalog is authoritative even when
	// every row is disabled. Falling through would expose an unrelated legacy
	// upstream model list and make disabled models appear to be available.
	if !modelMappingsConfigured(cfg) {
		return false
	}
	for _, m := range mappings {
		if !m.Enabled {
			continue
		}
		if _, _, ok := config.FindModelMappingForProtocol(providers, []config.ModelMapping{m}, m.DownstreamModel, mappingProtocol(protocol)); ok {
			return true
		}
		if protocol == ProtocolAnthropic {
			if _, _, ok := config.FindModelMappingForProtocol(providers, []config.ModelMapping{m}, m.DownstreamModel, "openai"); ok {
				return true
			}
		}
	}
	// An explicit empty/disabled catalog is authoritative and must still
	// intercept the list endpoint so the caller sees an empty list.
	return true
}

func (g *Gateway) writeMappedModels(w http.ResponseWriter, cfg config.Host, protocol Protocol) {
	providers, mappings := configuredProviderMappings(cfg)
	seen := map[string]bool{}
	data := make([]map[string]any, 0)
	for _, m := range config.SortMappings(mappings) {
		if !m.Enabled || seen[m.DownstreamModel] {
			continue
		}
		p, _, ok := config.FindModelMappingForProtocol(providers, []config.ModelMapping{m}, m.DownstreamModel, mappingProtocol(protocol))
		if !ok && protocol == ProtocolAnthropic {
			p, _, ok = config.FindModelMappingForProtocol(providers, []config.ModelMapping{m}, m.DownstreamModel, "openai")
		}
		if !ok {
			continue
		}
		seen[m.DownstreamModel] = true
		if protocol == ProtocolAnthropic {
			data = append(data, map[string]any{"id": m.DownstreamModel, "type": "model", "display_name": m.DownstreamModel, "created_at": "1970-01-01T00:00:00Z"})
		} else {
			data = append(data, map[string]any{"id": m.DownstreamModel, "object": "model", "created": 0, "owned_by": p.DisplayName, "capabilities": m.Capabilities})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if protocol == ProtocolAnthropic {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "has_more": false, "first_id": "", "last_id": ""})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

func mappedModelEndpoint(selected route, u *url.URL) bool {
	if selected.protocol == ProtocolAnthropic {
		return strings.HasPrefix(u.Path, "/anthropic/v1/models/") || strings.HasPrefix(u.Path, "/v1/models/")
	}
	return selected.protocol == ProtocolChat && strings.HasPrefix(u.Path, "/v1/models/")
}

func mappedModelID(selected route, u *url.URL) string {
	path := u.EscapedPath()
	for _, prefix := range []string{"/anthropic/v1/models/", "/v1/models/"} {
		if strings.HasPrefix(path, prefix) {
			value, err := url.PathUnescape(strings.TrimPrefix(path, prefix))
			if err == nil {
				return value
			}
		}
	}
	return ""
}

func (g *Gateway) writeMappedModel(w http.ResponseWriter, cfg config.Host, protocol Protocol, model string) {
	providers, mappings := configuredProviderMappings(cfg)
	p, m, ok := config.FindModelMappingForProtocol(providers, mappings, model, mappingProtocol(protocol))
	if !ok && protocol == ProtocolAnthropic {
		p, m, ok = config.FindModelMappingForProtocol(providers, mappings, model, "openai")
	}
	if !ok {
		g.writeError(w, protocol, http.StatusNotFound, "model_not_found", "no enabled provider mapping matches request model")
		return
	}
	var value map[string]any
	if protocol == ProtocolAnthropic {
		value = map[string]any{"id": m.DownstreamModel, "type": "model", "display_name": m.DownstreamModel, "created_at": "1970-01-01T00:00:00Z"}
	} else {
		value = map[string]any{"id": m.DownstreamModel, "object": "model", "created": 0, "owned_by": p.DisplayName}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func (g *Gateway) providerRoute(cfg config.Host, selected route, r *http.Request) (config.Provider, string, bool, bool) {
	if !routeUsesModelMapping(selected) {
		return config.Provider{}, "", false, false
	}
	providers, mappings := configuredProviderMappings(cfg)
	if !modelMappingsConfigured(cfg) {
		return config.Provider{}, "", false, false
	}
	model, err := requestModel(r)
	if err != nil || model == "" {
		return config.Provider{}, "", true, false
	}
	p, m, ok := config.FindModelMappingForProtocol(providers, mappings, model, mappingProtocol(selected.protocol))
	if ok {
		return p, m.SourceModel, true, false
	}
	if selected.protocol == ProtocolAnthropic {
		if bp, bm, bok := config.FindModelMappingForProtocol(providers, mappings, model, "openai"); bok {
			return bp, bm.SourceModel, true, true
		}
	}
	return config.Provider{}, "", true, false
}

func routeUsesModelMapping(selected route) bool {
	if selected.protocol != ProtocolChat && selected.protocol != ProtocolResponses && selected.protocol != ProtocolAnthropic {
		return false
	}
	return selected.generation || (selected.protocol == ProtocolResponses && selected.upstream == "/responses/input_tokens") || (selected.protocol == ProtocolAnthropic && selected.upstream == "/messages/count_tokens")
}

func requestModel(r *http.Request) (string, error) {
	metadata, err := requestModelMetadata(r)
	return metadata.Model, err
}

type modelRequestMetadata struct {
	Model  string `json:"model"`
	Stream bool   `json:"stream"`
}

func requestModelMetadata(r *http.Request) (modelRequestMetadata, error) {
	var payload modelRequestMetadata
	if r.Body == nil {
		return payload, nil
	}
	b, err := readBoundedRequestBody(r, 2<<20)
	if err != nil {
		return payload, err
	}
	var raw struct {
		Model  string          `json:"model"`
		Stream json.RawMessage `json:"stream"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return payload, err
	}
	payload.Model = raw.Model
	// Stream is observational metadata. Its type must not add new validation
	// or change what the existing model-routing path forwards to a provider.
	_ = json.Unmarshal(raw.Stream, &payload.Stream)
	return payload, nil
}

func rewriteModelBody(r *http.Request, model string) error {
	if r.Body == nil {
		return errors.New("model is required")
	}
	b, err := readBoundedRequestBody(r, 2<<20)
	if err != nil {
		return err
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(b, &payload); err != nil {
		return err
	}
	encodedModel, err := json.Marshal(model)
	if err != nil {
		return err
	}
	payload["model"] = encodedModel
	out, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(out))
	r.ContentLength = int64(len(out))
	r.Header.Set("Content-Length", strconv.Itoa(len(out)))
	return nil
}

func readBoundedRequestBody(r *http.Request, limit int64) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	closeErr := r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if int64(len(b)) > limit {
		return nil, errRequestBodyTooLarge
	}
	return b, nil
}

func (g *Gateway) key(cfg config.Host, protocol Protocol) (string, error) {
	if cfg.OpenAIUnified && (protocol != ProtocolAnthropic || cfg.AnthropicKeySource == "shared") {
		if cfg.OpenAIKeySource == config.OpenAIKeySourceResponses {
			if g.ResponsesKey == nil {
				return "", errors.New("responses key unavailable")
			}
			return g.ResponsesKey()
		}
		if g.Key == nil {
			return "", errors.New("openai key unavailable")
		}
		return g.Key()
	}
	if protocol == ProtocolResponses && cfg.ResponsesKeySource == "dedicated" {
		if g.ResponsesKey == nil {
			return "", errors.New("responses key unavailable")
		}
		return g.ResponsesKey()
	}
	if protocol == ProtocolAnthropic && cfg.AnthropicKeySource == "dedicated" {
		if g.AnthropicKey == nil {
			return "", errors.New("anthropic key unavailable")
		}
		return g.AnthropicKey()
	}
	if g.Key == nil {
		return "", errors.New("shared key unavailable")
	}
	return g.Key()
}

func (g *Gateway) writeError(w http.ResponseWriter, protocol Protocol, status int, code, message string) {
	if observed, ok := w.(*observedWriter); ok {
		observed.o.errorCode = code
	}
	if protocol != ProtocolAnthropic {
		WriteError(w, status, code, message)
		return
	}
	typeName := "invalid_request_error"
	if status == http.StatusUnauthorized {
		typeName = "authentication_error"
	}
	if status == http.StatusServiceUnavailable {
		typeName = "overloaded_error"
	}
	if status >= 500 && status != http.StatusServiceUnavailable {
		typeName = "api_error"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": typeName, "message": message}})
}

func targetPath(target *url.URL, incoming *url.URL, selected route) (string, string) {
	return targetPathMode(target, incoming, selected, false)
}

func targetPathMode(target *url.URL, incoming *url.URL, selected route, alternate bool) (string, string) {
	base := strings.TrimRight(target.Path, "/")
	baseEscaped := strings.TrimRight(target.EscapedPath(), "/")
	if alternate && (selected.protocol == ProtocolChat || selected.protocol == ProtocolResponses) {
		configured := base
		configuredEscaped := baseEscaped
		if selected.protocol == ProtocolChat && configured == "" {
			configured, configuredEscaped = "/v1", "/v1"
		}
		base = toggleV1Path(configured)
		baseEscaped = toggleV1Path(configuredEscaped)
		if selected.protocol == ProtocolChat {
			path := base + strings.TrimPrefix(selected.upstream, "/v1")
			raw := ""
			if incoming.RawPath != "" || baseEscaped != base {
				raw = baseEscaped + strings.TrimPrefix(incoming.EscapedPath(), "/v1")
			}
			return path, raw
		}
	}
	if selected.protocol == ProtocolChat {
		path := selected.upstream
		raw := incoming.RawPath
		if base != "" {
			path = base + strings.TrimPrefix(path, "/v1")
			if incoming.RawPath != "" {
				raw = baseEscaped + strings.TrimPrefix(incoming.EscapedPath(), "/v1")
			}
		}
		return path, raw
	}
	path := base + selected.upstream
	if base == "" {
		path = selected.upstream
	}
	rawSuffix := selected.upstream
	if incoming.RawPath != "" {
		switch selected.protocol {
		case ProtocolResponses:
			rawSuffix = strings.TrimPrefix(incoming.EscapedPath(), "/v1")
		case ProtocolAnthropic:
			rawSuffix = incoming.EscapedPath()
			if strings.HasPrefix(rawSuffix, "/anthropic/v1") {
				rawSuffix = strings.TrimPrefix(rawSuffix, "/anthropic/v1")
			} else {
				rawSuffix = strings.TrimPrefix(rawSuffix, "/v1")
			}
		}
	}
	raw := ""
	if incoming.RawPath != "" || baseEscaped != base {
		raw = baseEscaped + rawSuffix
	}
	return path, raw
}

// Anthropic base URLs identify the API root. Accept an explicit /v1 for
// existing configurations and append it once for root or prefixed URLs.
func anthropicV1Base(base, escaped string) (string, string) {
	if !strings.HasSuffix(base, "/v1") {
		return base + "/v1", escaped + "/v1"
	}
	return base, escaped
}

func toggleV1Path(path string) string {
	path = strings.TrimRight(path, "/")
	if path == "/v1" {
		return ""
	}
	if strings.HasSuffix(path, "/v1") {
		return strings.TrimSuffix(path, "/v1")
	}
	return path + "/v1"
}

type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c *idleConn) Read(b []byte) (int, error) {
	_ = c.Conn.SetDeadline(time.Now().Add(c.idle))
	return c.Conn.Read(b)
}
func (c *idleConn) Write(b []byte) (int, error) {
	total := 0
	for len(b) > 0 {
		chunk := b
		if len(chunk) > 1024 {
			chunk = chunk[:1024]
		}
		_ = c.Conn.SetDeadline(time.Now().Add(c.idle))
		n, e := c.Conn.Write(chunk)
		total += n
		b = b[n:]
		if e != nil {
			return total, e
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

type failureWriter struct{ g *Gateway }

func (f failureWriter) Write(p []byte) (int, error) {
	f.g.Failures.Add(1)
	if f.g.LogFailure != nil {
		f.g.LogFailure("upstream response stream ended unexpectedly; client response is incomplete")
	}
	return len(p), nil
}

type idleBody struct {
	io.ReadCloser
	rc   *http.ResponseController
	idle time.Duration
}

func (b *idleBody) Read(p []byte) (int, error) {
	_ = b.rc.SetReadDeadline(time.Now().Add(b.idle))
	return b.ReadCloser.Read(p)
}

type idleWriter struct {
	http.ResponseWriter
	idle time.Duration
}

func (w *idleWriter) Write(b []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(w.idle))
	return w.ResponseWriter.Write(b)
}
func (w *idleWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type buffers struct{}

func (buffers) Get() []byte { return make([]byte, 16*1024) }
func (buffers) Put([]byte)  {}

type inspectCapture struct {
	mu            sync.Mutex
	entry         inspector.Entry
	reqBuf        bytes.Buffer
	reqTruncated  bool
	reqTotal      int
	respBuf       bytes.Buffer
	respTruncated bool
	respTotal     int
}

func newInspectCapture(r *http.Request, clientID, upstreamPath string) *inspectCapture {
	return &inspectCapture{
		entry: inspector.Entry{
			EntrySummary: inspector.EntrySummary{
				Timestamp: time.Now().UTC(),
				ClientID:  clientID,
				Method:    r.Method,
				Path:      upstreamPath,
			},
			ReqHeaders: inspector.RedactHTTPHeaders(r.Header),
		},
	}
}

func (c *inspectCapture) addReq(p []byte) {
	if len(p) == 0 {
		return
	}
	const captureLimit = inspector.MaxBodyBytes + 256
	c.mu.Lock()
	c.reqTotal += len(p)
	if c.reqBuf.Len() < captureLimit {
		rem := captureLimit - c.reqBuf.Len()
		if len(p) <= rem {
			_, _ = c.reqBuf.Write(p)
		} else {
			_, _ = c.reqBuf.Write(p[:rem])
		}
	}
	if c.reqTotal > inspector.MaxBodyBytes {
		c.reqTruncated = true
	}
	c.mu.Unlock()
}

func (c *inspectCapture) addResp(p []byte) {
	if len(p) == 0 {
		return
	}
	const captureLimit = inspector.MaxBodyBytes + 256
	c.mu.Lock()
	c.respTotal += len(p)
	if c.respBuf.Len() < captureLimit {
		rem := captureLimit - c.respBuf.Len()
		if len(p) <= rem {
			_, _ = c.respBuf.Write(p)
		} else {
			_, _ = c.respBuf.Write(p[:rem])
		}
	}
	if c.respTotal > inspector.MaxBodyBytes {
		c.respTruncated = true
	}
	c.mu.Unlock()
}

func (c *inspectCapture) record(store *inspector.Store, o *observation, providerID, publicModel, sourceModel string, bridged bool) {
	if store == nil || !store.Enabled() {
		return
	}
	c.mu.Lock()
	entry := c.entry
	entry.ProviderID = providerID
	entry.PublicModel = publicModel
	entry.SourceModel = sourceModel
	entry.Bridged = bridged
	entry.Status = o.status
	entry.DurationMS = float64(time.Since(o.start)) / float64(time.Millisecond)
	entry.ReqBytes = c.reqTotal
	entry.RespBytes = c.respTotal
	entry.ReqBody = c.reqBuf.String()
	entry.RespBody = c.respBuf.String()
	entry.ReqTruncated = c.reqTruncated
	entry.RespTruncated = c.respTruncated
	c.mu.Unlock()
	store.Record(entry)
}

type inspectBody struct {
	io.ReadCloser
	c *inspectCapture
}

func (b *inspectBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.c.addReq(p[:n])
	}
	return n, err
}

type inspectWriter struct {
	http.ResponseWriter
	c       *inspectCapture
	headers bool
}

func (w *inspectWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *inspectWriter) WriteHeader(status int) {
	if !w.headers {
		w.headers = true
		w.c.mu.Lock()
		w.c.entry.RespHeaders = inspector.RedactHTTPHeaders(w.ResponseWriter.Header())
		w.c.mu.Unlock()
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *inspectWriter) Write(p []byte) (int, error) {
	if !w.headers {
		w.headers = true
		w.c.mu.Lock()
		w.c.entry.RespHeaders = inspector.RedactHTTPHeaders(w.ResponseWriter.Header())
		w.c.mu.Unlock()
	}
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.c.addResp(p[:n])
	}
	return n, err
}
func (w *inspectWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}
