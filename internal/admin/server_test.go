package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
	"uart2llm/internal/device"
	"uart2llm/internal/gateway"
)

type fakeDevice struct{}

type blockingDiscoveryDialer struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (d *blockingDiscoveryDialer) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	d.once.Do(func() { close(d.started) })
	select {
	case <-d.release:
		return nil, errors.New("released")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (fakeDevice) Status() map[string]any                           { return map[string]any{"connected": false, "paired": false} }
func (fakeDevice) Connect(context.Context, string, int, bool) error { return nil }
func (fakeDevice) Disconnect()                                      {}
func (fakeDevice) Pair(context.Context, string, string) error       { return nil }
func (fakeDevice) AutoPair(context.Context) error                   { return credentials.ErrNotFound }
func (fakeDevice) RPC(context.Context, string, any) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (fakeDevice) StageApply(context.Context, map[string]any) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func testAdmin(t *testing.T) *Server {
	c, e := config.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	secrets := &credentials.Memory{}
	g := &gateway.Gateway{Config: c.Get, Key: func() (string, error) { return secrets.Get("upstream-key") }, ResponsesKey: func() (string, error) { return secrets.Get("responses-key") }, AnthropicKey: func() (string, error) { return secrets.Get("anthropic-key") }}
	t.Cleanup(func() {
		g.InvalidateOpenAIDiscovery()
		_ = g.Pause()
	})
	s := New(c, secrets, fakeDevice{}, g, "admin-secret")
	s.refresh(context.Background())
	return s
}
func callAdmin(s *Server, method, path, body, token, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:8766/admin/v1"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}
func TestAdminAuthOriginAndSession(t *testing.T) {
	s := testAdmin(t)
	if w := callAdmin(s, "GET", "/state", "", "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := callAdmin(s, "GET", "/state", "", "admin-secret", "http://evil.invalid"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	w := callAdmin(s, "POST", "/session", `{}`, "", "http://localhost:8766")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("insecure cookie")
	}
	r := httptest.NewRequest("GET", "http://localhost:8766/admin/v1/state", nil)
	r.AddCookie(cookie)
	out := httptest.NewRecorder()
	s.ServeHTTP(out, r)
	if out.Code != 200 {
		t.Fatal(out.Code)
	}
	cookie.Value += "tampered"
	r = httptest.NewRequest("GET", "http://localhost:8766/admin/v1/state", nil)
	r.AddCookie(cookie)
	out = httptest.NewRecorder()
	s.ServeHTTP(out, r)
	if out.Code != 401 {
		t.Fatal("tampered cookie accepted")
	}
}
func TestDisconnectedStateNotFabricated(t *testing.T) {
	s := testAdmin(t)
	w := callAdmin(s, "GET", "/state", "", "admin-secret", "")
	var v map[string]any
	json.Unmarshal(w.Body.Bytes(), &v)
	if v["connected"] != false || v["paired"] != false || v["device"] != nil {
		t.Fatalf("fabricated state: %v", v)
	}
}
func TestSecretsNeverReturnedByConfig(t *testing.T) {
	s := testAdmin(t)
	w := callAdmin(s, "POST", "/credentials", `{"upstream_key":"sensitive-key"}`, "admin-secret", "")
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = callAdmin(s, "GET", "/config", "", "admin-secret", "")
	if strings.Contains(w.Body.String(), "sensitive-key") {
		t.Fatal("credential leaked")
	}
	if !strings.Contains(w.Body.String(), `"upstream_key_set":true`) {
		t.Fatal("presence not reported")
	}
	for _, protocol := range []string{"responses", "anthropic"} {
		w = callAdmin(s, "POST", "/credentials", `{"protocol":"`+protocol+`","upstream_key":"dedicated-sensitive"}`, "admin-secret", "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w = callAdmin(s, "GET", "/config", "", "admin-secret", "")
	if strings.Contains(w.Body.String(), "dedicated-sensitive") || !strings.Contains(w.Body.String(), `"openai_key_set":true`) || !strings.Contains(w.Body.String(), `"responses_key_set":false`) || !strings.Contains(w.Body.String(), `"anthropic_key_set":true`) {
		t.Fatal("unified credential aliases were not safely reported")
	}
	if w = callAdmin(s, "POST", "/credentials", `{"protocol":"unknown","upstream_key":"secret"}`, "admin-secret", ""); w.Code != 400 {
		t.Fatal("unknown credential protocol accepted")
	}
}

func TestOpenAICredentialReplacementAdvancesPublicRevision(t *testing.T) {
	s := testAdmin(t)
	before := s.Config.Revision()
	first := callAdmin(s, http.MethodPost, "/credentials", `{"protocol":"openai","upstream_key":"first"}`, "admin-secret", "")
	if first.Code != http.StatusOK {
		t.Fatal(first.Code, first.Body.String())
	}
	firstRevision := s.Config.Revision()
	firstDiscovery := s.Gateway.OpenAIDiscovery()
	second := callAdmin(s, http.MethodPost, "/credentials", `{"protocol":"responses","upstream_key":"second"}`, "admin-secret", "")
	secondRevision := s.Config.Revision()
	secondDiscovery := s.Gateway.OpenAIDiscovery()
	if second.Code != http.StatusOK || firstRevision != before+1 || secondRevision != firstRevision+1 || firstDiscovery.ConfigRevision != firstRevision || secondDiscovery.ConfigRevision != secondRevision || secondDiscovery.CheckedAt != nil {
		t.Fatalf("credential revisions did not invalidate public discovery: before=%d first=%d second=%d first_state=%+v second_state=%+v", before, firstRevision, secondRevision, firstDiscovery, secondDiscovery)
	}
	callAdmin(s, http.MethodPost, "/credentials", `{"protocol":"anthropic","upstream_key":"third"}`, "admin-secret", "")
	if s.Config.Revision() != secondRevision {
		t.Fatal("unrelated Anthropic credential advanced OpenAI discovery revision")
	}
}
func TestAdminRejectsOversizeAndUnknownFields(t *testing.T) {
	s := testAdmin(t)
	for _, b := range []string{`{"host":{"max_concurrent":33}}`, `{"unexpected":true}`, `{"host":{"serial_port":"` + strings.Repeat("x", 70000) + `"}}`} {
		w := callAdmin(s, "PATCH", "/config", b, "admin-secret", "")
		if w.Code != 400 {
			t.Fatalf("accepted invalid request %d", w.Code)
		}
	}
}

func TestCapabilitiesSeparateImplementedRoutesFromEnabledConfiguration(t *testing.T) {
	s := testAdmin(t)
	w := callAdmin(s, "GET", "/capabilities", "", "admin-secret", "")
	var result struct {
		Host struct {
			Protocols map[string]struct {
				Enabled               bool     `json:"enabled"`
				ImplementedRoutes     []string `json:"implemented_routes"`
				ImplementedOperations []struct {
					Method string `json:"method"`
					Path   string `json:"path"`
				} `json:"implemented_operations"`
				UpstreamSupportVerified bool `json:"upstream_support_verified"`
			} `json:"protocols"`
		} `json:"host"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Host.Protocols["responses"].Enabled || result.Host.Protocols["anthropic"].Enabled || len(result.Host.Protocols["responses"].ImplementedRoutes) != 6 || len(result.Host.Protocols["responses"].ImplementedOperations) != 7 || len(result.Host.Protocols["anthropic"].ImplementedRoutes) != 9 || len(result.Host.Protocols["anthropic"].ImplementedOperations) != 11 || result.Host.Protocols["responses"].UpstreamSupportVerified {
		t.Fatalf("capability contract mismatch: %+v", result.Host.Protocols)
	}
}

func TestOpenAIMigrationUsesLegacyEffectiveCredential(t *testing.T) {
	for _, tc := range []struct {
		name, keySource, presentSlot, missingSlot string
	}{{"shared", "shared", "upstream-key", "responses-key"}, {"dedicated", "dedicated", "responses-key", "upstream-key"}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			raw := `{"api_listen":"localhost:8765","admin_listen":"localhost:8766","upstream_url":"https://chat.example/v1","responses_enabled":true,"responses_url":"https://responses.example","responses_key_source":"` + tc.keySource + `","serial_port":"","baud":115200,"flow_control":false,"connect_timeout_seconds":30,"header_timeout_seconds":120,"idle_timeout_seconds":120,"max_concurrent":4}`
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			store, err := config.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			secrets := &credentials.Memory{Values: map[string]string{tc.presentSlot: "existing-secret"}}
			s := New(store, secrets, fakeDevice{}, &gateway.Gateway{Config: store.Get, Key: func() (string, error) { return secrets.Get("upstream-key") }, ResponsesKey: func() (string, error) { return secrets.Get("responses-key") }}, "admin-secret")
			w := callAdmin(s, "POST", "/openai/migrate", `{"source":"responses"}`, "admin-secret", "")
			if w.Code != 200 || !store.Get().OpenAIUnified || store.Get().UpstreamURL != "https://responses.example" || store.Get().OpenAICredentialSlot() != tc.presentSlot {
				t.Fatalf("migration failed: %d %s %+v", w.Code, w.Body.String(), store.Get())
			}
			if _, err := secrets.Get(tc.missingSlot); !errors.Is(err, credentials.ErrNotFound) {
				t.Fatal("migration copied or created a credential")
			}
		})
	}
}

func TestOpenAIMigrationDoesNotCommitWithoutCredential(t *testing.T) {
	dir := t.TempDir()
	raw := `{"api_listen":"localhost:8765","admin_listen":"localhost:8766","upstream_url":"https://chat.example/v1","responses_enabled":true,"responses_url":"https://responses.example","responses_key_source":"dedicated","serial_port":"","baud":115200,"flow_control":false,"connect_timeout_seconds":30,"header_timeout_seconds":120,"idle_timeout_seconds":120,"max_concurrent":4}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(store, &credentials.Memory{}, fakeDevice{}, &gateway.Gateway{Config: store.Get}, "admin-secret")
	w := callAdmin(s, "POST", "/openai/migrate", `{"source":"responses"}`, "admin-secret", "")
	if w.Code != 400 || store.Get().OpenAIUnified {
		t.Fatalf("missing credential migration committed: %d %s", w.Code, w.Body.String())
	}
}

func TestConcurrentDiscoveryPOSTReturnsProbingWithoutWaiting(t *testing.T) {
	store, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	secrets := &credentials.Memory{Values: map[string]string{"upstream-key": "existing-secret"}}
	dialer := &blockingDiscoveryDialer{started: make(chan struct{}), release: make(chan struct{})}
	g := &gateway.Gateway{Config: store.Get, ConfigRevision: store.Revision, ConfigSnapshot: store.Snapshot, Dialer: dialer, Key: func() (string, error) { return secrets.Get("upstream-key") }}
	s := New(store, secrets, fakeDevice{}, g, "admin-secret")
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- callAdmin(s, http.MethodPost, "/openai/discovery", "", "admin-secret", "") }()
	select {
	case <-dialer.started:
	case <-time.After(time.Second):
		t.Fatal("first discovery request did not start")
	}
	begin := time.Now()
	second := callAdmin(s, http.MethodPost, "/openai/discovery", "", "admin-secret", "")
	if elapsed := time.Since(begin); second.Code != http.StatusOK || elapsed > 200*time.Millisecond || !strings.Contains(second.Body.String(), `"status":"probing"`) {
		t.Fatalf("concurrent discovery waited or was rejected: code=%d elapsed=%s body=%s", second.Code, elapsed, second.Body.String())
	}
	close(dialer.release)
	select {
	case response := <-first:
		if response.Code != http.StatusOK {
			t.Fatalf("first discovery failed: %d %s", response.Code, response.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("first discovery did not finish")
	}
}

func TestEmbeddedOpenAPIIncludesNativeProtocolContracts(t *testing.T) {
	var document map[string]any
	if err := json.Unmarshal(openAPIDocument, &document); err != nil {
		t.Fatal(err)
	}
	text := string(openAPIDocument)
	for _, expected := range []string{`"protocol"`, `"openai"`, `"responses"`, `"anthropic"`, `"/admin/v1/openai/discovery"`, `"/admin/v1/openai/migrate"`, `"terminal_unobserved"`, `"outcome_unknown"`} {
		if !strings.Contains(text, expected) {
			t.Fatalf("OpenAPI missing %s", expected)
		}
	}
	components := document["components"].(map[string]any)
	schemas := components["schemas"].(map[string]any)
	for name, count := range map[string]int{"Statistics": 25, "ProtocolStatistics": 24} {
		schema := schemas[name].(map[string]any)
		properties := schema["properties"].(map[string]any)
		required := schema["required"].([]any)
		if len(properties) != count || len(required) != count {
			t.Fatalf("OpenAPI %s incomplete: properties=%d required=%d", name, len(properties), len(required))
		}
	}
}

func TestListenerChangeKeepsCurrentManagementReachable(t *testing.T) {
	s := testAdmin(t)
	w := callAdmin(s, "PATCH", "/config", `{"host":{"admin_listen":"localhost:9876"}}`, "admin-secret", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = callAdmin(s, "GET", "/config", "", "admin-secret", "http://localhost:8766")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"restart_required":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestConfigurationMaintenanceReservesGateway(t *testing.T) {
	s := testAdmin(t)
	w := callAdmin(s, "PATCH", "/config", `{"device":{"uart.baud":230400}}`, "admin-secret", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if s.Gateway.Pause() {
		t.Fatal("gateway not reserved during pending confirmation")
	}
	w = callAdmin(s, "POST", "/firmware", "x", "admin-secret", "")
	if w.Code != 409 {
		t.Fatal("OTA accepted during config migration", w.Code)
	}
	w = callAdmin(s, "POST", "/config/confirm", "", "admin-secret", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if !s.Gateway.Pause() {
		t.Fatal("gateway not resumed after confirmation")
	}
	s.Gateway.Resume()
}

type stagingDevice struct {
	fakeDevice
	err   error
	calls int
}

func (d *stagingDevice) StageApply(context.Context, map[string]any) (json.RawMessage, error) {
	d.calls++
	return json.RawMessage(`{"pending":true}`), d.err
}

func TestRejectedDeviceStageAllowsImmediateCorrectedPatch(t *testing.T) {
	s := testAdmin(t)
	d := &stagingDevice{err: fmt.Errorf("%w: %w", device.ErrConfigNotApplied, &device.RPCRejection{Method: "config.stage", Code: "device_error", Message: "invalid value"})}
	s.Device = d
	w := callAdmin(s, "PATCH", "/config", `{"device":{"invalid":true}}`, "admin-secret", "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid value") {
		t.Fatal(w.Code, w.Body.String())
	}
	if s.configTimer != nil || !s.Gateway.Pause() {
		t.Fatal("known rejected stage retained gateway maintenance")
	}
	s.Gateway.Resume()
	d.err = nil
	w = callAdmin(s, "PATCH", "/config", `{"device":{"wifi.ssid":"corrected"}}`, "admin-secret", "")
	if w.Code != 200 || d.calls != 2 || s.configTimer == nil {
		t.Fatal("corrected patch did not execute immediately", w.Code, d.calls, w.Body.String())
	}
	if s.Gateway.Pause() {
		t.Fatal("successful apply did not reserve gateway until confirmation")
	}
	w = callAdmin(s, "POST", "/config/confirm", "", "admin-secret", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestAmbiguousConfigurationFailureKeepsMaintenance(t *testing.T) {
	for _, err := range []error{
		context.DeadlineExceeded,
		errors.New("invalid device JSON response"),
		&device.RPCRejection{Method: "config.apply", Code: "device_error", Message: "NVS staging failed"},
	} {
		t.Run(err.Error(), func(t *testing.T) {
			s := testAdmin(t)
			d := &stagingDevice{err: err}
			s.Device = d
			defer s.endConfigMaintenance()
			w := callAdmin(s, "PATCH", "/config", `{"device":{"wifi.ssid":"new"}}`, "admin-secret", "")
			if w.Code != 400 || s.configTimer == nil {
				t.Fatal("ambiguous failure did not retain recovery lease", w.Code)
			}
			if s.Gateway.Pause() {
				t.Fatal("ambiguous failure resumed gateway")
			}
			w = callAdmin(s, "PATCH", "/config", `{"device":{"wifi.ssid":"retry"}}`, "admin-secret", "")
			if w.Code != 409 || d.calls != 1 {
				t.Fatal("allowed another apply during uncertain transaction", w.Code, d.calls)
			}
		})
	}
}

func TestStateChangesRetainedSeparatelyFromSamples(t *testing.T) {
	s := testAdmin(t)
	first := len(s.Snapshot()["recent_changes"].([]map[string]any))
	s.refresh(context.Background())
	if got := len(s.Snapshot()["recent_changes"].([]map[string]any)); got != first {
		t.Fatal("unchanged sample created events")
	}
	if _, e := s.Config.Update(map[string]json.RawMessage{"idle_timeout_seconds": json.RawMessage(`60`)}); e != nil {
		t.Fatal(e)
	}
	s.refresh(context.Background())
	if got := len(s.Snapshot()["recent_changes"].([]map[string]any)); got != first+1 {
		t.Fatal("configuration transition not recorded")
	}
}

type recoveryDevice struct {
	fakeDevice
	bauds  []int
	paired bool
}

func (d *recoveryDevice) Connect(ctx context.Context, port string, baud int, flow bool) error {
	d.bauds = append(d.bauds, baud)
	if baud != 115200 {
		return errors.New("probe failed")
	}
	return nil
}
func (d *recoveryDevice) AutoPair(context.Context) error { d.paired = true; return nil }
func TestReconnectTriesConfirmedModeThenRecovery(t *testing.T) {
	s := testAdmin(t)
	d := &recoveryDevice{}
	s.Device = d
	_, e := s.Config.Update(map[string]json.RawMessage{"serial_port": json.RawMessage(`"COM12"`), "baud": json.RawMessage(`921600`), "flow_control": json.RawMessage(`true`)})
	if e != nil {
		t.Fatal(e)
	}
	s.Reconnect.Store(true)
	s.ReconnectOnce(context.Background())
	if len(d.bauds) != 2 || d.bauds[0] != 921600 || d.bauds[1] != 115200 || !d.paired {
		t.Fatalf("wrong recovery modes: %v", d.bauds)
	}
}
