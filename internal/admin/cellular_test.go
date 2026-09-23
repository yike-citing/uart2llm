package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

type scriptedAdminDevice struct {
	fakeDevice
	rpc func(string, map[string]any) (json.RawMessage, error)
}

func (*scriptedAdminDevice) Status() map[string]any {
	return map[string]any{"connected": true, "paired": true, "baud": 115200}
}

func (d *scriptedAdminDevice) RPC(_ context.Context, method string, params any) (json.RawMessage, error) {
	values, _ := params.(map[string]any)
	return d.rpc(method, values)
}

func TestDeviceConfigSchemaSupportsPagedAndLegacyFirmware(t *testing.T) {
	t.Run("paged", func(t *testing.T) {
		s := testAdmin(t)
		calls := 0
		s.Device = &scriptedAdminDevice{rpc: func(method string, params map[string]any) (json.RawMessage, error) {
			if method != "config.schema" || params["limit"] != deviceSchemaPageLimit {
				t.Fatalf("unexpected request: %s %#v", method, params)
			}
			calls++
			offset := params["offset"].(int)
			end := offset + deviceSchemaPageLimit
			if end > 18 {
				end = 18
			}
			items := make([]map[string]any, 0, end-offset)
			for i := offset; i < end; i++ {
				items = append(items, map[string]any{"name": fmt.Sprintf("field.%d", i)})
			}
			var next any
			if end < 18 {
				next = end
			}
			out, _ := json.Marshal(map[string]any{"items": items, "total": 18, "next_offset": next})
			return out, nil
		}}
		w := callAdmin(s, http.MethodGet, "/config/schema", "", "admin-secret", "")
		if w.Code != http.StatusOK || calls != 3 {
			t.Fatalf("paged schema failed: code=%d calls=%d body=%s", w.Code, calls, w.Body.String())
		}
		var response struct {
			Device []map[string]any `json:"device"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.Device) != 18 || response.Device[17]["name"] != "field.17" {
			t.Fatalf("paged schema was not assembled: err=%v response=%+v", err, response)
		}
	})

	t.Run("legacy", func(t *testing.T) {
		s := testAdmin(t)
		calls := 0
		s.Device = &scriptedAdminDevice{rpc: func(method string, params map[string]any) (json.RawMessage, error) {
			calls++
			return json.RawMessage(`[{"name":"wifi.ssid"}]`), nil
		}}
		w := callAdmin(s, http.MethodGet, "/config/schema", "", "admin-secret", "")
		if w.Code != http.StatusOK || calls != 1 || !json.Valid(w.Body.Bytes()) {
			t.Fatalf("legacy schema failed: code=%d calls=%d body=%s", w.Code, calls, w.Body.String())
		}
	})
}

func TestDeviceConfigSchemaRejectsNonProgress(t *testing.T) {
	s := testAdmin(t)
	s.Device = &scriptedAdminDevice{rpc: func(method string, params map[string]any) (json.RawMessage, error) {
		return json.RawMessage(`{"items":[{"name":"wifi.ssid"}],"total":2,"next_offset":0}`), nil
	}}
	w := callAdmin(s, http.MethodGet, "/config/schema", "", "admin-secret", "")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("non-progressing schema accepted: %d %s", w.Code, w.Body.String())
	}
}

func TestRefreshEnrichesOnlyMatchingCellularAndConnectionDetails(t *testing.T) {
	s := testAdmin(t)
	base := json.RawMessage(`{"session":7,"revision":11,"network":{"network_epoch":3,"connected":true,"active_uplink":"cellular","wifi_connected":false,"cellular":{"phase":"ip_ready","effective_transport":"uart_ppp"},"connections":[{"channel":1,"open":true,"phase":"open"}]}}`)
	s.Device = &scriptedAdminDevice{rpc: func(method string, params map[string]any) (json.RawMessage, error) {
		switch method {
		case "state.get":
			return base, nil
		case "state.detail":
			switch params["section"] {
			case "cellular":
				return json.RawMessage(`{"session":7,"revision":11,"network_epoch":3,"section":"cellular","data":{"registration":"home","signal_dbm":-73}}`), nil
			case "connections":
				if params["offset"] == 0 {
					return json.RawMessage(`{"session":7,"revision":11,"network_epoch":3,"section":"connections","data":{"items":[{"channel":1},{"channel":2}],"total":3,"next_offset":2}}`), nil
				}
				return json.RawMessage(`{"session":7,"revision":11,"network_epoch":3,"section":"connections","data":{"items":[{"channel":3}],"total":3,"next_offset":null}}`), nil
			}
		}
		return nil, fmt.Errorf("unexpected RPC %s %#v", method, params)
	}}
	s.refresh(context.Background())
	deviceState := s.Snapshot()["device"].(map[string]any)
	network := deviceState["network"].(map[string]any)
	cellular := network["cellular"].(map[string]any)
	connections := network["connections"].([]any)
	if cellular["phase"] != "ip_ready" || cellular["registration"] != "home" || len(connections) != 3 {
		t.Fatalf("detail enrichment mismatch: cellular=%+v connections=%+v", cellular, connections)
	}
	changes := s.Snapshot()["recent_changes"].([]map[string]any)
	want := map[string]any{"wifi_connected": false, "uplink_connected": true, "active_uplink": "cellular", "cellular_phase": "ip_ready", "cellular_transport": "uart_ppp"}
	for _, change := range changes {
		delete(want, change["field"].(string))
	}
	if len(want) != 0 {
		t.Fatalf("missing network transition facts: %+v", want)
	}
}

func TestRefreshDoesNotRequestDetailsFromLegacyFirmware(t *testing.T) {
	s := testAdmin(t)
	detailCalls := 0
	s.Device = &scriptedAdminDevice{rpc: func(method string, params map[string]any) (json.RawMessage, error) {
		switch method {
		case "state.get":
			return json.RawMessage(`{"session":0,"revision":0,"network":{"connected":true,"connections":[{"channel":1,"open":true}]}}`), nil
		case "state.detail":
			detailCalls++
			return nil, errors.New("unknown method")
		default:
			return nil, errors.New("unexpected RPC")
		}
	}}
	s.refresh(context.Background())
	deviceState := s.Snapshot()["device"].(map[string]any)
	if detailCalls != 0 || deviceState["detail_errors"] != nil {
		t.Fatalf("legacy firmware was probed for state details: calls=%d device=%+v", detailCalls, deviceState)
	}
	network := deviceState["network"].(map[string]any)
	if len(network["connections"].([]any)) != 1 {
		t.Fatalf("legacy connection summary changed: %+v", network["connections"])
	}
}

func TestParseDeviceStateIdentityRequiresAllFieldsButAllowsZero(t *testing.T) {
	identity, err := parseDeviceStateIdentity(json.RawMessage(`{"session":0,"revision":0,"network":{"network_epoch":0}}`))
	if err != nil || identity != (deviceStateIdentity{}) {
		t.Fatalf("zero identity should be valid: identity=%+v err=%v", identity, err)
	}
	for _, raw := range []string{
		`{"revision":0,"network":{"network_epoch":0}}`,
		`{"session":0,"network":{"network_epoch":0}}`,
		`{"session":0,"revision":0,"network":{}}`,
	} {
		if _, err := parseDeviceStateIdentity(json.RawMessage(raw)); err == nil {
			t.Fatalf("incomplete identity accepted: %s", raw)
		}
	}
}

func TestRefreshRetainsCompactStateWhenDetailIsStaleOrUnavailable(t *testing.T) {
	s := testAdmin(t)
	s.Device = &scriptedAdminDevice{rpc: func(method string, params map[string]any) (json.RawMessage, error) {
		switch method {
		case "state.get":
			return json.RawMessage(`{"session":7,"revision":11,"network":{"network_epoch":3,"connected":true,"active_uplink":"wifi","wifi_connected":true,"cellular":{"phase":"disabled"},"connections":[{"channel":1,"open":true}]}}`), nil
		case "state.detail":
			if params["section"] == "cellular" {
				return json.RawMessage(`{"session":7,"revision":11,"network_epoch":4,"section":"cellular","data":{"phase":"ip_ready"}}`), nil
			}
			return json.RawMessage(`{"session":7,"revision":11,"network_epoch":3,"section":"connections","data":{"items":[{"channel":1,"open":true,"phase":"open"},{"channel":2,"open":false,"phase":"closed"}],"total":2,"next_offset":null}}`), nil
		}
		return nil, errors.New("unexpected RPC")
	}}
	s.refresh(context.Background())
	deviceState := s.Snapshot()["device"].(map[string]any)
	network := deviceState["network"].(map[string]any)
	cellular := network["cellular"].(map[string]any)
	connections := network["connections"].([]any)
	errorsBySection := deviceState["detail_errors"].(map[string]string)
	if cellular["phase"] != "disabled" || len(connections) != 2 || errorsBySection["cellular"] == "" || errorsBySection["connections"] != "" {
		t.Fatalf("compact state was not retained truthfully: device=%+v", deviceState)
	}
}
