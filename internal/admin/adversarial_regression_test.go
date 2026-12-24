package admin

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uart2llm/internal/device"
	"uart2llm/internal/gateway"
)

type busyAwareFakeDevice struct {
	mu           sync.Mutex
	connected    bool
	paired       bool
	busy         bool
	connectFail  bool
	networkEpoch uint64
	lastSaveArgs map[string]any
}

func (d *busyAwareFakeDevice) Status() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{"connected": d.connected, "paired": d.paired, "port": "COM6", "baud": 115200}
}

func (d *busyAwareFakeDevice) Connect(_ context.Context, _ string, _ int, _ bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.connectFail {
		return errors.New("connect failed")
	}
	d.connected = true
	return nil
}

func (d *busyAwareFakeDevice) Disconnect() {
	d.mu.Lock()
	d.connected = false
	d.paired = false
	d.mu.Unlock()
}

func (d *busyAwareFakeDevice) Pair(context.Context, string, string) error { return nil }
func (d *busyAwareFakeDevice) AutoPair(context.Context) error             { return nil }
func (d *busyAwareFakeDevice) StageApply(context.Context, map[string]any) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (d *busyAwareFakeDevice) TryRPC(ctx context.Context, _ time.Duration, method string, params any) (json.RawMessage, error) {
	d.mu.Lock()
	busy := d.busy
	d.mu.Unlock()
	if busy {
		return nil, device.ErrBusy
	}
	return d.RPC(ctx, method, params)
}

func (d *busyAwareFakeDevice) RPC(_ context.Context, method string, params any) (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch method {
	case "state.get":
		return json.RawMessage(`{"session":1,"revision":1,"network":{"connected":true,"wifi_connected":true,"active_uplink":"wifi","network_epoch":` + jsonNumber(d.networkEpoch) + `}}`), nil
	case "wifi.profiles.list":
		return json.RawMessage(`{"target_ssid":"CorpWiFi","profiles":[{"ssid":"CorpWiFi","auto_connect":true,"has_password":true}]}`), nil
	case "wifi.profiles.save":
		if m, ok := params.(map[string]any); ok {
			d.lastSaveArgs = m
		}
		return json.RawMessage(`{"saved":true}`), nil
	default:
		return json.RawMessage(`{"ok":true}`), nil
	}
}

func jsonNumber(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestRefreshSkipsBusyLockAndEvictsPoolOnNetworkEpoch(t *testing.T) {
	s := testAdmin(t)
	dev := &busyAwareFakeDevice{connected: true, paired: true, networkEpoch: 1}
	s.Device = dev

	var dials atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"ok"}`)
	}))
	defer up.Close()
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	_, _ = s.Config.Update(map[string]json.RawMessage{"upstream_url": json.RawMessage(`"` + up.URL + `/v1"`)})
	_ = s.Secrets.Set("upstream-key", "sk-test-secret-123456")
	s.Gateway.Token = "local-api-secret"
	s.Gateway.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	s.Gateway.Dialer = dialerFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	})

	doProxyReq := func() {
		req := httptest.NewRequest(http.MethodPost, "http://localhost/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o"}`))
		req.Header.Set("Authorization", "Bearer "+s.Gateway.Token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Gateway.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("proxy status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	s.refresh(context.Background())
	doProxyReq()
	doProxyReq()
	if dials.Load() != 1 {
		t.Fatalf("expected pooled reuse (1 dial), got %d", dials.Load())
	}

	// Simulate foreground RPC holding device lock: refresh must preserve device state without telemetry_error.
	dev.mu.Lock()
	dev.busy = true
	dev.mu.Unlock()
	s.refresh(context.Background())
	snap := s.Snapshot()
	if snap["device"] == nil {
		t.Fatalf("expected busy refresh to preserve previous device snapshot, got nil")
	}
	if linkMap, ok := snap["link"].(map[string]any); ok && linkMap["telemetry_error"] != nil {
		t.Fatalf("unexpected telemetry_error during busy refresh: %v", linkMap["telemetry_error"])
	}

	// Advance network_epoch (Wi-Fi switch / failover): refresh must evict idle pooled connections.
	dev.mu.Lock()
	dev.busy = false
	dev.networkEpoch = 2
	dev.mu.Unlock()
	s.refresh(context.Background())
	doProxyReq()
	if dials.Load() != 2 {
		t.Fatalf("expected network_epoch change to close pooled idle conn and trigger redial, got %d dials", dials.Load())
	}
}

type dialerFunc func(context.Context, string, string) (net.Conn, error)

func (f dialerFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

func TestChatSessionsBypassMutationLockAndConnectPreservesReconnect(t *testing.T) {
	s := testAdmin(t)
	dev := &busyAwareFakeDevice{connected: true, paired: true, connectFail: true}
	s.Device = dev
	_, _ = s.Config.Update(map[string]json.RawMessage{"serial_port": json.RawMessage(`"COM4"`)})
	s.Reconnect.Store(true)

	// Invalid baud and failed Connect must not leave Reconnect disabled.
	wBad := callAdmin(s, "POST", "/connect", `{"port":"COM6","baud":123}`, "admin-secret", "http://localhost:8766")
	if wBad.Code == http.StatusOK || !s.Reconnect.Load() {
		t.Fatalf("expected invalid baud to fail while preserving Reconnect=true, code=%d reconnect=%v", wBad.Code, s.Reconnect.Load())
	}
	wFail := callAdmin(s, "POST", "/connect", `{"port":"COM6","baud":115200}`, "admin-secret", "http://localhost:8766")
	if wFail.Code == http.StatusOK || !s.Reconnect.Load() {
		t.Fatalf("expected failed Connect to preserve Reconnect=true, code=%d reconnect=%v", wFail.Code, s.Reconnect.Load())
	}

	// Hold s.changes to simulate a slow Wi-Fi probe or firmware upload; /chat-sessions PUT must still succeed.
	s.changes.Lock()
	wChat := callAdmin(s, "PUT", "/chat-sessions/thread-live", `{"title":"并行保存","messages":[{"id":"m1","role":"user","content":"你好"}]}`, "admin-secret", "http://localhost:8766")
	s.changes.Unlock()
	if wChat.Code != http.StatusOK {
		t.Fatalf("expected /chat-sessions PUT to bypass s.changes lock, got %d: %s", wChat.Code, wChat.Body.String())
	}
}

func TestWiFiProfileGuardsAndPlaygroundLegacyBridge(t *testing.T) {
	s := testAdmin(t)
	dev := &busyAwareFakeDevice{connected: false, paired: false}
	s.Device = dev

	// Unpaired Wi-Fi mutations fail cleanly without nil dereference.
	if w := callAdmin(s, "POST", "/wifi/switch", `{"ssid":"CorpWiFi"}`, "admin-secret", "http://localhost:8766"); w.Code == http.StatusOK {
		t.Fatal("expected unpaired /wifi/switch to fail")
	}

	dev.mu.Lock()
	dev.connected = true
	dev.paired = true
	dev.mu.Unlock()

	// Empty DELETE body returns "ssid is required" instead of raw "EOF".
	wDel := callAdmin(s, "DELETE", "/wifi/profiles", "", "admin-secret", "http://localhost:8766")
	if wDel.Code == http.StatusOK || !strings.Contains(wDel.Body.String(), "ssid is required") {
		t.Fatalf("expected 'ssid is required' on empty DELETE /wifi/profiles, got %d: %s", wDel.Code, wDel.Body.String())
	}

	// Updating auto_connect without password_mode preserves existing WPA2 password via "keep".
	wSave := callAdmin(s, "POST", "/wifi/profiles", `{"ssid":"CorpWiFi","auto_connect":false,"connect_now":false}`, "admin-secret", "http://localhost:8766")
	if wSave.Code != http.StatusOK {
		t.Fatalf("wifi save failed: %d %s", wSave.Code, wSave.Body.String())
	}
	if dev.lastSaveArgs["password_mode"] != "keep" {
		t.Fatalf("expected password_mode=keep for existing protected SSID, got %+v", dev.lastSaveArgs)
	}

	// Playground chat bridges onto legacy OpenAI UpstreamURL even when AnthropicEnabled is false,
	// and folds role:"system" messages into top-level system prompt.
	var receivedBody map[string]any
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&receivedBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"choices\":[{\"delta\":{\"content\":\"你好！\"},\"finish_reason\":null}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer up.Close()
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	_, _ = s.Config.Update(map[string]json.RawMessage{"upstream_url": json.RawMessage(`"` + up.URL + `/v1"`)})
	_ = s.Secrets.Set("upstream-key", "sk-test-secret-123456")
	s.Gateway.Token = "local-api-secret"
	s.Gateway.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	s.Gateway.Dialer = dialerFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	})

	wPlay := callAdmin(s, "POST", "/playground/chat", `{"model":"gpt-4o","system":"","messages":[{"role":"system","content":"你是助手"},{"role":"user","content":"第一句"},{"role":"user","content":"补充一句"}]}`, "admin-secret", "http://localhost:8766")
	if wPlay.Code != http.StatusOK || !strings.Contains(wPlay.Body.String(), "你好！") {
		t.Fatalf("playground legacy bridge failed: status=%d body=%s", wPlay.Code, wPlay.Body.String())
	}
	msgs, _ := receivedBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("expected system + coalesced user message in OpenAI payload, got %+v", receivedBody)
	}
	_ = gateway.ProtocolChat
}

func TestP0P1AdminSessionVersionConnectLogAndWebChatClientID(t *testing.T) {
	s := testAdmin(t)
	s.BootstrapTicket = "valid-ticket"
	s.Token = "admin-secret"
	s.Version = "0.6.1"

	// 1. POST /session distinguishes invalid_admin_token from empty bootstrap_required.
	wEmpty := callAdmin(s, "POST", "/session", `{}`, "", "http://localhost:8766")
	if wEmpty.Code != http.StatusUnauthorized || !strings.Contains(wEmpty.Body.String(), `"bootstrap_required"`) {
		t.Fatalf("expected bootstrap_required, got %d %s", wEmpty.Code, wEmpty.Body.String())
	}
	wBadTok := callAdmin(s, "POST", "/session", `{"token":"wrong"}`, "", "http://localhost:8766")
	if wBadTok.Code != http.StatusUnauthorized || !strings.Contains(wBadTok.Body.String(), "invalid_admin_token") {
		t.Fatalf("expected invalid_admin_token, got %d %s", wBadTok.Code, wBadTok.Body.String())
	}

	// 2. GET /capabilities exposes host.version.
	wCap := callAdmin(s, "GET", "/capabilities", "", "admin-secret", "http://localhost:8766")
	if wCap.Code != http.StatusOK || !strings.Contains(wCap.Body.String(), `"version":"0.6.1"`) {
		t.Fatalf("expected host.version=0.6.1, got %d %s", wCap.Code, wCap.Body.String())
	}

	// 3. Failed POST /connect writes an error log entry.
	dev := &busyAwareFakeDevice{connected: false, paired: false, connectFail: true}
	s.Device = dev
	wConn := callAdmin(s, "POST", "/connect", `{"port":"COM22","baud":115200}`, "admin-secret", "http://localhost:8766")
	if wConn.Code == http.StatusOK {
		t.Fatalf("expected connect failure, got %d %s", wConn.Code, wConn.Body.String())
	}
	wLogs := callAdmin(s, "GET", "/logs?after=0", "", "admin-secret", "http://localhost:8766")
	if !strings.Contains(wLogs.Body.String(), "serial connect COM22") {
		t.Fatalf("expected failed connect attempt in /logs, got %s", wLogs.Body.String())
	}

	// 4. Failed manual POST /connect port remains visible in GET /state even if
	// Device.Status() later reports a stale disconnected port (e.g. from background reconnect).
	wState := callAdmin(s, "GET", "/state", "", "admin-secret", "http://localhost:8766")
	if !strings.Contains(wState.Body.String(), `"port":"COM22"`) {
		t.Fatalf("expected GET /state connection.port to stay COM22 after failed manual connect, got %s", wState.Body.String())
	}
	wDisc := callAdmin(s, "POST", "/disconnect", `{}`, "admin-secret", "http://localhost:8766")
	if wDisc.Code != http.StatusOK {
		t.Fatalf("expected disconnect ok, got %d %s", wDisc.Code, wDisc.Body.String())
	}
	wStateAfter := callAdmin(s, "GET", "/state", "", "admin-secret", "http://localhost:8766")
	if strings.Contains(wStateAfter.Body.String(), `"port":"COM22"`) {
		t.Fatalf("expected POST /disconnect to clear manual connect failure port, got %s", wStateAfter.Body.String())
	}
}

func TestProviderCredentialsDiscoveryWithNilDialerDoesNotPanic(t *testing.T) {
	s := testAdmin(t)
	if s.Gateway.Dialer != nil {
		t.Fatalf("expected nil dialer in testAdmin")
	}
	rawProviders := json.RawMessage(`[{"id":"p1","display_name":"Provider 1","base_url":"https://provider.example/v1","credential_ref":"provider-p1","enabled":true,"protocol":"openai","timeout_seconds":30}]`)
	if _, err := s.Config.Update(map[string]json.RawMessage{"providers": rawProviders}); err != nil {
		t.Fatal(err)
	}
	w := callAdmin(s, "POST", "/provider-credentials", `{"provider_id":"p1","key":"sk-test-nil-dialer-123456"}`, "admin-secret", "http://localhost:8766")
	if w.Code != http.StatusOK {
		t.Fatalf("provider-credentials status=%d body=%s", w.Code, w.Body.String())
	}
	// Wait past the 300ms background discovery delay to ensure nil Dialer never panics.
	time.Sleep(400 * time.Millisecond)
	wState := callAdmin(s, "GET", "/state", "", "admin-secret", "http://localhost:8766")
	if wState.Code != http.StatusOK {
		t.Fatalf("GET /state after delayed discovery status=%d body=%s", wState.Code, wState.Body.String())
	}
}
