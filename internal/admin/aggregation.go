package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"uart2llm/internal/catalog"
	"uart2llm/internal/clientconfig"
	"uart2llm/internal/config"
	"uart2llm/internal/gateway"
	"uart2llm/internal/usage"
)

// serveAggregation runs only after the common origin, session, mutation lock
// and firmware checks in ServeHTTP. Modules are optional for older callers.
func (s *Server) serveAggregation(w http.ResponseWriter, r *http.Request, path string) bool {
	var result any
	var err error
	known := path == "/catalog" || strings.HasPrefix(path, "/catalog/") ||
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
	case "GET /catalog":
		client, queryErr := catalogClient(query)
		if queryErr != nil {
			err = queryErr
			break
		}
		h, revision := s.Config.Snapshot()
		models := catalog.Models(h, client)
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
				result = s.providerSnapshot(updated, updatedRevision)
			}
		}
	case "GET /usage/requests", "GET /usage/summary":
		var q usage.Query
		q, err = parseLedgerQuery(query, time.Now().UTC())
		if err != nil {
			break
		}
		if s.Usage == nil {
			err = clientconfig.ErrUnavailable
			break
		}
		if path == "/usage/requests" {
			result = s.Usage.Records(q)
		} else {
			result = s.Usage.Summary(q)
		}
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
		parts := strings.Split(strings.TrimPrefix(path, "/clients/"), "/")
		if r.Method != http.MethodPost || !strings.HasPrefix(path, "/clients/") || len(parts) != 2 ||
			(parts[0] != "codex" && parts[0] != "claude") ||
			(parts[1] != "plan" && parts[1] != "apply" && parts[1] != "restore") {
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
				Model    string  `json:"model"`
				Version  string  `json:"version"`
				Revision *uint64 `json:"revision"`
			}
			if decodeAggregation(w, r, &in, 64*1024) != nil {
				err = errors.New("invalid client plan JSON")
				break
			}
			if in.Model == "" || !boundedFilter(in.Model, 256) || !boundedFilter(in.Version, 128) || in.Revision == nil {
				err = errors.New("a valid model and configuration revision are required")
				break
			}
			result, err = s.Clients.Plan(parts[0], clientconfig.PlanRequest{Model: in.Model, Version: in.Version, Revision: *in.Revision})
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
	}
	if err != nil {
		status := http.StatusBadRequest
		var upstream *gateway.CatalogError
		switch {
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

func catalogClient(values url.Values) (string, error) {
	for key, value := range values {
		if key != "client" || len(value) != 1 {
			return "", errors.New("catalog accepts one optional client query")
		}
	}
	client := values.Get("client")
	if (values.Has("client") && client == "") || (client != "" && client != "codex" && client != "claude") {
		return "", errors.New("client must be codex or claude")
	}
	return client, nil
}
