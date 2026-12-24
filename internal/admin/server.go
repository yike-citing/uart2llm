package admin

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"uart2llm/internal/clientconfig"
	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
	"uart2llm/internal/device"
	"uart2llm/internal/espflash"
	"uart2llm/internal/gateway"
	"uart2llm/internal/inspector"
	"uart2llm/internal/serialport"
	"uart2llm/internal/sessions"
	"uart2llm/internal/usage"
)

type Device interface {
	Status() map[string]any
	Connect(context.Context, string, int, bool) error
	Disconnect()
	Pair(context.Context, string, string) error
	AutoPair(context.Context) error
	RPC(context.Context, string, any) (json.RawMessage, error)
	StageApply(context.Context, map[string]any) (json.RawMessage, error)
}

type tryRPCDevice interface {
	TryRPC(ctx context.Context, timeout time.Duration, method string, params any) (json.RawMessage, error)
}
type Server struct {
	Config        *config.Store
	Secrets       credentials.Store
	Device        Device
	Gateway       *gateway.Gateway
	Usage         *usage.Store
	Clients       *clientconfig.Manager
	Inspector     *inspector.Store
	LocalSessions *sessions.Scanner
	Token           string
	BootstrapTicket string
	Version         string
	Shutdown        func()
	mu          sync.RWMutex
	snapshot    map[string]any
	logs        []map[string]any
	started     time.Time
	upload      atomic.Bool
	events      atomic.Int32
	changes     sync.Mutex
	Reconnect   atomic.Bool
	ActualAdmin string
	ActualAPI   string
	configTimer *time.Timer
	configEpoch uint64
	manualConnectPort string
	manualConnectErr  string
	history            []map[string]any
	observed           map[string]string
	eventID            uint64
	FirmwarePresetDirs map[string][]string
	FlashPortOpener    espflash.PortOpener
	ChatStore          *sessions.ChatStore
	chatStoreOnce      sync.Once
}

const (
	deviceSchemaPageLimit = 8
	deviceSchemaMaxPages  = 16
	deviceSchemaMaxItems  = 128
	connectionPageLimit   = 2
	connectionMaxPages    = 4
	connectionMaxItems    = 8
)

type deviceStateIdentity struct {
	Session      uint64
	Revision     uint64
	NetworkEpoch uint64
}

type stateDetailEnvelope struct {
	Session      uint64          `json:"session"`
	Revision     uint64          `json:"revision"`
	NetworkEpoch uint64          `json:"network_epoch"`
	Section      string          `json:"section"`
	Data         json.RawMessage `json:"data"`
}

func New(c *config.Store, s credentials.Store, d Device, g *gateway.Gateway, token string) *Server {
	if g.ConfigSnapshot == nil {
		g.ConfigSnapshot = c.Snapshot
	}
	if g.ConfigRevision == nil {
		g.ConfigRevision = c.Revision
	}
	if g.ProviderKey == nil {
		g.ProviderKey = s.Get
	}
	x := &Server{
		Config:      c,
		Secrets:     s,
		Device:      d,
		Gateway:     g,
		Token:       token,
		started:     time.Now(),
		snapshot:    map[string]any{"connected": false, "paired": false},
		ActualAdmin: c.Get().AdminListen,
		ActualAPI:   c.Get().APIListen,
	}
	x.Reconnect.Store(c.Get().SerialPort != "")
	return x
}

type providerView struct {
	config.Provider
	CredentialSet   bool   `json:"credential_set"`
	Ready           bool   `json:"ready"`
	Configured      bool   `json:"configured"`
	ConfigSource    string `json:"config_source"`
	Source          string `json:"source"`
	EnabledMappings int    `json:"enabled_mapping_count"`
}

func (s *Server) providerSnapshot(h config.Host, revision uint64) map[string]any {
	providers := []providerView{}
	mappings := []config.ModelMapping{}
	if h.ModelMappings != nil {
		mappings = config.SortMappings(*h.ModelMappings)
	}
	if h.Providers != nil {
		providers = make([]providerView, 0, len(*h.Providers))
		for _, provider := range *h.Providers {
			key, err := s.Secrets.Get(provider.CredentialRef)
			credentialSet := err == nil && strings.TrimSpace(key) != ""
			provider.Protocol = provider.NativeProtocol()
			count := 0
			for _, mapping := range mappings {
				if mapping.Enabled && mapping.SourceProvider == provider.ID {
					count++
				}
			}
			ready := provider.Enabled && credentialSet && strings.HasPrefix(provider.BaseURL, "https://")
			configured := credentialSet && strings.HasPrefix(provider.BaseURL, "https://")
			if h.ModelMappings != nil {
				ready = ready && count > 0
			}
			providers = append(providers, providerView{Provider: provider, CredentialSet: credentialSet, Ready: ready, Configured: configured, ConfigSource: "named", Source: "named", EnabledMappings: count})
		}
	}
	legacy := s.legacyProviders(h)
	mode := "legacy"
	if h.ModelMappings != nil {
		mode = "mapped"
	}
	return map[string]any{"providers": providers, "model_mappings": mappings, "revision": revision, "mode": mode, "legacy_providers": legacy}
}

func (s *Server) legacyProviders(h config.Host) []map[string]any {
	openKey, openErr := s.Secrets.Get(h.OpenAICredentialSlot())
	anthKey, anthErr := s.Secrets.Get("anthropic-key")
	openEnabled := strings.TrimSpace(h.UpstreamURL) != ""
	openCredential := openErr == nil && strings.TrimSpace(openKey) != ""
	// A legacy split Responses service remains visible as a read-only
	// compatibility resource; it is never folded into the named-provider list.
	responsesKey, responsesErr := s.Secrets.Get("responses-key")
	responsesCredential := responsesErr == nil && strings.TrimSpace(responsesKey) != ""
	if h.ResponsesKeySource != "dedicated" {
		responsesCredential = openCredential
	}
	providers := []map[string]any{
		{"id": "legacy-openai", "display_name": "默认 OpenAI 服务", "base_url": h.UpstreamURL, "protocol": "openai", "enabled": openEnabled, "credential_set": openCredential, "configured": openCredential && strings.HasPrefix(h.UpstreamURL, "https://"), "ready": openEnabled && openCredential && strings.HasPrefix(h.UpstreamURL, "https://"), "config_source": "legacy", "source": "legacy", "resource_default": true},
		{"id": "legacy-anthropic", "display_name": "默认 Anthropic 服务", "base_url": h.AnthropicURL, "protocol": "anthropic", "enabled": h.AnthropicEnabled, "credential_set": func() bool {
			if h.AnthropicKeySource == "dedicated" {
				return anthErr == nil && strings.TrimSpace(anthKey) != ""
			}
			return openCredential
		}(), "configured": (func() bool {
			if h.AnthropicKeySource == "dedicated" {
				return anthErr == nil && strings.TrimSpace(anthKey) != ""
			}
			return openCredential
		}()) && strings.HasPrefix(h.AnthropicURL, "https://"), "ready": h.AnthropicEnabled && (func() bool {
			if h.AnthropicKeySource == "dedicated" {
				return anthErr == nil && strings.TrimSpace(anthKey) != ""
			}
			return openCredential
		}()) && strings.HasPrefix(h.AnthropicURL, "https://"), "config_source": "legacy", "source": "legacy", "resource_default": true},
	}
	if h.ResponsesEnabled || h.ResponsesURL != "" {
		providers = append(providers, map[string]any{"id": "legacy-responses", "display_name": "兼容 Responses 服务", "base_url": h.ResponsesURL, "protocol": "openai", "enabled": h.ResponsesEnabled, "credential_set": responsesCredential, "configured": responsesCredential && strings.HasPrefix(h.ResponsesURL, "https://"), "ready": h.ResponsesEnabled && responsesCredential && strings.HasPrefix(h.ResponsesURL, "https://"), "config_source": "legacy", "source": "legacy", "resource_default": true})
	}
	return providers
}
func (s *Server) Log(level, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, map[string]any{"time": time.Now().UTC(), "level": level, "message": message})
	if len(s.logs) > 256 {
		s.logs = s.logs[len(s.logs)-256:]
	}
}
func (s *Server) RefreshOnce(ctx context.Context) {
	s.refresh(ctx)
}
func (s *Server) Poll(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		s.refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Server) holdConfigMaintenance() {
	s.configEpoch++
	epoch := s.configEpoch
	if s.configTimer != nil {
		s.configTimer.Stop()
	}
	s.configTimer = time.AfterFunc(33*time.Second, func() {
		s.changes.Lock()
		defer s.changes.Unlock()
		if epoch != s.configEpoch {
			return
		}
		s.configTimer = nil
		s.Gateway.Resume()
	})
}
func (s *Server) endConfigMaintenance() {
	s.configEpoch++
	if s.configTimer != nil {
		s.configTimer.Stop()
		s.configTimer = nil
	}
	s.Gateway.Resume()
}
func (s *Server) ReconnectOnce(ctx context.Context) {
	// An idle health check must not reserve the mutation lock. Status may wait
	// behind a device operation even when the existing connection is healthy.
	if !s.Reconnect.Load() || s.upload.Load() || s.Config.Get().SerialPort == "" || s.Device.Status()["connected"] == true {
		return
	}
	if !s.changes.TryLock() {
		return
	}
	defer s.changes.Unlock()
	if !s.Reconnect.Load() || s.Device.Status()["connected"] == true || s.upload.Load() {
		return
	}
	h := s.Config.Get()
	if h.SerialPort == "" {
		return
	}
	modes := []struct {
		baud int
		flow bool
	}{{h.Baud, h.FlowControl}}
	if h.Baud != 115200 || h.FlowControl {
		modes = append(modes, struct {
			baud int
			flow bool
		}{115200, false})
	}
	for _, mode := range modes {
		probe, cancel := context.WithTimeout(ctx, 6*time.Second)
		e := s.Device.Connect(probe, h.SerialPort, mode.baud, mode.flow)
		cancel()
		if e == nil {
			_ = s.Device.AutoPair(ctx)
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
}
func (s *Server) firmwareRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.Device.RPC(c, method, params)
}

func (s *Server) deviceConfigSchema(ctx context.Context) ([]any, error) {
	items := make([]any, 0)
	offset := 0
	total := -1
	for page := 0; page < deviceSchemaMaxPages; page++ {
		raw, err := s.Device.RPC(ctx, "config.schema", map[string]any{"offset": offset, "limit": deviceSchemaPageLimit})
		if err != nil {
			return nil, err
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return nil, errors.New("empty device configuration schema")
		}
		if trimmed[0] == '[' {
			if page != 0 {
				return nil, errors.New("device configuration schema changed pagination format")
			}
			if err = json.Unmarshal(trimmed, &items); err != nil {
				return nil, err
			}
			if len(items) > deviceSchemaMaxItems {
				return nil, errors.New("device configuration schema exceeds item limit")
			}
			return items, nil
		}
		var response struct {
			Items []any `json:"items"`
			Total *int  `json:"total"`
			Next  *int  `json:"next_offset"`
		}
		if err = json.Unmarshal(trimmed, &response); err != nil {
			return nil, err
		}
		if response.Total == nil || *response.Total < 0 || *response.Total > deviceSchemaMaxItems {
			return nil, errors.New("invalid device configuration schema total")
		}
		if total < 0 {
			total = *response.Total
		} else if total != *response.Total {
			return nil, errors.New("device configuration schema total changed during pagination")
		}
		if len(response.Items) > deviceSchemaPageLimit || len(items)+len(response.Items) > total {
			return nil, errors.New("invalid device configuration schema page size")
		}
		items = append(items, response.Items...)
		if response.Next == nil {
			if len(items) != total {
				return nil, errors.New("device configuration schema ended before total")
			}
			return items, nil
		}
		expected := offset + len(response.Items)
		if *response.Next != expected || *response.Next <= offset || *response.Next > total {
			return nil, errors.New("invalid device configuration schema next offset")
		}
		offset = *response.Next
	}
	return nil, errors.New("device configuration schema exceeds page limit")
}

func parseDeviceStateIdentity(raw json.RawMessage) (deviceStateIdentity, error) {
	var state struct {
		Session  *uint64 `json:"session"`
		Revision *uint64 `json:"revision"`
		Network  struct {
			NetworkEpoch *uint64 `json:"network_epoch"`
		} `json:"network"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return deviceStateIdentity{}, err
	}
	if state.Session == nil || state.Revision == nil || state.Network.NetworkEpoch == nil {
		return deviceStateIdentity{}, errors.New("state detail identity is incomplete")
	}
	return deviceStateIdentity{Session: *state.Session, Revision: *state.Revision, NetworkEpoch: *state.Network.NetworkEpoch}, nil
}

func (s *Server) pollDeviceRPC(ctx context.Context, budget time.Duration, method string, params any) (json.RawMessage, error) {
	if td, ok := s.Device.(tryRPCDevice); ok {
		return td.TryRPC(ctx, budget, method, params)
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return s.Device.RPC(callCtx, method, params)
}

func (s *Server) stateDetail(ctx context.Context, budget time.Duration, section string, params map[string]any, identity deviceStateIdentity) (stateDetailEnvelope, error) {
	params["section"] = section
	raw, err := s.pollDeviceRPC(ctx, budget, "state.detail", params)
	if err != nil {
		return stateDetailEnvelope{}, err
	}
	var response struct {
		Session      *uint64         `json:"session"`
		Revision     *uint64         `json:"revision"`
		NetworkEpoch *uint64         `json:"network_epoch"`
		Section      string          `json:"section"`
		Data         json.RawMessage `json:"data"`
	}
	if err = json.Unmarshal(raw, &response); err != nil {
		return stateDetailEnvelope{}, err
	}
	if response.Session == nil || response.Revision == nil || response.NetworkEpoch == nil {
		return stateDetailEnvelope{}, errors.New("state detail identity is incomplete")
	}
	detail := stateDetailEnvelope{Session: *response.Session, Revision: *response.Revision, NetworkEpoch: *response.NetworkEpoch, Section: response.Section, Data: response.Data}
	if detail.Section != section || detail.Session != identity.Session || detail.Revision != identity.Revision || detail.NetworkEpoch != identity.NetworkEpoch {
		return stateDetailEnvelope{}, errors.New("state detail changed during sampling")
	}
	if len(detail.Data) == 0 || bytes.Equal(bytes.TrimSpace(detail.Data), []byte("null")) {
		return stateDetailEnvelope{}, errors.New("state detail data is unavailable")
	}
	return detail, nil
}

func (s *Server) cellularDetail(ctx context.Context, budget time.Duration, identity deviceStateIdentity) (map[string]any, error) {
	detail, err := s.stateDetail(ctx, budget, "cellular", map[string]any{}, identity)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err = json.Unmarshal(detail.Data, &data); err != nil || data == nil {
		if err == nil {
			err = errors.New("cellular state detail must be an object")
		}
		return nil, err
	}
	return data, nil
}

func (s *Server) connectionsDetail(ctx context.Context, budget time.Duration, identity deviceStateIdentity) ([]any, error) {
	items := make([]any, 0)
	offset := 0
	total := -1
	for page := 0; page < connectionMaxPages; page++ {
		detail, err := s.stateDetail(ctx, budget, "connections", map[string]any{"offset": offset, "limit": connectionPageLimit}, identity)
		if err != nil {
			return nil, err
		}
		var data struct {
			Items []any `json:"items"`
			Total *int  `json:"total"`
			Next  *int  `json:"next_offset"`
		}
		if err = json.Unmarshal(detail.Data, &data); err != nil {
			return nil, err
		}
		if data.Total == nil || *data.Total < 0 || *data.Total > connectionMaxItems {
			return nil, errors.New("invalid connection detail total")
		}
		if total < 0 {
			total = *data.Total
		} else if total != *data.Total {
			return nil, errors.New("connection detail total changed during pagination")
		}
		if len(data.Items) > connectionPageLimit || len(items)+len(data.Items) > total {
			return nil, errors.New("invalid connection detail page size")
		}
		items = append(items, data.Items...)
		if data.Next == nil {
			if len(items) != total {
				return nil, errors.New("connection detail ended before total")
			}
			return items, nil
		}
		expected := offset + len(data.Items)
		if *data.Next != expected || *data.Next <= offset || *data.Next > total {
			return nil, errors.New("invalid connection detail next offset")
		}
		offset = *data.Next
	}
	return nil, errors.New("connection detail exceeds page limit")
}

func (s *Server) enrichDeviceState(ctx context.Context, budget time.Duration, raw json.RawMessage, state map[string]any) {
	network, ok := state["network"].(map[string]any)
	if !ok {
		return
	}
	_, hasNetworkEpoch := network["network_epoch"]
	_, hasCellular := network["cellular"]
	_, hasConnections := network["connections"]
	if !hasNetworkEpoch || !hasCellular {
		return
	}
	identity, err := parseDeviceStateIdentity(raw)
	errorsBySection := map[string]string{}
	if err != nil {
		errorsBySection["identity"] = err.Error()
	} else {
		if hasCellular {
			if detail, detailErr := s.cellularDetail(ctx, budget, identity); detailErr != nil {
				if !errors.Is(detailErr, device.ErrBusy) {
					errorsBySection["cellular"] = detailErr.Error()
				}
			} else {
				compact, _ := network["cellular"].(map[string]any)
				if compact == nil {
					compact = map[string]any{}
				}
				for key, value := range detail {
					compact[key] = value
				}
				network["cellular"] = compact
			}
		}
		if hasConnections {
			if detail, detailErr := s.connectionsDetail(ctx, budget, identity); detailErr != nil {
				if !errors.Is(detailErr, device.ErrBusy) {
					errorsBySection["connections"] = detailErr.Error()
				}
			} else {
				network["connections"] = detail
			}
		}
	}
	if len(errorsBySection) > 0 {
		state["detail_errors"] = errorsBySection
	}
}

func (s *Server) legacyWiFiProfiles(ctx context.Context) (map[string]any, error) {
	out := map[string]any{
		"paired":          true,
		"legacy_firmware": true,
		"profiles":        []map[string]any{},
	}
	raw, err := s.Device.RPC(ctx, "config.get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Effective map[string]any `json:"effective"`
		Persisted map[string]any `json:"persisted"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	for _, src := range []map[string]any{cfg.Effective, cfg.Persisted} {
		if src == nil {
			continue
		}
		if ssid, ok := src["wifi.ssid"].(string); ok && ssid != "" {
			hasPW, _ := src["wifi.password"].(bool)
			out["target_ssid"] = ssid
			out["profiles"] = []map[string]any{{
				"ssid":         ssid,
				"auto_connect": true,
				"has_password": hasPW,
			}}
			break
		}
	}
	return out, nil
}

func (s *Server) setManualConnectFailure(port, errMsg string) {
	s.mu.Lock()
	s.manualConnectPort = strings.TrimSpace(port)
	s.manualConnectErr = errMsg
	s.mu.Unlock()
}

func (s *Server) clearManualConnectFailure() {
	s.mu.Lock()
	s.manualConnectPort = ""
	s.manualConnectErr = ""
	s.mu.Unlock()
}

func (s *Server) effectiveDeviceStatus() map[string]any {
	raw := s.Device.Status()
	out := make(map[string]any, len(raw)+2)
	for k, v := range raw {
		out[k] = v
	}
	if out["connected"] == true {
		s.clearManualConnectFailure()
		return out
	}
	s.mu.RLock()
	mp, me := s.manualConnectPort, s.manualConnectErr
	s.mu.RUnlock()
	if mp != "" {
		out["port"] = mp
		if me != "" {
			out["last_error"] = me
		}
	}
	return out
}

func (s *Server) refresh(ctx context.Context) {
	status := s.effectiveDeviceStatus()
	receivedAt := time.Now().UTC()
	var previousDevice map[string]any
	s.mu.RLock()
	if previous, ok := s.snapshot["device"].(map[string]any); ok {
		previousDevice = previous
	}
	s.mu.RUnlock()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	d := any(nil)
	if status["paired"] == true && !s.upload.Load() {
		budget := 4 * time.Second
		if baud, ok := status["baud"].(int); ok && baud > 0 {
			wire := time.Duration(81920/baud+2) * time.Second
			if wire > budget {
				budget = wire
			}
		}
		r, e := s.pollDeviceRPC(ctx, budget, "state.get", map[string]any{})
		if e == nil {
			receivedAt = time.Now().UTC()
			var deviceState map[string]any
			if decodeErr := json.Unmarshal(r, &deviceState); decodeErr == nil {
				s.enrichDeviceState(ctx, budget, r, deviceState)
				normalizeTelemetry(deviceState, receivedAt)
				preserveTelemetrySampleTime(previousDevice, deviceState)
				d = deviceState
			} else {
				status["telemetry_error"] = decodeErr.Error()
			}
		} else if errors.Is(e, device.ErrBusy) {
			d = previousDevice
		} else {
			status["telemetry_error"] = e.Error()
		}
	}
	snap := map[string]any{"host": map[string]any{"uptime_seconds": int(time.Since(s.started).Seconds()), "active_requests": s.Gateway.Active(), "requests": s.Gateway.Requests.Load(), "failures": s.Gateway.Failures.Load(), "config_revision": s.Config.Revision(), "firmware_upload": s.upload.Load(), "heap_bytes": mem.HeapAlloc, "heap_system_bytes": mem.HeapSys, "goroutines": runtime.NumGoroutine()}, "device": d, "connected": status["connected"], "paired": status["paired"], "link": status, "sampled_at": time.Now().UTC()}
	networkEpochChanged := false
	s.mu.Lock()
	facts := map[string]any{"connected": status["connected"], "paired": status["paired"], "host_config_revision": s.Config.Revision()}
	if device, ok := d.(map[string]any); ok {
		facts["device_config_revision"] = device["revision"]
		if network, ok := device["network"].(map[string]any); ok {
			if netEpoch, exists := network["network_epoch"]; exists {
				facts["network_epoch"] = netEpoch
			}
			if wifiConnected, explicit := network["wifi_connected"].(bool); explicit {
				facts["wifi_connected"] = wifiConnected
			} else if connected, legacy := network["connected"]; legacy {
				facts["wifi_connected"] = connected
			}
			if connected, exists := network["connected"]; exists {
				facts["uplink_connected"] = connected
			}
			if activeUplink, exists := network["active_uplink"]; exists {
				facts["active_uplink"] = activeUplink
			}
			if cellular, ok := network["cellular"].(map[string]any); ok {
				for fact, field := range map[string]string{"cellular_phase": "phase", "cellular_transport": "effective_transport", "cellular_downgrade_reason": "downgrade_reason"} {
					if value, exists := cellular[field]; exists {
						facts[fact] = value
					}
				}
			}
		}
	}
	if s.observed == nil {
		s.observed = map[string]string{}
	}
	for key, value := range facts {
		current := fmt.Sprint(value)
		previous, exists := s.observed[key]
		if !exists || previous != current {
			if key == "network_epoch" && exists && previous != current {
				networkEpochChanged = true
			}
			s.eventID++
			s.history = append(s.history, map[string]any{"id": s.eventID, "time": time.Now().UTC(), "field": key, "value": value})
			s.observed[key] = current
		}
	}
	if len(s.history) > 256 {
		s.history = s.history[len(s.history)-256:]
	}
	snap["recent_changes"] = append([]map[string]any{}, s.history...)
	snap["llm"] = s.Gateway.Statistics()
	s.snapshot = snap
	s.mu.Unlock()
	if networkEpochChanged && s.Gateway != nil {
		s.Gateway.CloseIdleConnections()
	}
}

// preserveTelemetrySampleTime keeps a device sample's own timestamp stable
// while the management poll is refreshed. The comparison is deliberately
// limited to the same device session and source uptime sample; a new session
// or sample receives a new normalized anchor.
func preserveTelemetrySampleTime(previous, current map[string]any) {
	if previous == nil || current == nil {
		return
	}
	prevSession, prevOK := telemetrySession(previous["session"])
	curSession, curOK := telemetrySession(current["session"])
	if !prevOK || !curOK || prevSession != curSession {
		return
	}
	prevTelemetry, prevOK := previous["telemetry"].(map[string]any)
	curTelemetry, curOK := current["telemetry"].(map[string]any)
	if !prevOK || !curOK {
		return
	}
	for field, currentRaw := range curTelemetry {
		currentEntry, ok := currentRaw.(map[string]any)
		if !ok {
			continue
		}
		previousEntry, ok := prevTelemetry[field].(map[string]any)
		if !ok {
			continue
		}
		currentUptime, currentHas := telemetryNumber(currentEntry["source_uptime_ms"], "source_uptime_ms")
		previousUptime, previousHas := telemetryNumber(previousEntry["source_uptime_ms"], "source_uptime_ms")
		if !currentHas || !previousHas || currentUptime < 0 || previousUptime < 0 || currentUptime != previousUptime {
			continue
		}
		if sampled, ok := previousEntry["sampled_at"]; ok {
			currentEntry["sampled_at"] = sampled
		}
	}
}

func telemetrySession(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, v != ""
	case float64:
		return strconv.FormatUint(uint64(v), 10), v >= 0 && v == float64(uint64(v))
	case uint64:
		return strconv.FormatUint(v, 10), true
	case int:
		return strconv.Itoa(v), v >= 0
	default:
		return "", false
	}
}

// normalizeTelemetry keeps hardware freshness explicit. Older firmware simply
// produces unavailable fields; zero is never substituted for a missing sample.
func normalizeTelemetry(state map[string]any, sampledAt time.Time) {
	if state == nil {
		return
	}
	// New firmware publishes a nested, device-sampled contract. Keep it intact
	// for diagnostics while projecting the flat names consumed by the dashboard.
	raw, hasRaw := state["telemetry"].(map[string]any)
	if hasRaw {
		state["hardware_telemetry"] = raw
	}
	sourceAt := sampledAt
	var sourceUptime uint64
	rawTimingValid := !hasRaw
	rawTimingReason := ""
	if hasRaw {
		if sampleMS, ok := telemetryNumber(raw["sampled_at_ms"], "sampled_at_ms"); ok {
			sourceUptime = uint64(sampleMS)
			if stateMS, ok := telemetryNumber(state["sample_time_ms"], "sample_time_ms"); ok && stateMS >= sampleMS && stateMS-sampleMS < 24*60*60*1000 {
				sourceAt = sampledAt.Add(-time.Duration(stateMS-sampleMS) * time.Millisecond)
				rawTimingValid = true
			} else {
				rawTimingReason = "invalid_sample_timestamp"
			}
		} else {
			rawTimingReason = "missing_sample_timestamp"
		}
	}
	telemetry := map[string]any{}
	setMetric := func(field string, value any, source string, valid bool, reason string) {
		if hasRaw && !rawTimingValid {
			value, valid, reason = nil, false, rawTimingReason
		}
		entry := map[string]any{"value": value, "sampled_at": sourceAt, "source": source, "valid": valid}
		if sourceUptime != 0 {
			entry["source_uptime_ms"] = sourceUptime
		}
		if !valid {
			if reason == "" {
				reason = "not_provided_by_firmware"
			}
			entry["unavailable_reason"] = reason
		}
		telemetry[field] = entry
	}
	if hasRaw {
		source := "device_state.telemetry"
		if cpu, ok := raw["cpu"].(map[string]any); ok {
			if rawSource, ok := cpu["source"].(string); ok && rawSource != "" {
				source = rawSource
			}
			valid, _ := cpu["valid"].(bool)
			reason, _ := cpu["reason"].(string)
			if number, ok := telemetryNumber(cpu["average_percent"], "cpu_load_percent"); ok && valid {
				setMetric("cpu_load_percent", number, source+".cpu", true, "")
			} else {
				setMetric("cpu_load_percent", nil, source+".cpu", false, reason)
			}
			if cores, ok := cpu["per_core_percent"].([]any); ok && len(cores) > 0 && valid {
				values := make([]any, 0, len(cores))
				coresValid := true
				for _, value := range cores {
					n, good := telemetryNumber(value, "cpu_load_percent")
					if !good {
						coresValid = false
						break
					}
					values = append(values, n)
				}
				if coresValid {
					setMetric("cpu_load_percent_per_core", values, source+".cpu", true, "")
				} else {
					setMetric("cpu_load_percent_per_core", nil, source+".cpu", false, reason)
				}
			} else {
				setMetric("cpu_load_percent_per_core", nil, source+".cpu", false, reason)
			}
		} else {
			setMetric("cpu_load_percent", nil, source+".cpu", false, "missing_cpu_metric")
			setMetric("cpu_load_percent_per_core", nil, source+".cpu", false, "missing_cpu_metric")
		}
		if memory, ok := raw["memory"].(map[string]any); ok {
			valid, _ := memory["valid"].(bool)
			internalValid, hasInternalValid := memory["internal_valid"].(bool)
			psramValid, hasPsramValid := memory["psram_valid"].(bool)
			if !hasInternalValid {
				internalValid = valid
			}
			if !hasPsramValid {
				psramValid = valid
			}
			reason, _ := memory["reason"].(string)
			memorySource := "device_state.telemetry.memory"
			if rawSource, ok := memory["source"].(string); ok && rawSource != "" {
				memorySource = rawSource
			}
			internalTotal, internalTotalOK := telemetryNumber(memory["internal_total_bytes"], "internal_total")
			psramTotal, psramTotalOK := telemetryNumber(memory["psram_total_bytes"], "psram_total")
			for _, item := range []struct{ field, key string }{{"internal_free", "internal_free_bytes"}, {"psram_free", "psram_free_bytes"}, {"internal_total", "internal_total_bytes"}, {"psram_total", "psram_total_bytes"}} {
				n, good := telemetryNumber(memory[item.key], item.field)
				if good && strings.Contains(item.key, "_total_bytes") && n <= 0 {
					good = false
				}
				if item.field == "internal_free" {
					good = good && internalValid && internalTotalOK && n <= internalTotal
				} else if item.field == "psram_free" {
					good = good && psramValid && psramTotalOK && n <= psramTotal
				} else if item.field == "internal_total" {
					good = good && internalValid
				} else if item.field == "psram_total" {
					good = good && psramValid
				}
				if good {
					setMetric(item.field, n, memorySource, true, "")
				} else {
					setMetric(item.field, nil, memorySource, false, reason)
				}
			}
		} else {
			for _, field := range []string{"internal_free", "psram_free", "internal_total", "psram_total"} {
				setMetric(field, nil, source+".memory", false, "missing_memory_metric")
			}
		}
		if temperature, ok := raw["temperature"].(map[string]any); ok {
			temperatureSource := "device_state.telemetry.temperature"
			if rawSource, ok := temperature["source"].(string); ok && rawSource != "" {
				temperatureSource = rawSource
			}
			valid, _ := temperature["valid"].(bool)
			reason, _ := temperature["reason"].(string)
			if n, good := telemetryNumber(temperature["celsius"], "chip_temperature_c"); good && valid {
				setMetric("chip_temperature_c", n, temperatureSource, true, "")
			} else {
				setMetric("chip_temperature_c", nil, temperatureSource, false, reason)
			}
		} else {
			setMetric("chip_temperature_c", nil, source+".temperature", false, "missing_temperature_metric")
		}
		state["telemetry"] = telemetry
		return
	}
	for _, field := range []string{"cpu_load_percent", "internal_free", "psram_free", "chip_temperature_c"} {
		lookup := []string{field}
		if field == "chip_temperature_c" {
			lookup = []string{"chip_temperature_c", "chip_temp_c", "temperature_c", "temperature_celsius"}
		}
		found := false
		invalidSource := ""
		for _, name := range lookup {
			if value, ok := state[name]; ok {
				number, valid := telemetryNumber(value, field)
				if valid {
					setMetric(field, number, "device_state."+name, true, "")
					found = true
					break
				}
				if invalidSource == "" {
					invalidSource = "device_state." + name
				}
			}
		}
		if found {
			continue
		}
		if memory, ok := state["memory"].(map[string]any); ok {
			if field == "internal_free" {
				if value, exists := memory["internal_free"]; exists {
					if number, valid := telemetryNumber(value, field); valid {
						setMetric(field, number, "device_state.memory.internal_free", true, "")
						continue
					}
					invalidSource = "device_state.memory.internal_free"
				}
			}
			if field == "psram_free" {
				if value, exists := memory["psram_free"]; exists {
					if number, valid := telemetryNumber(value, field); valid {
						setMetric(field, number, "device_state.memory.psram_free", true, "")
						continue
					}
					invalidSource = "device_state.memory.psram_free"
				}
			}
		}
		reason := "not_provided_by_firmware"
		source := "device_state"
		if invalidSource != "" {
			reason, source = "invalid_firmware_value", invalidSource
		}
		setMetric(field, nil, source, false, reason)
	}
	state["telemetry"] = telemetry
}

func telemetryNumber(value any, field string) (float64, bool) {
	var number float64
	switch v := value.(type) {
	case float64:
		number = v
	case float32:
		number = float64(v)
	case int:
		number = float64(v)
	case int32:
		number = float64(v)
	case int64:
		number = float64(v)
	case uint:
		number = float64(v)
	case uint32:
		number = float64(v)
	case uint64:
		number = float64(v)
	default:
		return 0, false
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	switch field {
	case "cpu_load_percent":
		return number, number >= 0 && number <= 100
	case "sampled_at_ms", "sample_time_ms":
		// Monotonic uptime is unsigned and must be representable in a Go
		// duration before converting the device interval to wall time.
		return number, number >= 0 && number <= 9e15
	case "internal_free", "psram_free":
		return number, number >= 0
	default:
		return number, true
	}
}
func (s *Server) Snapshot() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]any, len(s.snapshot))
	for k, v := range s.snapshot {
		out[k] = v
	}
	return out
}

func (s *Server) liveSnapshot() map[string]any {
	out := s.Snapshot()
	if _, ok := out["link"]; ok {
		if _, hasConn := out["connection"]; !hasConn {
			out["connection"] = out["link"]
		}
	} else if _, hasConn := out["connection"]; !hasConn {
		if s.Device != nil {
			st := s.effectiveDeviceStatus()
			out["connection"] = st
			out["link"] = st
		}
	}
	if _, ok := out["connected"]; !ok {
		if s.Device != nil {
			st := s.effectiveDeviceStatus()
			out["connected"] = st["connected"]
			out["paired"] = st["paired"]
		} else {
			out["connected"] = false
			out["paired"] = false
		}
	}
	out["llm"] = s.Gateway.Statistics()
	out["llm_sampled_at"] = time.Now().UTC()
	return out
}
func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func errReply(w http.ResponseWriter, status int, e error) {
	gateway.WriteError(w, status, "management_error", e.Error())
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeLimit(w, r, v, 64*1024)
}
func decodeLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		return e
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return errors.New("one JSON value required")
	}
	return nil
}
func (s *Server) originAllowed(r *http.Request) bool {
	// Cross-site browser fetches must never bootstrap or use local management.
	// CLI clients omit Fetch Metadata; normal same-origin fetches use same-origin.
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	_, port, e := net.SplitHostPort(s.ActualAdmin)
	if e != nil {
		return false
	}
	host, hp, e := net.SplitHostPort(r.Host)
	if e != nil || hp != port {
		return false
	}
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, e := url.Parse(origin)
	return e == nil && u.Scheme == "http" && u.Host == r.Host && u.Path == "" && u.RawQuery == ""
}
func (s *Server) cookie() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	v := strconv.FormatInt(time.Now().Add(8*time.Hour).Unix(), 10) + "." + base64.RawURLEncoding.EncodeToString(b)
	mac := hmac.New(sha256.New, []byte(s.Token))
	mac.Write([]byte(v))
	return v + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (s *Server) authorized(r *http.Request) bool {
	if gateway.Authorized(r.Header.Get("Authorization"), s.Token) {
		return true
	}
	c, e := r.Cookie("uart2llm_session")
	if e != nil {
		return false
	}
	p := strings.Split(c.Value, ".")
	if len(p) != 3 {
		return false
	}
	expiry, e := strconv.ParseInt(p[0], 10, 64)
	if e != nil || time.Now().Unix() > expiry {
		return false
	}
	v := p[0] + "." + p[1]
	mac := hmac.New(sha256.New, []byte(s.Token))
	mac.Write([]byte(v))
	signature, e := base64.RawURLEncoding.DecodeString(p[2])
	return e == nil && hmac.Equal(signature, mac.Sum(nil))
}
type flashPresetInfo struct {
	ID                   string   `json:"id"`
	Label                string   `json:"label"`
	Available            bool     `json:"available"`
	Builtin              bool     `json:"builtin,omitempty"`
	Version              string   `json:"version,omitempty"`
	Segments             int      `json:"segments"`
	TotalBytes           int      `json:"total_bytes"`
	RecommendedPortKinds []string `json:"recommended_port_kinds"`
	MissingReason        string   `json:"missing_reason,omitempty"`
}

func (s *Server) candidatePresetDirs(id string) []string {
	if s.FirmwarePresetDirs != nil {
		if dirs, ok := s.FirmwarePresetDirs[id]; ok {
			return dirs
		}
	}
	var dirs []string
	var rels []string
	if id == "usb" {
		rels = []string{
			filepath.Join("firmware", "build-usb"),
			filepath.Join("firmware", "usb-validation"),
			filepath.Join("firmware", "usb"),
		}
	} else {
		rels = []string{
			filepath.Join("firmware", "build"),
			filepath.Join("firmware", "uart"),
		}
	}
	for _, rel := range rels {
		dirs = append(dirs, rel)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		for _, rel := range rels {
			dirs = append(dirs, filepath.Join(exeDir, rel))
		}
	}
	return dirs
}

func (s *Server) resolvePresetBundle(id string) (string, *espflash.Bundle, error) {
	var lastErr error
	for _, dir := range s.candidatePresetDirs(id) {
		b, err := espflash.LoadBundle(dir)
		if err == nil {
			return dir, b, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("未找到固件构建产物")
	}
	return "", nil, lastErr
}

func (s *Server) flashBlankPresets(w http.ResponseWriter, r *http.Request) {
	if s.FirmwarePresetDirs == nil {
		item := flashPresetInfo{
			ID:                   "universal",
			Label:                "内置通用双模固件（原生 USB + UART 自动识别）",
			Builtin:              true,
			RecommendedPortKinds: []string{"esp32_native_usb", "usb_uart_bridge"},
		}
		if b, meta, err := espflash.LoadEmbeddedBundle(); err == nil {
			item.Available = true
			item.Version = meta.Version
			item.Segments = len(b.Segments)
			for _, seg := range b.Segments {
				item.TotalBytes += len(seg.Data)
			}
		} else {
			item.MissingReason = err.Error()
		}
		send(w, 200, map[string]any{"presets": []flashPresetInfo{item}})
		return
	}
	presets := []struct {
		id    string
		label string
		kinds []string
	}{
		{"usb", "原生 USB 固件（ESP32-S3 USB 口直连 · 推荐）", []string{"esp32_native_usb"}},
		{"uart", "UART 串口桥接固件（CH340 / CP210x）", []string{"usb_uart_bridge"}},
	}
	out := make([]flashPresetInfo, 0, len(presets))
	for _, p := range presets {
		item := flashPresetInfo{
			ID:                   p.id,
			Label:                p.label,
			RecommendedPortKinds: p.kinds,
		}
		if _, b, err := s.resolvePresetBundle(p.id); err == nil {
			item.Available = true
			item.Segments = len(b.Segments)
			for _, seg := range b.Segments {
				item.TotalBytes += len(seg.Data)
			}
		} else {
			item.MissingReason = err.Error()
		}
		out = append(out, item)
	}
	send(w, 200, map[string]any{"presets": out})
}

func detectUSBResetForPort(portName, preset string) bool {
	if list, err := serialport.List(); err == nil {
		for _, p := range list {
			if strings.EqualFold(strings.TrimSpace(p.Name), strings.TrimSpace(portName)) {
				switch p.Kind {
				case "esp32_native_usb":
					return true
				case "usb_uart_bridge":
					return false
				}
			}
		}
	}
	return preset != "uart"
}

func (s *Server) flashBlank(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Port        string `json:"port"`
		Preset      string `json:"preset"`
		AutoConnect *bool  `json:"auto_connect"`
	}
	if err := decode(w, r, &in); err != nil {
		errReply(w, 400, err)
		return
	}
	portName := strings.TrimSpace(in.Port)
	if portName == "" {
		errReply(w, 400, errors.New("serial port is required"))
		return
	}
	preset := strings.TrimSpace(strings.ToLower(in.Preset))
	if preset == "" {
		preset = "universal"
	}
	if preset != "universal" && preset != "usb" && preset != "uart" {
		errReply(w, 400, errors.New("preset must be 'universal', 'usb' or 'uart'"))
		return
	}
	var bundle *espflash.Bundle
	var err error
	if s.FirmwarePresetDirs == nil {
		bundle, _, err = espflash.LoadEmbeddedBundle()
	} else {
		_, bundle, err = s.resolvePresetBundle(preset)
	}
	if err != nil {
		errReply(w, 404, fmt.Errorf("未找到 %s 固件产物：%w", preset, err))
		return
	}
	if !s.upload.CompareAndSwap(false, true) {
		errReply(w, 409, errors.New("firmware maintenance is already in progress"))
		return
	}
	defer s.upload.Store(false)

	if s.Gateway != nil && !s.Gateway.Pause() {
		errReply(w, 409, errors.New("finish active API requests or pending configuration before flashing firmware"))
		return
	}
	defer func() {
		if s.Gateway != nil {
			s.Gateway.Resume()
		}
	}()

	autoConnect := in.AutoConnect == nil || *in.AutoConnect
	prevReconnect := s.Reconnect.Swap(false)

	// Release active serial link before entering ROM download mode.
	s.Device.Disconnect()
	time.Sleep(120 * time.Millisecond)

	baseOpener := s.FlashPortOpener
	if baseOpener == nil {
		baseOpener = func(name string, baud int) (serialport.Port, error) {
			return serialport.Open(name, baud, false)
		}
	}
	var portMu sync.Mutex
	var activePort serialport.Port
	opener := func(name string, baud int) (serialport.Port, error) {
		p, oerr := baseOpener(name, baud)
		if oerr == nil {
			portMu.Lock()
			activePort = p
			portMu.Unlock()
		}
		return p, oerr
	}
	port, err := opener(portName, 115200)
	if err != nil {
		if prevReconnect && s.Config.Get().SerialPort != "" {
			s.Reconnect.Store(true)
		}
		errReply(w, 502, fmt.Errorf("无法打开串口 %s：%w", portName, err))
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	emitJSON := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}

	fl := espflash.New(port, portName, detectUSBResetForPort(portName, preset))
	fl.AutoFallbackReset = s.FlashPortOpener == nil
	fl.Opener = opener
	if s.FlashPortOpener != nil {
		fl.Sleep = func(time.Duration) {}
	}
	fl.Progress = func(ev espflash.ProgressEvent) {
		emitJSON(ev)
	}

	// Detach from r.Context() once flashing starts so an accidental browser refresh
	// does not leave the ESP32-S3 with an erased partition, while forcefully closing
	// the serial port if the 5-minute safety deadline expires.
	flashCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	stopAbort := context.AfterFunc(flashCtx, func() {
		portMu.Lock()
		p := activePort
		portMu.Unlock()
		if p != nil {
			_ = p.Close()
		}
	})
	err = fl.FlashBundle(flashCtx, bundle)
	stopAbort()
	cancel()
	portMu.Lock()
	activePort = nil
	portMu.Unlock()
	if fl.Port != nil {
		_ = fl.Port.Close()
		fl.Port = nil
	}
	if err != nil {
		emitJSON(map[string]any{"stage": "error", "error": err.Error(), "detail": err.Error()})
		return
	}

	connected := false
	if autoConnect {
		emitJSON(map[string]any{"stage": "connecting", "percent": 100, "detail": "烧录完成，等待开发板启动并自动连接..."})
		if s.FlashPortOpener == nil {
			time.Sleep(1100 * time.Millisecond)
		}
		connCtx, connCancel := context.WithTimeout(context.Background(), 30*time.Second)
		// Freshly flashed universal firmware always boots at 115200 / no flow control.
		if err := s.Device.Connect(connCtx, portName, 115200, false); err == nil {
			connected = true
			if st := s.Device.Status(); st["paired"] != true {
				if ae := s.Device.AutoPair(connCtx); ae != nil && !errors.Is(ae, credentials.ErrNotFound) {
					s.Log("warning", "flash-blank automatic pairing failed: "+ae.Error())
					if st2 := s.Device.Status(); st2["connected"] != true {
						if reconnErr := s.Device.Connect(connCtx, portName, 115200, false); reconnErr != nil {
							connected = false
						}
					}
				}
			}
			if connected {
				s.clearManualConnectFailure()
				portRaw, _ := json.Marshal(portName)
				baudRaw, _ := json.Marshal(115200)
				flowRaw, _ := json.Marshal(false)
				_, _ = s.Config.Update(map[string]json.RawMessage{
					"serial_port":  portRaw,
					"baud":         baudRaw,
					"flow_control": flowRaw,
				})
				s.Reconnect.Store(true)
			}
			s.refresh(connCtx)
		}
		connCancel()
	}

	emitJSON(map[string]any{
		"stage":     "done",
		"percent":   100,
		"connected": connected,
		"detail":    "空板固件烧录完成。",
	})
}

func (s *Server) chatStore() *sessions.ChatStore {
	s.chatStoreOnce.Do(func() {
		if s.ChatStore == nil && s.Config != nil {
			s.ChatStore = sessions.NewChatStore(s.Config.Dir())
		}
	})
	return s.ChatStore
}

func (s *Server) serveChatSessions(w http.ResponseWriter, r *http.Request, path string) {
	store := s.chatStore()
	if store == nil {
		errReply(w, http.StatusServiceUnavailable, errors.New("chat store unavailable"))
		return
	}
	if path == "/chat-sessions" {
		if r.Method != "GET" {
			errReply(w, http.StatusMethodNotAllowed, errors.New("GET required"))
			return
		}
		threads, err := store.List()
		if err != nil {
			errReply(w, http.StatusInternalServerError, err)
			return
		}
		send(w, http.StatusOK, map[string]any{"threads": threads})
		return
	}
	id := strings.TrimPrefix(path, "/chat-sessions/")
	if id == "" || strings.Contains(id, "/") {
		errReply(w, http.StatusNotFound, errors.New("unknown chat session path"))
		return
	}
	switch r.Method {
	case "PUT":
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var thread sessions.ChatThread
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&thread); err != nil {
			errReply(w, http.StatusBadRequest, err)
			return
		}
		thread.ID = id
		saved, err := store.Upsert(thread)
		if err != nil {
			errReply(w, http.StatusBadRequest, err)
			return
		}
		send(w, http.StatusOK, map[string]any{"thread": saved})
	case "DELETE":
		deleted, err := store.Delete(id)
		if err != nil {
			errReply(w, http.StatusBadRequest, err)
			return
		}
		if !deleted {
			errReply(w, http.StatusNotFound, errors.New("chat thread not found"))
			return
		}
		send(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
	default:
		errReply(w, http.StatusMethodNotAllowed, errors.New("PUT or DELETE required"))
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if !s.originAllowed(r) {
		errReply(w, 403, errors.New("invalid local origin or host"))
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/admin/v1")
	if path == "/session" && r.Method == "POST" {
		kind, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil || kind != "application/json" {
			errReply(w, 415, errors.New("local browser session requires application/json"))
			return
		}
		var in struct {
			Ticket string `json:"ticket"`
			Token  string `json:"token"`
		}
		if e := decode(w, r, &in); e != nil {
			errReply(w, 400, e)
			return
		}
		if s.BootstrapTicket != "" {
			okTicket := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(in.Ticket)), []byte(s.BootstrapTicket)) == 1
			okToken := s.Token != "" && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(in.Token)), []byte(s.Token)) == 1
			if !okTicket && !okToken {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				if strings.TrimSpace(in.Token) != "" {
					_, _ = w.Write([]byte(`{"error":{"code":"bootstrap_required","message":"invalid_admin_token: admin token rejected"}}`))
				} else {
					_, _ = w.Write([]byte(`{"error":{"code":"bootstrap_required","message":"bootstrap_required: open console from system tray or provide admin token"}}`))
				}
				return
			}
		}
		http.SetCookie(w, &http.Cookie{Name: "uart2llm_session", Value: s.cookie(), Path: "/admin/v1", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 28800})
		send(w, 200, map[string]bool{"authenticated": true})
		return
	}
	if !s.authorized(r) {
		errReply(w, 401, errors.New("administration authentication required"))
		return
	}
	if path == "/session" && r.Method == "DELETE" {
		http.SetCookie(w, &http.Cookie{Name: "uart2llm_session", Path: "/admin/v1", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
		send(w, 200, map[string]bool{"authenticated": false})
		return
	}
	if path == "/events" && r.Method == "GET" {
		s.streamEvents(w, r)
		return
	}
	if path == "/playground/chat" && r.Method == "POST" {
		s.servePlaygroundChat(w, r)
		return
	}
	if path == "/chat-sessions" || strings.HasPrefix(path, "/chat-sessions/") {
		s.serveChatSessions(w, r, path)
		return
	}
	refreshesDiscovery := r.Method == "POST" && path == "/openai/discovery"
	if r.Method != "GET" && !refreshesDiscovery {
		if !s.changes.TryLock() {
			errReply(w, 409, errors.New("another management operation is in progress"))
			return
		}
		defer s.changes.Unlock()
	}
	if path == "/firmware" && r.Method == "POST" {
		s.firmware(w, r)
		return
	}
	if path == "/firmware/builtin" && r.Method == "POST" {
		s.firmwareBuiltin(w, r)
		return
	}
	if path == "/flash-blank/presets" && r.Method == "GET" {
		s.flashBlankPresets(w, r)
		return
	}
	if path == "/flash-blank" && r.Method == "POST" {
		s.flashBlank(w, r)
		return
	}
	if s.upload.Load() && r.Method != "GET" {
		errReply(w, 409, errors.New("configuration and lifecycle changes are unavailable during firmware maintenance"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	if s.serveAggregation(w, r.WithContext(ctx), path) {
		return
	}
	var result any
	var e error
	switch r.Method + " " + path {
	case "GET /openapi.json":
		result = json.RawMessage(openAPIDocument)
	case "GET /state":
		result = s.liveSnapshot()
		result.(map[string]any)["connection"] = s.effectiveDeviceStatus()
	case "GET /metrics":
		stats := s.Gateway.Statistics()
		if r.URL.Query().Get("period") == "" && r.URL.Query().Get("bucket") == "" {
			result = stats
		} else {
			q, qe := gateway.ParseUsageQueryWithLocation(r.URL.Query(), time.Now().UTC(), time.Local)
			if qe != nil {
				errReply(w, 400, qe)
				return
			}
			result = map[string]any{"statistics": stats, "usage": s.Gateway.Usage(q)}
		}
	case "GET /providers":
		h, revision := s.Config.Snapshot()
		result = s.providerSnapshot(h, revision)
	case "PUT /providers":
		var in struct {
			Providers []config.Provider      `json:"providers"`
			Mappings  *[]config.ModelMapping `json:"model_mappings"`
			Revision  *uint64                `json:"revision"`
		}
		// Provider writes may carry the complete model catalog. Keep the same
		// bounded payload allowance as PUT /model-mappings (plus provider
		// metadata), otherwise a valid catalog over 64 KiB cannot be saved.
		if e = decodeLimit(w, r, &in, config.MaxModelMappingsBytes+64*1024); e == nil {
			providers := config.NormalizeProviders(in.Providers)
			var raw json.RawMessage
			raw, _ = json.Marshal(providers)
			values := map[string]json.RawMessage{"providers": raw}
			if in.Mappings != nil {
				values["model_mappings"], e = json.Marshal(*in.Mappings)
				if e != nil {
					break
				}
			}
			var updated config.Host
			updated, e = s.Config.UpdateAtRevision(values, in.Revision)
			if e == nil {
				// Start bounded named-provider capability discovery after the new
				// revision is committed; request-time lazy discovery remains the
				// fallback for providers without a configured credential yet.
				if updated.Providers != nil {
					for _, provider := range *updated.Providers {
						if key, keyErr := s.Secrets.Get(provider.CredentialRef); keyErr == nil {
							s.Gateway.ScheduleProviderDiscovery(context.Background(), updated, provider, key, s.Config.Revision())
						}
					}
				}
				result = s.providerSnapshot(updated, s.Config.Revision())
			}
		}
	case "GET /model-mappings":
		h, revision := s.Config.Snapshot()
		mappings := []config.ModelMapping{}
		if h.ModelMappings != nil {
			mappings = *h.ModelMappings
		}
		result = map[string]any{"model_mappings": config.SortMappings(mappings), "revision": revision}
	case "PUT /model-mappings":
		var in struct {
			Mappings []config.ModelMapping `json:"model_mappings"`
			Revision *uint64               `json:"revision"`
		}
		if e = decodeLimit(w, r, &in, config.MaxModelMappingsBytes+64*1024); e == nil {
			var raw json.RawMessage
			raw, _ = json.Marshal(in.Mappings)
			var updated config.Host
			updated, e = s.Config.UpdateAtRevision(map[string]json.RawMessage{"model_mappings": raw}, in.Revision)
			if e == nil {
				mappings := []config.ModelMapping{}
				if updated.ModelMappings != nil {
					mappings = config.SortMappings(*updated.ModelMappings)
				}
				result = map[string]any{"model_mappings": mappings, "revision": s.Config.Revision()}
			}
		}
	case "POST /provider-models":
		var in struct {
			ProviderID string  `json:"provider_id"`
			Revision   *uint64 `json:"revision"`
		}
		if e = decode(w, r, &in); e != nil {
			break
		}
		if strings.TrimSpace(in.ProviderID) == "" {
			e = errors.New("provider_id is required")
			break
		}
		h, revision := s.Config.Snapshot()
		if in.Revision != nil && *in.Revision != revision {
			e = errors.New("configuration revision conflict")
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
			e = errors.New("provider is not configured")
			break
		}
		var models []string
		var catalogPath string
		models, catalogPath, e = s.Gateway.FetchProviderModels(ctx, h, provider)
		if e != nil {
			break
		}
		var updated config.Host
		var updatedRevision uint64
		var added int
		updated, updatedRevision, added, e = s.Config.AddProviderModelsAtRevision(provider.ID, models, revision)
		if e == nil {
			if key, keyErr := s.Secrets.Get(provider.CredentialRef); keyErr == nil {
				s.Gateway.ScheduleProviderDiscovery(context.Background(), updated, provider, key, updatedRevision)
			}
			result = s.providerSnapshot(updated, updatedRevision)
			result.(map[string]any)["discovered_models"] = models
			result.(map[string]any)["added"] = added
			result.(map[string]any)["catalog_path"] = catalogPath
		}
	case "GET /models":
		// Reuse the complete authenticated gateway path: capacity, TLS and the
		// device dialer. Never use a desktop HTTP client as a network fallback.
		selector := r.URL.Query().Get("protocol")
		if selector == "openai" {
			selector = "chat"
		}
		protocol := gateway.Protocol(selector)
		if protocol == "" {
			protocol = gateway.ProtocolChat
		}
		if protocol != gateway.ProtocolChat && protocol != gateway.ProtocolResponses && protocol != gateway.ProtocolAnthropic {
			errReply(w, 400, errors.New("protocol must be openai, chat, responses or anthropic"))
			return
		}
		upstream := r.Clone(r.Context())
		endpoint := *r.URL
		endpoint.Path, endpoint.RawPath, endpoint.RawQuery = "/models", "", ""
		upstream.URL = &endpoint
		upstream.RequestURI = "/models"
		upstream.Header = make(http.Header)
		upstream.Header.Set("Authorization", "Bearer "+s.Gateway.Token)
		if protocol == gateway.ProtocolAnthropic {
			upstream.Header.Set("anthropic-version", "2023-06-01")
		}
		s.Gateway.ServeModels(w, upstream, protocol)
		return
	case "GET /openai/discovery":
		result = s.Gateway.OpenAIDiscovery()
	case "POST /openai/discovery":
		result = s.Gateway.RefreshOpenAIDiscovery(ctx)
	case "POST /openai/migrate":
		var in struct {
			Source string `json:"source"`
		}
		if e = decode(w, r, &in); e != nil {
			break
		}
		h := s.Config.Get()
		if h.OpenAIUnified {
			e = errors.New("OpenAI configuration is already unified")
			break
		}
		var candidate config.Host
		candidate, e = h.ResolveOpenAIMigration(in.Source)
		if e != nil {
			break
		}
		credentialName := candidate.OpenAICredentialSlot()
		var credential string
		credential, e = s.Secrets.Get(credentialName)
		if e != nil || strings.TrimSpace(credential) == "" {
			e = errors.New("selected OpenAI credential is not configured")
			break
		}
		var migrated config.Host
		migrated, e = s.Config.MigrateOpenAI(in.Source)
		if e == nil {
			s.Gateway.InvalidateOpenAIDiscovery()
			result = map[string]any{"migrated": true, "source": in.Source, "host": migrated, "affects_anthropic_shared": migrated.AnthropicEnabled && migrated.AnthropicKeySource == "shared"}
		}
	case "POST /proxy/pause":
		var p struct {
			Paused *bool `json:"paused"`
		}
		if e = decode(w, r, &p); e != nil {
			break
		}
		if p.Paused == nil {
			e = errors.New("paused boolean required")
			break
		}
		s.Gateway.SetUserPaused(*p.Paused)
		result = map[string]any{"paused": s.Gateway.UserPaused(), "active": s.Gateway.Active()}
	case "GET /ports":
		result, e = serialport.List()
	case "GET /capabilities":
		h := s.Config.Get()
		discovery := s.Gateway.OpenAIDiscovery()
		responsesOperations := []map[string]string{
			{"method": "POST", "path": "/v1/responses"}, {"method": "POST", "path": "/v1/responses/compact"}, {"method": "POST", "path": "/v1/responses/input_tokens"},
			{"method": "GET", "path": "/v1/responses/{id}"}, {"method": "DELETE", "path": "/v1/responses/{id}"}, {"method": "POST", "path": "/v1/responses/{id}/cancel"}, {"method": "GET", "path": "/v1/responses/{id}/input_items"},
		}
		anthropicOperations := []map[string]string{
			{"method": "POST", "path": "/anthropic/v1/messages"}, {"method": "POST", "path": "/anthropic/v1/messages/count_tokens"},
			{"method": "GET", "path": "/anthropic/v1/models"}, {"method": "GET", "path": "/anthropic/v1/models/{id}"},
			{"method": "GET", "path": "/anthropic/v1/files"}, {"method": "POST", "path": "/anthropic/v1/files"}, {"method": "GET", "path": "/anthropic/v1/files/{id}"}, {"method": "DELETE", "path": "/anthropic/v1/files/{id}"}, {"method": "GET", "path": "/anthropic/v1/files/{id}/content"},
			{"method": "POST", "path": "/v1/messages"}, {"method": "POST", "path": "/v1/messages/count_tokens"},
		}
		hostVersion := strings.TrimSpace(s.Version)
		if hostVersion == "" {
			hostVersion = "0.6.1"
		}
		result = map[string]any{"host": map[string]any{"version": hostVersion, "platform": "windows-x64", "max_concurrent": h.MaxConcurrent, "device_channels": 8, "ota_max_bytes": 4 * 1024 * 1024, "logical_channels": map[string]any{"management": 0, "tcp": []int{1, 2, 3, 4, 5, 6, 7, 8}, "telemetry": 9, "logs": 10, "ota": 11}, "transports": []string{"uart", "usb_serial_jtag_validation"}, "api_families": []string{"chat/completions", "fine_tuning/jobs", "files", "models", "responses", "anthropic/messages"}, "protocols": map[string]any{
			"chat":      map[string]any{"enabled": true, "implemented_routes": []string{"/v1/chat/completions", "/v1/fine_tuning/jobs", "/v1/files", "/v1/models"}, "upstream_support_verified": discovery.Chat.Verified},
			"responses": map[string]any{"enabled": h.OpenAIUnified || h.ResponsesEnabled, "implemented_routes": []string{"/v1/responses", "/v1/responses/compact", "/v1/responses/input_tokens", "/v1/responses/{id}", "/v1/responses/{id}/cancel", "/v1/responses/{id}/input_items"}, "implemented_operations": responsesOperations, "upstream_support_verified": discovery.Responses.Verified},
			"anthropic": map[string]any{"enabled": h.AnthropicEnabled, "implemented_routes": []string{"/anthropic/v1/messages", "/anthropic/v1/messages/count_tokens", "/anthropic/v1/models", "/anthropic/v1/models/{id}", "/anthropic/v1/files", "/anthropic/v1/files/{id}", "/anthropic/v1/files/{id}/content", "/v1/messages", "/v1/messages/count_tokens"}, "implemented_operations": anthropicOperations, "upstream_support_verified": false},
		}}, "device": nil, "connection": s.Device.Status()}
		if s.Device.Status()["paired"] == true {
			result.(map[string]any)["device"], e = s.Device.RPC(ctx, "capabilities", map[string]any{})
		}
	case "GET /config/schema":
		result = map[string]any{"host": config.Schema(), "device": []any{}}
		if s.Device.Status()["paired"] == true {
			result.(map[string]any)["device"], e = s.deviceConfigSchema(ctx)
		}
	case "GET /state/schema":
		items := []any{}
		offset := 0
		for page := 0; page < 32 && s.Device.Status()["paired"] == true; page++ {
			var raw json.RawMessage
			raw, e = s.Device.RPC(ctx, "state.schema", map[string]any{"offset": offset, "limit": 12})
			if e != nil {
				break
			}
			var p struct {
				Items []any `json:"items"`
				Next  *int  `json:"next_offset"`
			}
			if e = json.Unmarshal(raw, &p); e != nil {
				break
			}
			items = append(items, p.Items...)
			if p.Next == nil {
				break
			}
			if *p.Next <= offset {
				e = errors.New("invalid state schema pagination")
				break
			}
			offset = *p.Next
		}
		result = map[string]any{"host": hostStateSchema(), "device": items}
	case "GET /tasks":
		items := []any{}
		offset := 0
		var afterID uint32
		cursor := false
		for page := 0; page < 32 && s.Device.Status()["paired"] == true; page++ {
			params := map[string]any{"offset": offset}
			if page == 0 || cursor {
				params["after_id"] = afterID
			}
			raw, re := s.Device.RPC(ctx, "tasks.get", params)
			if re != nil {
				e = re
				break
			}
			var p struct {
				Items     []any           `json:"items"`
				Next      *int            `json:"next_offset"`
				NextAfter json.RawMessage `json:"next_after_id"`
			}
			if e = json.Unmarshal(raw, &p); e != nil {
				break
			}
			items = append(items, p.Items...)
			if len(p.NextAfter) != 0 {
				cursor = true
				var next *uint32
				if e = json.Unmarshal(p.NextAfter, &next); e != nil {
					break
				}
				if next == nil {
					break
				}
				if *next <= afterID {
					e = errors.New("invalid task ID pagination")
					break
				}
				afterID = *next
			} else if cursor {
				e = errors.New("task ID cursor missing from response")
				break
			} else {
				if p.Next == nil {
					break
				}
				if *p.Next <= offset {
					e = errors.New("invalid task pagination")
					break
				}
				offset = *p.Next
			}
			if page == 31 {
				e = errors.New("task list exceeds pagination limit")
			}
		}
		result = map[string]any{"device": items}
	case "GET /config":
		key, ke := s.Secrets.Get("upstream-key")
		responsesKey, rke := s.Secrets.Get("responses-key")
		anthropicKey, ake := s.Secrets.Get("anthropic-key")
		h, revision := s.Config.Snapshot()
		openAIKeySet := ke == nil && key != ""
		if h.OpenAICredentialSlot() == "responses-key" {
			openAIKeySet = rke == nil && responsesKey != ""
		}
		result = map[string]any{"host": h, "device": nil, "secrets": map[string]bool{"openai_key_set": openAIKeySet, "upstream_key_set": ke == nil && key != "", "responses_key_set": rke == nil && responsesKey != "", "anthropic_key_set": ake == nil && anthropicKey != "", "api_token_set": true}, "revision": revision, "effective_listeners": map[string]string{"api_listen": s.ActualAPI, "admin_listen": s.ActualAdmin}, "restart_required": h.APIListen != s.ActualAPI || h.AdminListen != s.ActualAdmin, "provider_catalog": s.providerSnapshot(h, revision)}
		if s.Device.Status()["paired"] == true {
			result.(map[string]any)["device"], e = s.Device.RPC(ctx, "config.get", map[string]any{})
		}
	case "PATCH /config":
		var in struct {
			Host   map[string]json.RawMessage `json:"host"`
			Device map[string]any             `json:"device"`
		}
		if e = decode(w, r, &in); e != nil {
			break
		}
		if len(in.Host) > 0 && len(in.Device) > 0 {
			e = errors.New("update host and device separately; they have independent transactions")
			break
		}
		if len(in.Host) > 0 {
			result, e = s.Config.Update(in.Host)
			if e == nil {
				if _, changed := in.Host["upstream_url"]; changed {
					s.Gateway.InvalidateOpenAIDiscovery()
				}
			}
		} else if len(in.Device) > 0 {
			if !s.Gateway.Pause() {
				errReply(w, 409, errors.New("finish active API requests or pending configuration before changing device settings"))
				return
			}
			result, e = s.Device.StageApply(ctx, in.Device)
			if errors.Is(e, device.ErrConfigNotApplied) {
				s.endConfigMaintenance()
			} else {
				s.holdConfigMaintenance() // An ambiguous apply may still be pending on the device.
			}
		} else {
			e = errors.New("empty configuration patch")
		}
	case "POST /config/confirm":
		result, e = s.Device.RPC(ctx, "config.confirm", map[string]any{})
		if e == nil {
			s.endConfigMaintenance()
			state := s.Device.Status()
			if baud, ok := state["baud"]; ok {
				b, _ := json.Marshal(baud)
				f, _ := json.Marshal(state["flow_control"])
				_, e = s.Config.Update(map[string]json.RawMessage{"baud": b, "flow_control": f})
			}
		}
	case "POST /config/rollback":
		if s.configTimer == nil && !s.Gateway.Pause() {
			errReply(w, 409, errors.New("finish active API requests before rollback"))
			return
		}
		result, e = s.Device.RPC(ctx, "config.rollback", map[string]any{})
		if e == nil {
			s.endConfigMaintenance()
		} else if s.configTimer == nil {
			s.holdConfigMaintenance()
		}
	case "POST /connect":
		var in struct {
			Port        string `json:"port"`
			Baud        int    `json:"baud"`
			FlowControl bool   `json:"flow_control"`
		}
		if e = decode(w, r, &in); e != nil {
			break
		}
		if strings.TrimSpace(in.Port) == "" {
			e = errors.New("port is required")
			break
		}
		if in.Baud == 0 {
			in.Baud = 115200
		}
		if in.Baud < 9600 || in.Baud > 3000000 {
			e = errors.New("invalid baud")
			break
		}
		prevReconnect := s.Reconnect.Swap(false)
		e = s.Device.Connect(ctx, in.Port, in.Baud, in.FlowControl)
		if e == nil {
			ae := s.Device.AutoPair(ctx)
			if ae != nil && !errors.Is(ae, credentials.ErrNotFound) {
				s.Log("warning", "automatic pairing failed: "+ae.Error())
				if st := s.Device.Status(); st["connected"] != true {
					_ = s.Device.Connect(ctx, in.Port, in.Baud, in.FlowControl)
				}
			}
			result = s.Device.Status()
			if result.(map[string]any)["connected"] == true {
				s.clearManualConnectFailure()
				s.Log("info", fmt.Sprintf("serial connected: %s", in.Port))
				bp, _ := json.Marshal(in.Port)
				bb, _ := json.Marshal(in.Baud)
				bf, _ := json.Marshal(in.FlowControl)
				_, e = s.Config.Update(map[string]json.RawMessage{"serial_port": bp, "baud": bb, "flow_control": bf})
				s.Reconnect.Store(true)
			} else {
				errMsg := fmt.Sprintf("%v", result.(map[string]any)["last_error"])
				s.setManualConnectFailure(in.Port, errMsg)
				s.Log("error", fmt.Sprintf("serial connect %s failed: %s", in.Port, errMsg))
			}
		} else {
			s.setManualConnectFailure(in.Port, e.Error())
			s.Log("error", fmt.Sprintf("serial connect %s failed: %v", in.Port, e))
			if prevReconnect && s.Config.Get().SerialPort != "" {
				s.Reconnect.Store(true)
			}
		}
	case "POST /disconnect":
		s.Reconnect.Store(false)
		s.clearManualConnectFailure()
		s.Device.Disconnect()
		s.endConfigMaintenance()
		result = map[string]bool{"connected": false}
	case "POST /pair":
		var in struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if e = decode(w, r, &in); e == nil {
			e = s.Device.Pair(ctx, in.Username, in.Password)
		}
		result = s.Device.Status()
	case "POST /credentials":
		var in struct {
			UpstreamKey string `json:"upstream_key"`
			Protocol    string `json:"protocol"`
		}
		if e = decode(w, r, &in); e == nil {
			if strings.TrimSpace(in.UpstreamKey) == "" {
				e = errors.New("upstream key is empty")
			} else {
				h := s.Config.Get()
				name := "upstream-key"
				switch in.Protocol {
				case "", "openai", "chat":
					if h.OpenAIUnified {
						name = h.OpenAICredentialSlot()
					}
				case "responses":
					if h.OpenAIUnified {
						name = h.OpenAICredentialSlot()
					} else {
						name = "responses-key"
					}
				case "anthropic":
					name = "anthropic-key"
				default:
					e = errors.New("protocol must be openai, chat, responses or anthropic")
				}
				if e == nil {
					e = s.Secrets.Set(name, in.UpstreamKey)
					if e == nil && in.Protocol != "anthropic" {
						s.Config.Touch()
						s.Gateway.InvalidateOpenAIDiscovery()
					}
				}
			}
		}
		result = map[string]bool{"saved": e == nil}
	case "POST /provider-credentials":
		var in struct {
			ProviderID string `json:"provider_id"`
			Key        string `json:"key"`
		}
		if e = decode(w, r, &in); e == nil {
			if strings.TrimSpace(in.ProviderID) == "" || strings.TrimSpace(in.Key) == "" {
				e = errors.New("provider_id and key are required")
				break
			}
			h := s.Config.Get()
			var providers []config.Provider
			if h.Providers != nil {
				providers = *h.Providers
			}
			var matchedProvider config.Provider
			for _, p := range providers {
				if p.ID == in.ProviderID {
					matchedProvider = p
					break
				}
			}
			if matchedProvider.CredentialRef == "" {
				e = errors.New("provider is not configured")
				break
			}
			e = s.Secrets.Set(matchedProvider.CredentialRef, in.Key)
			if e == nil {
				revision := s.Config.Touch()
				if s.Gateway != nil {
					s.Gateway.ScheduleProviderDiscovery(context.Background(), h, matchedProvider, in.Key, revision)
				}
				result = map[string]any{"saved": true, "provider_id": in.ProviderID, "revision": revision}
			}
		}
	case "GET /api-token":
		var token string
		token, e = s.Secrets.Get("api-token")
		result = map[string]string{"token": token}
	case "GET /logs":
		s.mu.RLock()
		hostLogs := append([]map[string]any{}, s.logs...)
		s.mu.RUnlock()
		result = map[string]any{"host": hostLogs, "device": nil}
		if s.Device.Status()["paired"] == true {
			after, _ := strconv.Atoi(r.URL.Query().Get("after"))
			result.(map[string]any)["device"], e = s.Device.RPC(ctx, "logs.get", map[string]any{"after": after})
		}
	case "GET /wifi/profiles":
		if s.Device == nil || s.Device.Status()["paired"] != true {
			result = map[string]any{"paired": false, "profiles": []any{}}
			break
		}
		var raw json.RawMessage
		raw, e = s.Device.RPC(ctx, "wifi.profiles.list", map[string]any{})
		if e != nil && strings.Contains(e.Error(), "Unknown method") {
			result, e = s.legacyWiFiProfiles(ctx)
		} else if e == nil {
			var obj map[string]any
			if json.Unmarshal(raw, &obj) == nil && obj != nil {
				obj["paired"] = true
				result = obj
			} else {
				result = raw
			}
		}
	case "POST /wifi/profiles":
		if s.Device == nil || s.Device.Status()["paired"] != true {
			e = errors.New("device is not paired")
			break
		}
		if s.configTimer != nil {
			errReply(w, 409, errors.New("finish pending configuration confirmation or rollback before changing Wi-Fi profiles"))
			return
		}
		var in struct {
			SSID         string `json:"ssid"`
			Password     string `json:"password"`
			PasswordMode string `json:"password_mode"`
			AutoConnect  *bool  `json:"auto_connect"`
			ConnectNow   *bool  `json:"connect_now"`
		}
		if e = decode(w, r, &in); e != nil {
			break
		}
		if strings.TrimSpace(in.SSID) == "" || len(in.SSID) > 32 || strings.ContainsRune(in.SSID, 0) {
			e = errors.New("Wi-Fi SSID must be 1-32 bytes")
			break
		}
		if len(in.Password) > 64 || strings.ContainsRune(in.Password, 0) {
			e = errors.New("invalid Wi-Fi password")
			break
		}
		ssid := in.SSID
		autoConn := true
		if in.AutoConnect != nil {
			autoConn = *in.AutoConnect
		}
		connectNow := true
		if in.ConnectNow != nil {
			connectNow = *in.ConnectNow
		}
		mode := strings.TrimSpace(in.PasswordMode)
		switch mode {
		case "":
			if in.Password != "" {
				mode = "replace"
			} else {
				mode = "open"
				if listRaw, listErr := s.Device.RPC(ctx, "wifi.profiles.list", map[string]any{}); listErr == nil {
					var existingList struct {
						Profiles []struct {
							SSID        string `json:"ssid"`
							HasPassword bool   `json:"has_password"`
						} `json:"profiles"`
					}
					if json.Unmarshal(listRaw, &existingList) == nil {
						for _, p := range existingList.Profiles {
							if p.SSID == ssid && p.HasPassword {
								mode = "keep"
								break
							}
						}
					}
				}
			}
		case "keep", "replace", "open":
		default:
			e = errors.New("password_mode must be keep, replace or open")
			break
		}
		if e != nil {
			break
		}
		params := map[string]any{
			"ssid":          ssid,
			"password_mode": mode,
			"password":      in.Password,
			"auto_connect":  autoConn,
			"connect_now":   connectNow,
		}
		result, e = s.Device.RPC(ctx, "wifi.profiles.save", params)
		if e == nil {
			if connectNow && s.Gateway != nil {
				s.Gateway.CloseIdleConnections()
			}
			s.refresh(ctx)
		}
	case "POST /wifi/switch":
		if s.Device == nil || s.Device.Status()["paired"] != true {
			e = errors.New("device is not paired")
			break
		}
		if s.configTimer != nil {
			errReply(w, 409, errors.New("finish pending configuration confirmation or rollback before switching Wi-Fi"))
			return
		}
		var in struct {
			SSID string `json:"ssid"`
		}
		if e = decode(w, r, &in); e != nil {
			break
		}
		if strings.TrimSpace(in.SSID) == "" || len(in.SSID) > 32 || strings.ContainsRune(in.SSID, 0) {
			e = errors.New("ssid is required")
			break
		}
		ssid := in.SSID
		result, e = s.Device.RPC(ctx, "wifi.profiles.switch", map[string]any{"ssid": ssid})
		if e == nil {
			if s.Gateway != nil {
				s.Gateway.CloseIdleConnections()
			}
			s.refresh(ctx)
		}
	case "DELETE /wifi/profiles":
		if s.Device == nil || s.Device.Status()["paired"] != true {
			e = errors.New("device is not paired")
			break
		}
		if s.configTimer != nil {
			errReply(w, 409, errors.New("finish pending configuration confirmation or rollback before deleting Wi-Fi profiles"))
			return
		}
		ssid := r.URL.Query().Get("ssid")
		if strings.TrimSpace(ssid) == "" && r.Body != nil && r.Body != http.NoBody {
			var in struct {
				SSID string `json:"ssid"`
			}
			if err := decode(w, r, &in); err != nil && !errors.Is(err, io.EOF) {
				e = err
				break
			}
			ssid = in.SSID
		}
		if strings.TrimSpace(ssid) == "" || len(ssid) > 32 || strings.ContainsRune(ssid, 0) {
			e = errors.New("ssid is required")
			break
		}
		result, e = s.Device.RPC(ctx, "wifi.profiles.delete", map[string]any{"ssid": ssid})
		if e == nil {
			if s.Gateway != nil {
				s.Gateway.CloseIdleConnections()
			}
			s.refresh(ctx)
		}
	case "POST /wifi/probe":
		if s.Device == nil || s.Device.Status()["paired"] != true {
			e = errors.New("device is not paired")
			break
		}
		result, e = s.Device.RPC(ctx, "network.probe", map[string]any{})
		if e == nil {
			s.refresh(ctx)
		}
	case "POST /diagnostics":
		var in struct {
			Action string `json:"action"`
		}
		if e = decode(w, r, &in); e == nil {
			if in.Action == "export" {
				exportedCfg := s.Config.Get()
				if exportedCfg.Providers != nil {
					redacted := make([]config.Provider, len(*exportedCfg.Providers))
					copy(redacted, *exportedCfg.Providers)
					for idx := range redacted {
						if len(redacted[idx].Headers) > 0 {
							redacted[idx].Headers = inspector.RedactHeaders(redacted[idx].Headers)
						}
					}
					exportedCfg.Providers = &redacted
				}
				result = map[string]any{"state": s.Snapshot(), "host_config": exportedCfg, "connection": s.Device.Status()}
			} else if in.Action == "crash_export" {
				result, e = s.crashExport(ctx)
			} else {
				result, e = s.Device.RPC(ctx, "diagnostics", map[string]any{"action": in.Action})
			}
		}
	case "POST /device/action":
		var in struct {
			Action string `json:"action"`
		}
		if e = decode(w, r, &in); e == nil {
			switch in.Action {
			case "clear_crash":
				result, e = s.Device.RPC(ctx, "crash.clear", map[string]any{})
			case "reboot":
				result, e = s.Device.RPC(ctx, "device.restart", map[string]any{})
				if e == nil && s.Gateway != nil {
					s.Gateway.CloseIdleConnections()
				}
			case "factory_reset":
				if s.configTimer == nil && !s.Gateway.Pause() {
					errReply(w, 409, errors.New("finish active API requests or configuration before reset"))
					return
				}
				result, e = s.Device.RPC(ctx, "config.reset", map[string]any{})
				if e == nil {
					s.endConfigMaintenance()
					if s.Gateway != nil {
						s.Gateway.CloseIdleConnections()
					}
					baudRaw, _ := json.Marshal(115200)
					flowRaw, _ := json.Marshal(false)
					_, _ = s.Config.Update(map[string]json.RawMessage{"baud": baudRaw, "flow_control": flowRaw})
					s.refresh(ctx)
				} else {
					s.holdConfigMaintenance()
				}
			default:
				e = errors.New("unsupported device action")
			}
		}
	case "POST /shutdown":
		result = map[string]bool{"stopping": true}
		if s.Shutdown != nil {
			defer func() { go s.Shutdown() }()
		}
	default:
		errReply(w, 404, errors.New("unknown administration endpoint or method"))
		return
	}
	if e != nil {
		status := 400
		var catalogError *gateway.CatalogError
		if errors.As(e, &catalogError) {
			status = catalogError.Status
		}
		if strings.Contains(e.Error(), "revision conflict") {
			status = http.StatusConflict
		}
		errReply(w, status, e)
		return
	}
	send(w, 200, result)
}
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request) {
	if s.events.Add(1) > 16 {
		s.events.Add(-1)
		errReply(w, 503, errors.New("too many event subscribers"))
		return
	}
	defer s.events.Add(-1)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastEvent, _ := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64)
	for {
		s.mu.RLock()
		updates := append([]map[string]any{}, s.history...)
		s.mu.RUnlock()
		for _, event := range updates {
			eventID := event["id"].(uint64)
			if eventID > lastEvent {
				b, _ := json.Marshal(event)
				_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if _, e := fmt.Fprintf(w, "id: %d\nevent: change\ndata: %s\n\n", eventID, b); e != nil {
					return
				}
				lastEvent = eventID
			}
		}
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		// Device polling may be blocked by a slow RPC; statistics are sampled
		// directly so every SSE tick carries a fresh llm snapshot.
		b, _ := json.Marshal(s.liveSnapshot())
		if _, e := fmt.Fprintf(w, "event: state\ndata: %s\n\n", b); e != nil {
			return
		}
		if e := rc.Flush(); e != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Server) firmware(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength <= 0 || r.ContentLength > 4*1024*1024 {
		errReply(w, 400, errors.New("firmware requires Content-Length between 1 and 4194304"))
		return
	}
	rc := http.NewResponseController(w)
	s.applyFirmwareImage(w, r, r.Body, r.ContentLength, func() {
		_ = rc.SetReadDeadline(time.Now().Add(60 * time.Second))
	})
}

func (s *Server) firmwareBuiltin(w http.ResponseWriter, r *http.Request) {
	img, _, err := espflash.LoadEmbeddedAppImage()
	if err != nil {
		errReply(w, 404, err)
		return
	}
	if int64(len(img)) > 4*1024*1024 {
		errReply(w, 400, errors.New("embedded firmware image exceeds 4194304 bytes"))
		return
	}
	s.applyFirmwareImage(w, r, bytes.NewReader(img), int64(len(img)), nil)
}

func (s *Server) applyFirmwareImage(w http.ResponseWriter, r *http.Request, image io.Reader, totalSize int64, beforeRead func()) {
	if !s.upload.CompareAndSwap(false, true) {
		errReply(w, 409, errors.New("firmware update in progress"))
		return
	}
	defer s.upload.Store(false)
	if !s.Gateway.Pause() {
		errReply(w, 409, errors.New("finish active API requests before firmware maintenance"))
		return
	}
	defer s.Gateway.Resume()
	ctx := r.Context()
	if _, e := s.firmwareRPC(ctx, "ota.begin", map[string]any{"size": totalSize}); e != nil {
		errReply(w, 400, e)
		return
	}
	complete := false
	defer func() {
		if !complete {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = s.Device.RPC(c, "ota.abort", map[string]any{})
		}
	}()
	h := sha256.New()
	buf := make([]byte, 1024)
	offset := int64(0)
	for {
		if beforeRead != nil {
			beforeRead()
		}
		n, re := image.Read(buf)
		if n > 0 {
			if offset+int64(n) > totalSize {
				errReply(w, 400, errors.New("firmware length mismatch"))
				return
			}
			h.Write(buf[:n])
			if _, e := s.firmwareRPC(ctx, "ota.write", map[string]any{"offset": offset, "data": base64.StdEncoding.EncodeToString(buf[:n])}); e != nil {
				errReply(w, 502, e)
				return
			}
			offset += int64(n)
		}
		if re == io.EOF {
			break
		}
		if re != nil {
			errReply(w, 400, errors.New("firmware upload interrupted"))
			return
		}
	}
	if offset != totalSize {
		errReply(w, 400, errors.New("firmware length mismatch"))
		return
	}
	res, e := s.firmwareRPC(ctx, "ota.end", map[string]any{"sha256": hex.EncodeToString(h.Sum(nil))})
	if e != nil {
		errReply(w, 400, e)
		return
	}
	complete = true
	send(w, 200, res)
}

// Coredumps are bounded by the 64 KiB diagnostic partition, never arbitrary files.
func (s *Server) crashExport(ctx context.Context) (any, error) {
	data := make([]byte, 0, 65536)
	for offset := 0; offset < 65536; {
		raw, e := s.Device.RPC(ctx, "crash.read", map[string]any{"offset": offset})
		if e != nil {
			return nil, e
		}
		var p struct {
			Offset int    `json:"offset"`
			Size   int    `json:"size"`
			Data   string `json:"data"`
			EOF    bool   `json:"eof"`
		}
		if e = json.Unmarshal(raw, &p); e != nil {
			return nil, e
		}
		b, e := base64.StdEncoding.DecodeString(p.Data)
		if e != nil {
			return nil, e
		}
		if p.Offset != offset || p.Size > 65536 || offset+len(b) > 65536 {
			return nil, errors.New("invalid crash data range")
		}
		data = append(data, b...)
		offset += len(b)
		if p.EOF {
			return map[string]any{"size": len(data), "encoding": "base64", "data": base64.StdEncoding.EncodeToString(data)}, nil
		}
		if len(b) == 0 {
			return nil, errors.New("crash download made no progress")
		}
	}
	return nil, errors.New("crash data exceeds diagnostic partition")
}

func (s *Server) servePlaygroundChat(w http.ResponseWriter, r *http.Request) {
	kind, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || kind != "application/json" {
		errReply(w, http.StatusUnsupportedMediaType, errors.New("playground chat requires application/json"))
		return
	}
	if s.upload.Load() {
		errReply(w, http.StatusConflict, errors.New("gateway is busy with firmware maintenance"))
		return
	}
	if s.Gateway == nil || s.Gateway.Token == "" {
		errReply(w, http.StatusServiceUnavailable, errors.New("gateway is not ready"))
		return
	}
	var in struct {
		Model     string `json:"model"`
		System    string `json:"system"`
		MaxTokens int    `json:"max_tokens"`
		Messages  []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if e = decodeLimit(w, r, &in, 1<<20); e != nil {
		errReply(w, http.StatusBadRequest, e)
		return
	}
	if strings.TrimSpace(in.Model) == "" || len(in.Messages) == 0 {
		errReply(w, http.StatusBadRequest, errors.New("model and at least one message are required"))
		return
	}
	maxTokens := in.MaxTokens
	if maxTokens <= 0 || maxTokens > 32768 {
		maxTokens = 4096
	}
	var sysParts []string
	if trimmedSys := strings.TrimSpace(in.System); trimmedSys != "" {
		sysParts = append(sysParts, trimmedSys)
	}
	type chatTurn struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	cleanMsgs := make([]chatTurn, 0, len(in.Messages))
	for _, m := range in.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "system":
			if trimmed := strings.TrimSpace(m.Content); trimmed != "" {
				sysParts = append(sysParts, trimmed)
			}
		case "user", "assistant":
			if m.Content == "" {
				continue
			}
			if n := len(cleanMsgs); n > 0 && cleanMsgs[n-1].Role == role {
				cleanMsgs[n-1].Content += "\n\n" + m.Content
			} else {
				cleanMsgs = append(cleanMsgs, chatTurn{Role: role, Content: m.Content})
			}
		default:
			errReply(w, http.StatusBadRequest, fmt.Errorf("unsupported playground message role %q", m.Role))
			return
		}
	}
	for len(cleanMsgs) > 0 && cleanMsgs[0].Role != "user" {
		cleanMsgs = cleanMsgs[1:]
	}
	if len(cleanMsgs) == 0 {
		errReply(w, http.StatusBadRequest, errors.New("at least one user message is required"))
		return
	}
	reqPayload := map[string]any{
		"model":      strings.TrimSpace(in.Model),
		"max_tokens": maxTokens,
		"stream":     true,
		"messages":   cleanMsgs,
	}
	if joinedSys := strings.Join(sysParts, "\n\n"); joinedSys != "" {
		reqPayload["system"] = joinedSys
	}
	body, e := json.Marshal(reqPayload)
	if e != nil {
		errReply(w, http.StatusInternalServerError, e)
		return
	}
	upReq, e := http.NewRequestWithContext(gateway.WithLegacyAnthropicBridge(r.Context()), http.MethodPost, "http://localhost/anthropic/v1/messages", bytes.NewReader(body))
	if e != nil {
		errReply(w, http.StatusInternalServerError, e)
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("anthropic-version", "2023-06-01")
	upReq.Header.Set("x-api-key", s.Gateway.Token)
	s.Gateway.ServeHTTP(w, upReq)
}

func hostStateSchema() []map[string]any {
	defs := []struct{ Name, Unit, Valid string }{
		{"host.uptime_seconds", "s", "daemon_running"}, {"host.active_requests", "requests", "daemon_running"}, {"host.requests", "requests", "daemon_running"}, {"host.failures", "requests", "daemon_running"}, {"host.config_revision", "revision", "daemon_running"}, {"host.firmware_upload", "boolean", "daemon_running"}, {"host.heap_bytes", "bytes", "daemon_running"}, {"host.heap_system_bytes", "bytes", "daemon_running"}, {"host.goroutines", "tasks", "daemon_running"},
		{"connected", "boolean", "daemon_running"}, {"paired", "boolean", "daemon_running"}, {"sampled_at", "UTC", "daemon_running"},
		{"device.telemetry.cpu_load_percent", "%", "device_snapshot"}, {"device.telemetry.internal_free", "bytes", "device_snapshot"}, {"device.telemetry.psram_free", "bytes", "device_snapshot"}, {"device.telemetry.chip_temperature_c", "C", "device_snapshot"},
		{"link.connected", "boolean", "daemon_running"}, {"link.paired", "boolean", "daemon_running"}, {"link.port", "COM name", "last_connection_or_empty"}, {"link.baud", "baud", "last_connection_or_zero"}, {"link.flow_control", "boolean", "last_connection_or_default"}, {"link.last_error", "text", "empty_when_no_error"}, {"link.telemetry_error", "text", "present_when_sample_failed"},
		{"link.link.session", "id", "link_object_exists"}, {"link.link.connected", "boolean", "link_object_exists"}, {"link.link.received_frames", "frames", "link_object_exists"}, {"link.link.sent_frames", "frames", "link_object_exists"}, {"link.link.invalid_frames", "frames", "link_object_exists"}, {"link.link.retries", "frames", "link_object_exists"}, {"link.link.duplicate_frames", "frames", "link_object_exists"}, {"link.link.active_connections", "connections", "link_object_exists"},
		{"recent_changes[].id", "id", "retained_change"}, {"recent_changes[].time", "UTC", "retained_change"}, {"recent_changes[].field", "path", "retained_change"}, {"recent_changes[].value", "value", "retained_change"},
	}
	out := make([]map[string]any, 0, len(defs))
	for _, d := range defs {
		out = append(out, map[string]any{"name": d.Name, "source": "daemon", "unit": d.Unit, "sample_time_field": "sampled_at", "valid_when": d.Valid, "unavailable_reason": "device disconnected, not sampled, or no applicable event"})
	}
	return append(out, gateway.StatisticsSchema()...)
}
