package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
)

func TestSetUpstreamCredentialUsesLiveDaemon(t *testing.T) {
	var posted map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer admin-secret" {
			http.Error(w, "missing admin authentication", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/admin/v1/state":
			io.WriteString(w, `{}`)
		case "/admin/v1/credentials":
			if err := json.NewDecoder(r.Body).Decode(&posted); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	t.Setenv("UART2LLM_DATA_DIR", dir)
	store, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	address := strings.TrimPrefix(server.URL, "http://")
	encoded, _ := json.Marshal(address)
	if _, err = store.Update(map[string]json.RawMessage{"admin_listen": encoded}); err != nil {
		t.Fatal(err)
	}
	secrets := &credentials.Memory{}
	if err = secrets.Set("admin-token", "admin-secret"); err != nil {
		t.Fatal(err)
	}
	if err = setUpstreamCredential(store, secrets, "openai", "upstream-key", "rotated-secret"); err != nil {
		t.Fatal(err)
	}
	if posted["protocol"] != "openai" || posted["upstream_key"] != "rotated-secret" {
		t.Fatalf("credential was not routed through the daemon: %+v", posted)
	}
	if _, err = secrets.Get("upstream-key"); err == nil {
		t.Fatal("live credential rotation unexpectedly used the offline store path")
	}
}

func TestSetUpstreamCredentialFallsBackWhenDaemonIsOffline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("UART2LLM_DATA_DIR", dir)
	store, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	secrets := &credentials.Memory{}
	if err = setUpstreamCredential(store, secrets, "responses", "responses-key", "offline-secret"); err != nil {
		t.Fatal(err)
	}
	got, err := secrets.Get("responses-key")
	if err != nil || got != "offline-secret" {
		t.Fatalf("offline credential was not stored: got=%q err=%v", got, err)
	}
}
