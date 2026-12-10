package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestWiFiProfileEndpointsAndLegacyFallback(t *testing.T) {
	t.Run("profiles CRUD, switch, and probe", func(t *testing.T) {
		s := testAdmin(t)
		var calls []string
		var lastParams map[string]any
		s.Device = &scriptedAdminDevice{rpc: func(method string, params map[string]any) (json.RawMessage, error) {
			calls = append(calls, method)
			if method != "state.get" {
				lastParams = params
			}
			switch method {
			case "wifi.profiles.list":
				return json.RawMessage(`{"active_ssid":"Office-WiFi","target_ssid":"Office-WiFi","wifi_connected":true,"wifi_ip_ready":true,"connected":true,"probe":{"state":"online","ok":true,"baidu_ms":24,"ustc_ms":31},"profiles":[{"ssid":"Office-WiFi","auto_connect":true,"has_password":true},{"ssid":"Guest-WiFi","auto_connect":false,"has_password":false}]}`), nil
			case "wifi.profiles.save":
				return json.RawMessage(`{"active_ssid":"Office-WiFi","profiles":[{"ssid":"Office-WiFi","auto_connect":false,"has_password":true}]}`), nil
			case "wifi.profiles.switch":
				return json.RawMessage(`{"active_ssid":"Guest-WiFi","profiles":[{"ssid":"Guest-WiFi","auto_connect":false,"has_password":false}]}`), nil
			case "wifi.profiles.delete":
				return json.RawMessage(`{"active_ssid":null,"profiles":[]}`), nil
			case "network.probe":
				return json.RawMessage(`{"state":"online","ok":true,"baidu_ms":19,"ustc_ms":-1}`), nil
			case "state.get":
				return json.RawMessage(`{"session":1,"revision":1,"network":{"network_epoch":1,"connected":true}}`), nil
			default:
				return nil, errors.New("unexpected method: " + method)
			}
		}}

		w := callAdmin(s, http.MethodGet, "/wifi/profiles", "", "admin-secret", "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /wifi/profiles failed: %d %s", w.Code, w.Body.String())
		}

		w = callAdmin(s, http.MethodPost, "/wifi/profiles", `{"ssid":"Office-WiFi","password_mode":"keep","auto_connect":false,"connect_now":false}`, "admin-secret", "")
		if w.Code != http.StatusOK {
			t.Fatalf("POST /wifi/profiles failed: %d %s", w.Code, w.Body.String())
		}
		if lastParams["ssid"] != "Office-WiFi" || lastParams["password_mode"] != "keep" || lastParams["auto_connect"] != false || lastParams["connect_now"] != false {
			t.Fatalf("unexpected wifi.profiles.save params: %#v", lastParams)
		}

		w = callAdmin(s, http.MethodPost, "/wifi/switch", `{"ssid":"Guest-WiFi"}`, "admin-secret", "")
		if w.Code != http.StatusOK {
			t.Fatalf("POST /wifi/switch failed: %d %s", w.Code, w.Body.String())
		}
		if lastParams["ssid"] != "Guest-WiFi" {
			t.Fatalf("unexpected wifi.profiles.switch params: %#v", lastParams)
		}

		w = callAdmin(s, http.MethodDelete, "/wifi/profiles", `{"ssid":"Guest-WiFi"}`, "admin-secret", "")
		if w.Code != http.StatusOK {
			t.Fatalf("DELETE /wifi/profiles failed: %d %s", w.Code, w.Body.String())
		}

		w = callAdmin(s, http.MethodPost, "/wifi/probe", `{}`, "admin-secret", "")
		if w.Code != http.StatusOK {
			t.Fatalf("POST /wifi/probe failed: %d %s", w.Code, w.Body.String())
		}
		var probe map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &probe); err != nil || probe["ok"] != true {
			t.Fatalf("unexpected probe response: %v %s", err, w.Body.String())
		}
	})

	t.Run("legacy firmware fallback", func(t *testing.T) {
		s := testAdmin(t)
		s.Device = &scriptedAdminDevice{rpc: func(method string, params map[string]any) (json.RawMessage, error) {
			switch method {
			case "wifi.profiles.list":
				return nil, errors.New("Unknown method")
			case "config.get":
				return json.RawMessage(`{"effective":{"wifi.ssid":"XB-TEST","wifi.password":true}}`), nil
			default:
				return nil, errors.New("unexpected method")
			}
		}}
		w := callAdmin(s, http.MethodGet, "/wifi/profiles", "", "admin-secret", "")
		if w.Code != http.StatusOK {
			t.Fatalf("legacy GET /wifi/profiles failed: %d %s", w.Code, w.Body.String())
		}
		var body struct {
			Legacy   bool             `json:"legacy_firmware"`
			Profiles []map[string]any `json:"profiles"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || !body.Legacy || len(body.Profiles) != 1 || body.Profiles[0]["ssid"] != "XB-TEST" {
			t.Fatalf("unexpected legacy fallback body: %v %+v", err, body)
		}
	})
}
