package main

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uart2llm/internal/admin"
	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
	"uart2llm/internal/gateway"
	usageledger "uart2llm/internal/usage"
)

func TestAggregationStartupAndLedgerRestart(t *testing.T) {
	dir := t.TempDir()
	c, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	secrets := &credentials.Memory{}
	g := &gateway.Gateway{}
	a := &admin.Server{}
	closeModules, err := configureAggregation(c, secrets, g, a, dir, "http://127.0.0.1:9876", map[string]string{"codex": t.TempDir(), "claude": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeModules() })
	if a.Usage == nil || a.Clients == nil || g.UsageLedger != a.Usage || g.ResolveClientToken == nil {
		t.Fatal("startup did not wire modules")
	}
	if _, ok := g.ResolveClientToken("synthetic-unbound-token"); ok {
		t.Fatal("unbound token accepted")
	}
	clients, err := a.Clients.List()
	if err != nil || len(clients) != 2 {
		t.Fatalf("clients=%+v err=%v", clients, err)
	}
	now := time.Now().UTC().Add(-time.Second)
	if !g.UsageLedger.Append(usageledger.Record{ID: "restart-request", StartedAt: now.Add(-time.Second), FinishedAt: now,
		ClientID: "legacy", Protocol: "chat", Endpoint: "/v1/chat/completions", Outcome: "unknown", HTTPStatus: 200, DurationMS: 1000}) {
		t.Fatal("append rejected")
	}
	if err := closeModules(); err != nil {
		t.Fatal(err)
	}
	reopened, err := usageledger.Open(filepath.Join(dir, "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	page := reopened.Records(usageledger.Query{Start: now.Add(-time.Minute), End: now.Add(time.Minute), Limit: 50})
	if page.Total != 1 || page.Items[0].ID != "restart-request" {
		t.Fatalf("ledger restart=%+v", page)
	}
}

func TestAggregationStartupPreservesCorruptLedger(t *testing.T) {
	dir := t.TempDir()
	c, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	bad := []byte(`{"version":1,"items":[`)
	path := filepath.Join(dir, "usage.json")
	if err := os.WriteFile(path, bad, 0600); err != nil {
		t.Fatal(err)
	}
	g := &gateway.Gateway{}
	a := &admin.Server{}
	closeModules, err := configureAggregation(c, &credentials.Memory{}, g, a, dir, "http://127.0.0.1:9876", map[string]string{"codex": t.TempDir(), "claude": t.TempDir()})
	if err == nil || closeModules != nil || !errors.Is(err, usageledger.ErrCorrupt) || !strings.Contains(err.Error(), "existing data preserved") {
		t.Fatalf("corruption error=%v", err)
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil || !bytes.Equal(after, bad) || a.Usage != nil || a.Clients != nil || g.UsageLedger != nil {
		t.Fatalf("corrupt startup changed data or wired modules: %v", readErr)
	}
}

func TestAggregationStartupRejectsUnavailableClientState(t *testing.T) {
	dir := t.TempDir()
	c, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "clients")
	original := []byte("synthetic-existing-file")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	g := &gateway.Gateway{}
	a := &admin.Server{}
	closeModules, err := configureAggregation(c, &credentials.Memory{}, g, a, dir, "http://127.0.0.1:9876", map[string]string{"codex": t.TempDir(), "claude": t.TempDir()})
	if err == nil || closeModules != nil || !strings.Contains(err.Error(), "initialize client configuration manager") {
		t.Fatalf("client state failure=%v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil || !bytes.Equal(data, original) || a.Usage != nil || a.Clients != nil || g.UsageLedger != nil || g.ResolveClientToken != nil {
		t.Fatalf("failed client startup overwrote data or attached partial modules: %v", readErr)
	}
}

func TestAggregationCloseReportsPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	c, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &admin.Server{}
	closeModules, err := configureAggregation(c, &credentials.Memory{}, &gateway.Gateway{}, a, dir, "http://127.0.0.1:9876", map[string]string{"codex": t.TempDir(), "claude": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeModules() })
	if err := a.Usage.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "usage.json"), filepath.Join(dir, "usage.saved")); err != nil {
		t.Fatal(err)
	}
	// A directory at the snapshot target makes atomic replacement fail on all
	// supported platforms, without touching user data or relying on chmod.
	if err := os.Mkdir(filepath.Join(dir, "usage.json"), 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-time.Second)
	if !a.Usage.Append(usageledger.Record{ID: "unsaved-request", StartedAt: now, FinishedAt: now, Protocol: "chat", Outcome: "unknown", HTTPStatus: 200}) {
		t.Fatal("append rejected")
	}
	if err := closeModules(); err == nil {
		t.Fatal("shutdown hid ledger persistence failure")
	}
}

func TestActualListenerAddressAndClientBase(t *testing.T) {
	listeners, err := listen("localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, listener := range listeners {
			listener.Close()
		}
	}()
	_, port, err := net.SplitHostPort(listeners[0].Addr().String())
	if err != nil || port == "0" {
		t.Fatalf("actual port=%s err=%v", port, err)
	}
	for _, listener := range listeners {
		_, otherPort, _ := net.SplitHostPort(listener.Addr().String())
		if otherPort != port {
			t.Fatalf("localhost listener ports differ: %s and %s", port, otherPort)
		}
	}
	if actual := effectiveListenAddress("localhost:0", listeners[0]); actual != "localhost:"+port {
		t.Fatalf("actual=%s", actual)
	}
	if base := "http://" + listeners[0].Addr().String(); !strings.HasPrefix(base, "http://127.0.0.1:") || strings.Contains(base, "/v1") {
		t.Fatalf("invalid client base=%s", base)
	}
}
