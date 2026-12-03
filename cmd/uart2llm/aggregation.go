package main

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"

	"uart2llm/internal/admin"
	"uart2llm/internal/clientconfig"
	"uart2llm/internal/config"
	"uart2llm/internal/credentials"
	"uart2llm/internal/gateway"
	"uart2llm/internal/inspector"
	"uart2llm/internal/sessions"
	usageledger "uart2llm/internal/usage"
)

func effectiveListenAddress(configured string, listener net.Listener) string {
	host, _, _ := net.SplitHostPort(configured)
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	return net.JoinHostPort(host, port)
}

// roots is nil in production. Tests inject temporary client directories and a
// memory credential store, never the real user profile or system credentials.
func configureAggregation(c *config.Store, secrets credentials.Store, g *gateway.Gateway, a *admin.Server,
	stateDir, apiBaseURL string, roots map[string]string) (func() error, error) {
	ledger, err := usageledger.Open(filepath.Join(stateDir, "usage.json"))
	if err != nil {
		return nil, fmt.Errorf("initialize request ledger (existing data preserved): %w", err)
	}
	clients, err := clientconfig.Open(clientconfig.Options{
		StateDir: filepath.Join(stateDir, "clients"), Secrets: secrets,
		Snapshot: c.Snapshot, APIBaseURL: func() string { return apiBaseURL }, Roots: roots,
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("initialize client configuration manager (existing data preserved): %w", err), ledger.Close())
	}
	insp := inspector.New()
	var localSessions *sessions.Scanner
	if roots != nil {
		localSessions = sessions.NewScanner(roots["claude"], roots["codex"])
	} else {
		localSessions = sessions.NewDefaultScanner()
	}
	g.UsageLedger = ledger
	g.Inspector = insp
	g.ResolveClientToken = clients.ResolveToken
	a.Usage, a.Clients, a.Inspector, a.LocalSessions = ledger, clients, insp, localSessions
	return ledger.Close, nil
}
