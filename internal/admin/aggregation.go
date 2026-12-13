package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"uart2llm/internal/catalog"
	"uart2llm/internal/clientconfig"
	"uart2llm/internal/config"
	"uart2llm/internal/gateway"
	"uart2llm/internal/inspector"
	"uart2llm/internal/presets"
	"uart2llm/internal/pricing"
	"uart2llm/internal/sessions"
	"uart2llm/internal/usage"
)

var errAggregationNotFound = errors.New("resource not found")

// serveAggregation runs only after the common origin, session, mutation lock
// and firmware checks in ServeHTTP. Modules are optional for older callers.
func (s *Server) serveAggregation(w http.ResponseWriter, r *http.Request, path string) bool {
	var result any
	var err error
	known := path == "/catalog" || strings.HasPrefix(path, "/catalog/") ||
		path == "/presets" || path == "/providers/import-legacy" ||
		path == "/pricing" ||
		path == "/local-sessions" || strings.HasPrefix(path, "/local-sessions/") ||
		path == "/inspector" || strings.HasPrefix(path, "/inspector/") ||
		strings.HasPrefix(path, "/usage/") || path == "/clients" || strings.HasPrefix(path, "/clients/")
	if !known {
		return false
	}
	query, queryErr := url.ParseQuery(r.URL.RawQuery)
	if queryErr != nil {
		errReply(w, http.StatusBadRequest, errors.New("invalid management query encoding"))
		return true
	}
	if len(query) != 0 && ((path == "/clients" || strings.HasPrefix(path, "/clients/")) || r.Method != http.MethodGet) {
		errReply(w, http.StatusBadRequest, errors.New("this endpoint does not accept query parameters"))
		return true
	}
	if r.Method != http.MethodGet && s.configTimer != nil {
		errReply(w, http.StatusConflict, errors.New("finish device configuration maintenance before this operation"))
		return true
	}
	switch r.Method + " " + path {
	case "GET /presets":
		if len(query) != 0 {
			err = errors.New("this endpoint does not accept query parameters")
			break
		}
		result = map[string]any{"presets": presets.List()}
	case "POST /providers/import-legacy":
		var in struct {
			Revision *uint64 `json:"revision"`
		}
		if decodeAggregation(w, r, &in, 64*1024) != nil || in.Revision == nil {
			err = errors.New("revision is required")
			break
		}
		h, revision := s.Config.Snapshot()
		if revision != *in.Revision {
			err = clientconfig.ErrConflict
			break
		}
		result, err = s.importLegacyProviders(h, revision)
	case "GET /catalog":
		client, switchboard, queryErr := catalogClient(query)
		if queryErr != nil {
			err = queryErr
			break
		}
		h, revision := s.Config.Snapshot()
		var models []catalog.Model
		if switchboard || client == "opencode" {
			models = catalog.SwitchboardModels(h, client)
		} else {
			models = catalog.Models(h, client)
		}
		if models == nil {
			models = []catalog.Model{}
		}
		result = map[string]any{"models": models, "revision": revision}
	case "POST /catalog/discover", "POST /catalog/publish":
		var in struct {
			ProviderID string   `json:"provider_id"`
			Revision   *uint64  `json:"revision"`
			Models     []string `json:"models,omitempty"`
		}
		var decodeErr error
		if path == "/catalog/discover" {
			var discovery struct {
				ProviderID string  `json:"provider_id"`
				Revision   *uint64 `json:"revision"`
			}
			decodeErr = decodeAggregation(w, r, &discovery, 64*1024)
			in.ProviderID, in.Revision = discovery.ProviderID, discovery.Revision
		} else {
			decodeErr = decodeAggregation(w, r, &in, config.MaxModelMappingsBytes+64*1024)
		}
		if decodeErr != nil {
			err = errors.New("invalid catalog request JSON")
			break
		}
		if !boundedFilter(in.ProviderID, 64) || in.ProviderID == "" || in.Revision == nil {
			err = errors.New("provider_id and revision are required")
			break
		}
		h, revision := s.Config.Snapshot()
		if revision != *in.Revision {
			err = clientconfig.ErrConflict
			break
		}
		var provider config.Provider
		if h.Providers != nil {
			for _, candidate := range *h.Providers {
				if candidate.ID == in.ProviderID {
					provider = candidate
					break
				}
			}
		}
		if provider.ID == "" {
			err = errors.New("provider is not configured")
			break
		}
		if path == "/catalog/discover" {
			if s.Gateway == nil {
				err = clientconfig.ErrUnavailable
				break
			}
			var models []string
			models, _, err = s.Gateway.FetchProviderModels(r.Context(), h, provider)
			if err == nil && s.Config.Revision() != revision {
				err = clientconfig.ErrConflict
			}
			if models == nil {
				models = []string{}
			}
			result = map[string]any{"provider_id": provider.ID, "revision": revision, "models": models}
		} else {
			if in.Models == nil || len(in.Models) > config.MaxModelMappings {
				err = errors.New("models must be a bounded array of selected source model names")
				break
			}
			for _, model := range in.Models {
				if model == "" || !boundedFilter(model, 256) {
					err = errors.New("invalid selected model name")
					break
				}
			}
			if err != nil {
				break
			}
			var updated config.Host
			var updatedRevision uint64
			updated, updatedRevision, _, err = s.Config.AddProviderModelsAtRevision(provider.ID, in.Models, revision)
			if err == nil {
				if s.Gateway != nil && s.Secrets != nil {
					if key, keyErr := s.Secrets.Get(provider.CredentialRef); keyErr == nil && strings.TrimSpace(key) != "" {
						s.Gateway.ScheduleProviderDiscovery(context.Background(), updated, provider, key, updatedRevision)
					}
				}
				result = s.providerSnapshot(updated, updatedRevision)
			}
		}
	case "GET /usage/requests", "GET /usage/summary", "GET /usage/facets", "GET /usage/series", "GET /usage/sessions":
		switch path {
		case "/usage/requests", "/usage/summary", "/usage/facets", "/usage/sessions":
			var q usage.Query
			q, err = parseLedgerQuery(query, time.Now().UTC())
			if err != nil {
				break
			}
			if s.Usage == nil {
				err = clientconfig.ErrUnavailable
				break
			}
			switch path {
			case "/usage/requests":
				result = s.Usage.Records(q)
			case "/usage/summary":
				result = s.Usage.Summary(q)
			case "/usage/facets":
				result = s.Usage.Facets(q)
			case "/usage/sessions":
				result = s.Usage.Sessions(q)
			}
		case "/usage/series":
			q, bucket, qErr := parseSeriesQuery(query, time.Now().UTC())
			if qErr != nil {
				err = qErr
				break
			}
			if s.Usage == nil {
				err = clientconfig.ErrUnavailable
				break
			}
			result = s.Usage.Series(q, bucket)
		}
	case "GET /pricing":
		if len(query) != 0 {
			err = errors.New("this endpoint does not accept query parameters")
			break
		}
		h, revision := s.Config.Snapshot()
		overrides := []config.ModelPrice{}
		if h.Pricing != nil {
			overrides = append(overrides, *h.Pricing...)
		}
		result = map[string]any{"overrides": overrides, "catalog": pricing.EffectiveCatalog(overrides), "revision": revision}
	case "PUT /pricing":
		var in struct {
			Pricing  []config.ModelPrice `json:"pricing"`
			Revision *uint64             `json:"revision"`
		}
		if decodeAggregation(w, r, &in, 256*1024) != nil || in.Revision == nil {
			err = errors.New("pricing array and revision are required")
			break
		}
		if in.Pricing == nil {
			in.Pricing = []config.ModelPrice{}
		}
		raw, mErr := json.Marshal(in.Pricing)
		if mErr != nil {
			err = mErr
			break
		}
		var updated config.Host
		updated, err = s.Config.UpdateAtRevision(map[string]json.RawMessage{"pricing": raw}, in.Revision)
		if err == nil {
			overrides := []config.ModelPrice{}
			if updated.Pricing != nil {
				overrides = append(overrides, *updated.Pricing...)
			}
			result = map[string]any{"overrides": overrides, "catalog": pricing.EffectiveCatalog(overrides), "revision": s.Config.Revision()}
		}
	case "GET /local-sessions":
		var clientFilter string
		limit := 50
		for key, value := range query {
			if len(value) != 1 {
				err = errors.New("invalid local-sessions query")
				break
			}
			switch key {
			case "client":
				if value[0] != "" && value[0] != "claude" && value[0] != "codex" {
					err = errors.New("client must be claude or codex")
				} else {
					clientFilter = value[0]
				}
			case "limit":
				n, convErr := strconv.Atoi(value[0])
				if convErr != nil || n < 1 || n > 200 {
					err = errors.New("limit must be 1..200")
				} else {
					limit = n
				}
			default:
				err = errors.New("unknown local-sessions query parameter")
			}
			if err != nil {
				break
			}
		}
		if err != nil {
			break
		}
		items := []sessions.LocalSummary{}
		if s.LocalSessions != nil {
			items = s.LocalSessions.List(clientFilter, limit)
		}
		result = map[string]any{"items": items}
	case "GET /inspector":
		if len(query) != 0 {
			err = errors.New("this endpoint does not accept query parameters")
			break
		}
		if s.Inspector == nil {
			result = map[string]any{"status": inspector.Status{Capacity: inspector.MaxEntries}, "items": []inspector.EntrySummary{}}
		} else {
			items, st := s.Inspector.List()
			result = map[string]any{"status": st, "items": items}
		}
	case "POST /inspector/toggle":
		if s.Inspector == nil {
			err = clientconfig.ErrUnavailable
			break
		}
		var in struct {
			Enabled    bool `json:"enabled"`
			TTLMinutes int  `json:"ttl_minutes"`
		}
		if decodeAggregation(w, r, &in, 16*1024) != nil {
			err = errors.New("invalid inspector toggle JSON")
			break
		}
		if in.TTLMinutes < 0 || in.TTLMinutes > 60 {
			err = errors.New("ttl_minutes must be 0..60")
			break
		}
		result = map[string]any{"status": s.Inspector.Toggle(in.Enabled, time.Duration(in.TTLMinutes)*time.Minute)}
	case "POST /inspector/clear":
		if s.Inspector == nil {
			err = clientconfig.ErrUnavailable
			break
		}
		var in struct{}
		if decodeAggregation(w, r, &in, 16*1024) != nil {
			err = errors.New("inspector clear requires an empty JSON object")
			break
		}
		result = map[string]any{"status": s.Inspector.Clear()}
	case "GET /clients":
		if s.Clients == nil {
			err = clientconfig.ErrUnavailable
			break
		}
		clients, listErr := s.Clients.List()
		err = listErr
		if clients == nil {
			clients = []clientconfig.Client{}
		}
		result = map[string]any{"clients": clients}
	default:
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/usage/sessions/"):
			if len(query) != 0 {
				err = errors.New("this endpoint does not accept query parameters")
				break
			}
			if s.Usage == nil {
				err = clientconfig.ErrUnavailable
				break
			}
			id := strings.TrimPrefix(path, "/usage/sessions/")
			if id == "" || strings.Contains(id, "/") || !boundedFilter(id, 128) {
				err = errors.New("invalid session id")
				break
			}
			detail, ok := s.Usage.SessionDetail(id)
			if !ok {
				err = errAggregationNotFound
				break
			}
			result = detail
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/local-sessions/"):
			if len(query) != 0 {
				err = errors.New("this endpoint does not accept query parameters")
				break
			}
			tail := strings.TrimPrefix(path, "/local-sessions/")
			parts := strings.Split(tail, "/")
			if len(parts) != 2 || (parts[0] != "claude" && parts[0] != "codex") || parts[1] == "" || strings.Contains(parts[1], "..") || !boundedFilter(parts[1], 256) {
				errReply(w, http.StatusNotFound, errors.New("unknown local session endpoint"))
				return true
			}
			if s.LocalSessions == nil {
				err = errAggregationNotFound
				break
			}
			detail, ok := s.LocalSessions.Get(parts[0], parts[1])
			if !ok {
				err = errAggregationNotFound
				break
			}
			result = detail
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/inspector/"):
			if len(query) != 0 {
				err = errors.New("this endpoint does not accept query parameters")
				break
			}
			id := strings.TrimPrefix(path, "/inspector/")
			if id == "" || strings.Contains(id, "/") || !boundedFilter(id, 64) {
				errReply(w, http.StatusNotFound, errors.New("unknown inspector entry"))
				return true
			}
			if s.Inspector == nil {
				err = errAggregationNotFound
				break
			}
			entry, ok := s.Inspector.Get(id)
			if !ok {
				err = errAggregationNotFound
				break
			}
			result = entry
		case r.Method == http.MethodPost && strings.HasPrefix(path, "/clients/"):
			parts := strings.Split(strings.TrimPrefix(path, "/clients/"), "/")
			if len(parts) != 2 ||
				(parts[0] != "codex" && parts[0] != "claude" && parts[0] != "opencode") ||
				(parts[1] != "plan" && parts[1] != "apply" && parts[1] != "switch" && parts[1] != "restore") {
				errReply(w, http.StatusNotFound, errors.New("unknown administration endpoint or method"))
				return true
			}
			if s.Clients == nil {
				err = clientconfig.ErrUnavailable
				break
			}
			switch parts[1] {
			case "plan":
				var in struct {
					Model       string  `json:"model"`
					FastModel   string  `json:"fast_model"`
					WireAPI     string  `json:"wire_api"`
					Switchboard bool    `json:"switchboard"`
					Version     string  `json:"version"`
					Revision    *uint64 `json:"revision"`
				}
				if decodeAggregation(w, r, &in, 64*1024) != nil {
					err = errors.New("invalid client plan JSON")
					break
				}
				if in.Model == "" || !boundedFilter(in.Model, 256) || !boundedFilter(in.FastModel, 256) || (in.WireAPI != "" && in.WireAPI != "responses" && in.WireAPI != "chat") || !boundedFilter(in.Version, 128) || in.Revision == nil {
					err = errors.New("a valid model and configuration revision are required")
					break
				}
				result, err = s.Clients.Plan(parts[0], clientconfig.PlanRequest{Model: in.Model, FastModel: in.FastModel, WireAPI: in.WireAPI, Switchboard: in.Switchboard, Version: in.Version, Revision: *in.Revision})
			case "switch":
				var in clientconfig.SwitchRequest
				if decodeAggregation(w, r, &in, 64*1024) != nil {
					err = errors.New("invalid client switch JSON")
					break
				}
				if in.Model == "" || !boundedFilter(in.Model, 256) || !boundedFilter(in.FastModel, 256) || (in.WireAPI != "" && in.WireAPI != "responses" && in.WireAPI != "chat") || !boundedFilter(in.Version, 128) {
					err = errors.New("a valid model is required")
					break
				}
				result, err = s.Clients.Switch(parts[0], in)
			case "apply":
				var in clientconfig.ApplyRequest
				if decodeAggregation(w, r, &in, 64*1024) != nil {
					err = errors.New("invalid client apply JSON")
					break
				}
				if in.PlanID == "" || !boundedFilter(in.PlanID, 256) {
					err = errors.New("a valid plan_id is required")
					break
				}
				result, err = s.Clients.Apply(parts[0], in)
			case "restore":
				var in struct{}
				if decodeAggregation(w, r, &in, 64*1024) != nil {
					err = errors.New("restore requires an empty JSON object")
					break
				}
				result, err = s.Clients.Restore(parts[0])
			}
		default:
			errReply(w, http.StatusNotFound, errors.New("unknown administration endpoint or method"))
			return true
		}
	}
	if err != nil {
		status := http.StatusBadRequest
		var upstream *gateway.CatalogError
		switch {
		case errors.Is(err, errAggregationNotFound):
			status = http.StatusNotFound
		case errors.Is(err, clientconfig.ErrConflict), strings.Contains(err.Error(), "revision conflict"):
			status = http.StatusConflict
		case errors.Is(err, clientconfig.ErrUnavailable):
			status = http.StatusServiceUnavailable
		case errors.As(err, &upstream):
			status = upstream.Status
		}
		errReply(w, status, err)
	} else {
		send(w, http.StatusOK, result)
	}
	return true
}

func decodeAggregation(w http.ResponseWriter, r *http.Request, target any, limit int64) error {
	var raw json.RawMessage
	if err := decodeLimit(w, r, &raw, limit); err != nil {
		return err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return errors.New("JSON object required")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func catalogClient(values url.Values) (string, bool, error) {
	for key, value := range values {
		if (key != "client" && key != "switchboard") || len(value) != 1 {
			return "", false, errors.New("catalog accepts only optional client and switchboard queries")
		}
	}
	client := values.Get("client")
	if (values.Has("client") && client == "") || (client != "" && client != "codex" && client != "claude" && client != "opencode") {
		return "", false, errors.New("client must be codex, claude or opencode")
	}
	switchboard := false
	if values.Has("switchboard") {
		switch values.Get("switchboard") {
		case "1", "true":
			switchboard = true
		case "0", "false":
			switchboard = false
		default:
			return "", false, errors.New("switchboard must be 1, 0, true or false")
		}
	}
	return client, switchboard, nil
}

func (s *Server) importLegacyProviders(h config.Host, revision uint64) (map[string]any, error) {
	var providers []config.Provider
	if h.Providers != nil {
		providers = append(providers, (*h.Providers)...)
	}
	existing := make(map[string]bool, len(providers))
	for _, p := range providers {
		existing[p.ID] = true
	}
	imported := 0
	pendingSecrets := map[string]string{}
	addCandidate := func(id, name, baseURL, protocol, secretSlot string) error {
		if existing[id] || strings.TrimSpace(baseURL) == "" {
			return nil
		}
		ref := "provider-" + id
		key, keyErr := s.Secrets.Get(secretSlot)
		if keyErr == nil && strings.TrimSpace(key) != "" {
			pendingSecrets[ref] = key
		}
		providers = append(providers, config.Provider{
			ID:             id,
			DisplayName:    name,
			BaseURL:        strings.TrimSpace(baseURL),
			Protocol:       protocol,
			CredentialRef:  ref,
			Enabled:        true,
			TimeoutSeconds: h.HeaderTimeout,
		})
		existing[id] = true
		imported++
		return nil
	}
	openKey, openErr := s.Secrets.Get(h.OpenAICredentialSlot())
	if (openErr == nil && strings.TrimSpace(openKey) != "") || (strings.TrimSpace(h.UpstreamURL) != "" && h.UpstreamURL != config.Default().UpstreamURL) {
		if err := addCandidate("legacy-openai", "Legacy OpenAI", h.UpstreamURL, "openai", h.OpenAICredentialSlot()); err != nil {
			return nil, err
		}
	}
	if h.ResponsesEnabled && strings.TrimSpace(h.ResponsesURL) != "" {
		slot := h.OpenAICredentialSlot()
		if h.ResponsesKeySource == "dedicated" {
			slot = "responses-key"
		}
		if err := addCandidate("legacy-responses", "Legacy Responses", h.ResponsesURL, "openai", slot); err != nil {
			return nil, err
		}
	}
	if h.AnthropicEnabled && strings.TrimSpace(h.AnthropicURL) != "" {
		slot := h.OpenAICredentialSlot()
		if h.AnthropicKeySource == "dedicated" {
			slot = "anthropic-key"
		}
		if err := addCandidate("legacy-anthropic", "Legacy Anthropic", h.AnthropicURL, "anthropic", slot); err != nil {
			return nil, err
		}
	}
	if imported == 0 {
		out := s.providerSnapshot(h, revision)
		out["imported"] = 0
		return out, nil
	}
	normalized := config.NormalizeProviders(providers)
	var existingMappings []config.ModelMapping
	if h.ModelMappings != nil {
		existingMappings = *h.ModelMappings
	}
	if err := config.ValidateProvidersAndMappings(normalized, existingMappings); err != nil {
		return nil, err
	}
	if err := config.ValidateProviderCredentialRefs(normalized); err != nil {
		return nil, err
	}
	for ref, key := range pendingSecrets {
		if err := s.Secrets.Set(ref, key); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	updated, err := s.Config.UpdateAtRevision(map[string]json.RawMessage{"providers": raw}, &revision)
	if err != nil {
		return nil, err
	}
	out := s.providerSnapshot(updated, s.Config.Revision())
	out["imported"] = imported
	return out, nil
}
