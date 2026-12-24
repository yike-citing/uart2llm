package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"uart2llm/internal/config"
)

const (
	discoveryTTL                        = 5 * time.Minute
	automaticDiscoveryPreemptionTimeout = 2 * time.Second
)

type providerDiscoveryEntry struct {
	identity [32]byte
	provider string
	checked  time.Time
	expires  time.Time
	probing  bool
	cancel   context.CancelFunc
	done     chan struct{}
	paths    map[Protocol]string
}

type providerDiscoveryCache struct {
	mu         sync.Mutex
	entries    map[[32]byte]*providerDiscoveryEntry
	byProvider map[string][32]byte
	barrier    chan struct{}
}

func providerDiscoveryIdentity(provider config.Provider, key string, revision uint64) [32]byte {
	// Header overrides are part of the effective upstream identity. A saved
	// path result must never be reused after changing a vendor-specific auth or
	// routing header.
	headers := make([]string, 0, len(provider.Headers))
	for name, value := range provider.Headers {
		headers = append(headers, strings.ToLower(strings.TrimSpace(name))+"="+value)
	}
	sort.Strings(headers)
	return sha256.Sum256([]byte(provider.ID + "\x00" + provider.BaseURL + "\x00" + key + "\x00" + strings.Join(headers, "\x00") + "\x00" + strconv.FormatUint(revision, 10)))
}

// scheduleProviderDiscovery performs only bounded OPTIONS requests and keeps a
// separate identity/cache from the legacy OpenAI discovery state.
func (g *Gateway) scheduleProviderDiscovery(ctx context.Context, cfg config.Host, provider config.Provider, key string, revision uint64) {
	if provider.NativeProtocol() != "openai" || provider.ID == "" || strings.TrimSpace(key) == "" {
		return
	}
	id := providerDiscoveryIdentity(provider, key, revision)
	// Revision/key changes replace an old task only after its transport has
	// observed cancellation and closed. This keeps both task and connection
	// counts bounded while preventing a late probe from publishing evidence.
	g.providerDiscovery.mu.Lock()
	if barrier := g.providerDiscovery.barrier; barrier != nil {
		// A user request is waiting for the current probe set to close. Wait for
		// that short barrier, then continue this committed/lazy schedule rather
		// than silently dropping discovery.
		g.providerDiscovery.mu.Unlock()
		timer := time.NewTimer(automaticDiscoveryPreemptionTimeout)
		select {
		case <-barrier:
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
			return
		}
		g.providerDiscovery.mu.Lock()
	}
	if g.providerDiscovery.entries == nil {
		g.providerDiscovery.entries = map[[32]byte]*providerDiscoveryEntry{}
	}
	if g.providerDiscovery.byProvider == nil {
		g.providerDiscovery.byProvider = map[string][32]byte{}
	}
	validProviders := make(map[string]struct{})
	validProviders[provider.ID] = struct{}{}
	if cfg.Providers != nil {
		for _, current := range *cfg.Providers {
			validProviders[current.ID] = struct{}{}
		}
	}
	var stale []*providerDiscoveryEntry
	for entryID, existing := range g.providerDiscovery.entries {
		if existing.provider == "" {
			continue
		}
		if _, ok := validProviders[existing.provider]; ok {
			continue
		}
		if existing.probing {
			if existing.cancel != nil {
				existing.cancel()
			}
			stale = append(stale, existing)
		} else {
			delete(g.providerDiscovery.entries, entryID)
			if g.providerDiscovery.byProvider[existing.provider] == entryID {
				delete(g.providerDiscovery.byProvider, existing.provider)
			}
		}
	}
	if len(stale) > 0 {
		g.providerDiscovery.mu.Unlock()
		deadline := time.NewTimer(automaticDiscoveryPreemptionTimeout)
		for _, existing := range stale {
			if existing.done == nil {
				continue
			}
			select {
			case <-existing.done:
			case <-deadline.C:
				return
			}
		}
		if !deadline.Stop() {
			select {
			case <-deadline.C:
			default:
			}
		}
		g.providerDiscovery.mu.Lock()
		for entryID, existing := range g.providerDiscovery.entries {
			if _, ok := validProviders[existing.provider]; !ok && !existing.probing {
				delete(g.providerDiscovery.entries, entryID)
				if g.providerDiscovery.byProvider[existing.provider] == entryID {
					delete(g.providerDiscovery.byProvider, existing.provider)
				}
			}
		}
	}
	// Recheck after stale-task waits so concurrent refreshes cannot install two
	// tasks for the same effective identity.
	if existing := g.providerDiscovery.entries[id]; existing != nil && (existing.probing || time.Now().Before(existing.expires)) {
		g.providerDiscovery.mu.Unlock()
		return
	}
	oldID, hasOld := g.providerDiscovery.byProvider[provider.ID]
	old := g.providerDiscovery.entries[oldID]
	if hasOld && oldID != id && old != nil && old.probing {
		cancelOld, doneOld := old.cancel, old.done
		g.providerDiscovery.mu.Unlock()
		if cancelOld != nil {
			cancelOld()
		}
		if doneOld != nil {
			timer := time.NewTimer(automaticDiscoveryPreemptionTimeout)
			select {
			case <-doneOld:
				if !timer.Stop() {
					<-timer.C
				}
			case <-timer.C:
				return
			}
		}
		g.providerDiscovery.mu.Lock()
		if existing := g.providerDiscovery.entries[id]; existing != nil && (existing.probing || time.Now().Before(existing.expires)) {
			g.providerDiscovery.mu.Unlock()
			return
		}
		if currentID := g.providerDiscovery.byProvider[provider.ID]; currentID != oldID && currentID != id {
			// Another refresh won the replacement race while the old transport
			// was closing. Leave its current task authoritative.
			g.providerDiscovery.mu.Unlock()
			return
		}
		if g.providerDiscovery.byProvider[provider.ID] == oldID {
			delete(g.providerDiscovery.byProvider, provider.ID)
			delete(g.providerDiscovery.entries, oldID)
		}
	} else if hasOld && oldID != id {
		delete(g.providerDiscovery.entries, oldID)
		if g.providerDiscovery.byProvider[provider.ID] == oldID {
			delete(g.providerDiscovery.byProvider, provider.ID)
		}
	}
	now := time.Now()
	for entryID, existing := range g.providerDiscovery.entries {
		if !existing.probing && now.After(existing.expires) {
			delete(g.providerDiscovery.entries, entryID)
			if existing.provider != "" && g.providerDiscovery.byProvider[existing.provider] == entryID {
				delete(g.providerDiscovery.byProvider, existing.provider)
			}
		}
	}
	if len(g.providerDiscovery.entries) >= 8 {
		g.providerDiscovery.mu.Unlock()
		return
	}
	roundWait := g.discoveryRoundWait
	if roundWait <= 0 || roundWait > 20*time.Second {
		roundWait = 20 * time.Second
	}
	round, cancel := context.WithTimeout(ctx, roundWait)
	entry := &providerDiscoveryEntry{identity: id, provider: provider.ID, probing: true, cancel: cancel, done: make(chan struct{}), paths: map[Protocol]string{}}
	g.providerDiscovery.entries[id] = entry
	g.providerDiscovery.byProvider[provider.ID] = id
	g.providerDiscovery.mu.Unlock()
	go func() {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-round.Done():
			cancel()
			g.providerDiscovery.mu.Lock()
			entry.probing = false
			entry.cancel = nil
			close(entry.done)
			g.providerDiscovery.mu.Unlock()
			return
		}
		tmp := cfg
		tmp.UpstreamURL = provider.BaseURL
		tmp.OpenAIUnified = true
		chatFamily, responseFamily, err := discoveryRoutes(tmp)
		paths := []struct {
			protocol Protocol
			family   DiscoveryFamily
		}{}
		if err == nil {
			paths = append(paths, struct {
				protocol Protocol
				family   DiscoveryFamily
			}{ProtocolChat, chatFamily}, struct {
				protocol Protocol
				family   DiscoveryFamily
			}{ProtocolResponses, responseFamily})
		}
		for _, family := range paths {
			advertised := 0
			selectedPath := ""
			verifiedPath := ""
			for _, candidate := range family.family.Candidates {
				status, _ := g.probeOpenAIPathHeaders(round, tmp, key, candidate.Path, provider.Headers)
				switch status {
				case "verified":
					verifiedPath = candidate.Path
				case "advertised":
					advertised++
					selectedPath = candidate.Path
				}
				if round.Err() != nil {
					break
				}
			}
			if round.Err() == nil && (verifiedPath != "" || advertised == 1) {
				if verifiedPath != "" {
					selectedPath = verifiedPath
				}
				g.providerDiscovery.mu.Lock()
				if entry.paths[family.protocol] == "" {
					entry.paths[family.protocol] = selectedPath
				}
				g.providerDiscovery.mu.Unlock()
			}
			if round.Err() != nil {
				break
			}
		}
		cancel()
		g.providerDiscovery.mu.Lock()
		entry.probing = false
		entry.cancel = nil
		entry.checked = time.Now().UTC()
		entry.expires = entry.checked.Add(discoveryTTL)
		close(entry.done)
		g.providerDiscovery.mu.Unlock()
	}()
}

// ScheduleProviderDiscovery starts the isolated bounded probe after a
// configuration revision has been committed.
func (g *Gateway) ScheduleProviderDiscovery(ctx context.Context, cfg config.Host, provider config.Provider, key string, revision uint64) {
	g.scheduleProviderDiscovery(ctx, cfg, provider, key, revision)
}

// cachedProviderPath returns only evidence for this exact provider identity.
// Probes may advertise a route, but they are never treated as complete until
// the probe has closed; passive successful requests can populate the same
// entry without affecting legacy discovery.
func (g *Gateway) cachedProviderPath(provider config.Provider, key string, revision uint64, protocol Protocol) string {
	id := providerDiscoveryIdentity(provider, key, revision)
	g.providerDiscovery.mu.Lock()
	defer g.providerDiscovery.mu.Unlock()
	entry := g.providerDiscovery.entries[id]
	if entry == nil || entry.probing || time.Now().After(entry.expires) {
		return ""
	}
	return entry.paths[protocol]
}

// preemptProviderDiscovery cancels all named-provider probes and returns a
// close barrier. User traffic waits for this barrier before claiming one of
// the shared upstream slots, so background probes cannot cause avoidable 503s.
func (g *Gateway) preemptProviderDiscovery() <-chan struct{} {
	g.providerDiscovery.mu.Lock()
	if g.providerDiscovery.barrier != nil {
		barrier := g.providerDiscovery.barrier
		g.providerDiscovery.mu.Unlock()
		return barrier
	}
	var waits []<-chan struct{}
	for _, entry := range g.providerDiscovery.entries {
		if !entry.probing {
			continue
		}
		if entry.cancel != nil {
			entry.cancel()
		}
		if entry.done != nil {
			waits = append(waits, entry.done)
		}
	}
	if len(waits) == 0 {
		g.providerDiscovery.mu.Unlock()
		return nil
	}
	done := make(chan struct{})
	g.providerDiscovery.barrier = done
	g.providerDiscovery.mu.Unlock()
	go func() {
		for _, wait := range waits {
			<-wait
		}
		close(done)
		g.providerDiscovery.mu.Lock()
		if g.providerDiscovery.barrier == done {
			g.providerDiscovery.barrier = nil
		}
		g.providerDiscovery.mu.Unlock()
	}()
	return done
}

func (g *Gateway) observeProviderOpenAIRequest(provider config.Provider, key string, revision uint64, protocol Protocol, path string, status int, verified bool) {
	if provider.ID == "" || provider.NativeProtocol() != "openai" || !verified || status < 200 || status >= 300 || path == "" {
		return
	}
	id := providerDiscoveryIdentity(provider, key, revision)
	current, currentRevision := g.currentConfigSnapshot()
	if currentRevision != revision || current.Providers == nil {
		return
	}
	var currentProvider config.Provider
	for _, candidate := range *current.Providers {
		if candidate.ID == provider.ID {
			currentProvider = candidate
			break
		}
	}
	if currentProvider.ID == "" {
		return
	}
	currentKey, err := g.keyForProvider(current, protocol, currentProvider)
	if err != nil || currentKey == "" || providerDiscoveryIdentity(currentProvider, currentKey, currentRevision) != id {
		return
	}
	now := time.Now().UTC()
	g.providerDiscovery.mu.Lock()
	if g.providerDiscovery.entries == nil {
		g.providerDiscovery.entries = map[[32]byte]*providerDiscoveryEntry{}
	}
	entry := g.providerDiscovery.entries[id]
	if entry == nil {
		if len(g.providerDiscovery.entries) >= 8 {
			g.providerDiscovery.mu.Unlock()
			return
		}
		entry = &providerDiscoveryEntry{identity: id, provider: provider.ID, paths: map[Protocol]string{}}
		g.providerDiscovery.entries[id] = entry
		if g.providerDiscovery.byProvider == nil {
			g.providerDiscovery.byProvider = map[string][32]byte{}
		}
		g.providerDiscovery.byProvider[provider.ID] = id
	}
	if entry.probing {
		// A successful real request is stronger than an unfinished OPTIONS
		// round, so retain it and let the probe finish without overwriting it.
	}
	entry.paths[protocol] = path
	entry.checked, entry.expires = now, now.Add(discoveryTTL)
	g.providerDiscovery.mu.Unlock()
}

type DiscoveryCandidate struct {
	Kind       string `json:"kind"`
	Path       string `json:"path"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status,omitempty"`
}

type DiscoveryFamily struct {
	Status         string               `json:"status"`
	Selected       string               `json:"selected"`
	SelectedPath   string               `json:"selected_path"`
	ConfiguredPath string               `json:"configured_path"`
	AlternatePath  string               `json:"alternate_path"`
	Advertised     bool                 `json:"advertised"`
	Verified       bool                 `json:"verified"`
	Candidates     []DiscoveryCandidate `json:"candidates"`
}

type DiscoverySnapshot struct {
	Status         string          `json:"status"`
	CheckedAt      *time.Time      `json:"checked_at,omitempty"`
	ExpiresAt      *time.Time      `json:"expires_at,omitempty"`
	ConfigRevision uint64          `json:"config_revision"`
	Chat           DiscoveryFamily `json:"chat"`
	Responses      DiscoveryFamily `json:"responses"`
}

type openAIDiscovery struct {
	mu             sync.Mutex
	identity       [32]byte
	state          DiscoverySnapshot
	expires        time.Time
	alternate      map[Protocol]bool
	probing        bool
	probeCancel    context.CancelFunc
	pendingRefresh bool
	autoTimer      *time.Timer
	autoCancel     context.CancelFunc
	autoDone       chan struct{}
	autoCompleted  [32]byte
}

func discoveryIdentity(cfg config.Host, key string, revision uint64) [32]byte {
	return sha256.Sum256([]byte(cfg.UpstreamURL + "\x00" + cfg.OpenAIKeySource + "\x00" + key + "\x00" + strconv.FormatUint(revision, 10)))
}

func discoveryRoutes(cfg config.Host) (DiscoveryFamily, DiscoveryFamily, error) {
	target, err := url.Parse(cfg.UpstreamURL)
	if err != nil {
		return DiscoveryFamily{}, DiscoveryFamily{}, err
	}
	makeFamily := func(protocol Protocol, incoming, upstream string) DiscoveryFamily {
		r := route{protocol: protocol, upstream: upstream, generation: true, pathAllowed: true}
		u := &url.URL{Path: incoming}
		configuredPath, _ := targetPathMode(target, u, r, false)
		alternatePath, _ := targetPathMode(target, u, r, true)
		return DiscoveryFamily{
			Status: "idle", Selected: "configured", SelectedPath: configuredPath,
			ConfiguredPath: configuredPath, AlternatePath: alternatePath,
			Candidates: []DiscoveryCandidate{{Kind: "configured", Path: configuredPath, Status: "idle"}, {Kind: "alternate", Path: alternatePath, Status: "idle"}},
		}
	}
	return makeFamily(ProtocolChat, "/v1/chat/completions", "/v1/chat/completions"), makeFamily(ProtocolResponses, "/v1/responses", "/responses"), nil
}

func idleDiscovery(cfg config.Host, revision uint64, status string) DiscoverySnapshot {
	chat, responses, err := discoveryRoutes(cfg)
	if err != nil {
		chat, responses = DiscoveryFamily{Status: status, Selected: "configured"}, DiscoveryFamily{Status: status, Selected: "configured"}
	}
	chat.Status, responses.Status = status, status
	return DiscoverySnapshot{Status: status, ConfigRevision: revision, Chat: chat, Responses: responses}
}

func (g *Gateway) OpenAIDiscovery() DiscoverySnapshot {
	cfg, revision := g.currentConfigSnapshot()
	if !cfg.OpenAIUnified {
		return idleDiscovery(cfg, revision, "legacy")
	}
	key, err := g.key(cfg, ProtocolChat)
	if err != nil || key == "" {
		return idleDiscovery(cfg, revision, "not_configured")
	}
	id := discoveryIdentity(cfg, key, revision)
	g.discovery.mu.Lock()
	defer g.discovery.mu.Unlock()
	if g.discovery.probing {
		if g.discovery.identity == id {
			return cloneDiscoverySnapshot(g.discovery.state)
		}
		if g.discovery.pendingRefresh {
			return idleDiscovery(cfg, revision, "probing")
		}
		return idleDiscovery(cfg, revision, "busy")
	}
	if g.discovery.pendingRefresh {
		return idleDiscovery(cfg, revision, "probing")
	}
	if g.discovery.identity != id || time.Now().After(g.discovery.expires) {
		return idleDiscovery(cfg, revision, "idle")
	}
	return cloneDiscoverySnapshot(g.discovery.state)
}

func (g *Gateway) selectedOpenAIAlternate(cfg config.Host, revision uint64, key string, protocol Protocol) bool {
	if !cfg.OpenAIUnified {
		return false
	}
	id := discoveryIdentity(cfg, key, revision)
	g.discovery.mu.Lock()
	defer g.discovery.mu.Unlock()
	return g.discovery.identity == id && time.Now().Before(g.discovery.expires) && g.discovery.alternate[protocol]
}

func (g *Gateway) RefreshOpenAIDiscovery(ctx context.Context) DiscoverySnapshot {
	state, _ := g.refreshOpenAIDiscovery(ctx)
	return state
}

func (g *Gateway) refreshOpenAIDiscovery(ctx context.Context) (DiscoverySnapshot, bool) {
	cfg, revision := g.currentConfigSnapshot()
	if !cfg.OpenAIUnified {
		return idleDiscovery(cfg, revision, "legacy"), false
	}
	key, err := g.key(cfg, ProtocolChat)
	if err != nil || key == "" {
		return idleDiscovery(cfg, revision, "not_configured"), false
	}
	id := discoveryIdentity(cfg, key, revision)
	chat, responses, err := discoveryRoutes(cfg)
	if err != nil {
		return idleDiscovery(cfg, revision, "not_configured"), false
	}
	g.discovery.mu.Lock()
	if g.discovery.probing {
		if g.discovery.identity != id {
			g.discovery.pendingRefresh = true
			cancel := g.discovery.probeCancel
			g.discovery.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			return idleDiscovery(cfg, revision, "probing"), false
		}
		state := g.discovery.state
		if state.Status == "" {
			state = idleDiscovery(cfg, revision, "probing")
		}
		state = cloneDiscoverySnapshot(state)
		g.discovery.mu.Unlock()
		return state, false
	}
	previous := cloneDiscoverySnapshot(g.discovery.state)
	previousExpires := g.discovery.expires
	previousAlternate := map[Protocol]bool{ProtocolChat: g.discovery.alternate[ProtocolChat], ProtocolResponses: g.discovery.alternate[ProtocolResponses]}
	if g.discovery.identity != id || time.Now().After(g.discovery.expires) {
		previous = DiscoverySnapshot{}
		previousExpires = time.Time{}
		previousAlternate = nil
		g.discovery.expires = time.Time{}
		g.discovery.alternate = nil
	}
	g.discovery.pendingRefresh = false
	roundWait := g.discoveryRoundWait
	if roundWait <= 0 {
		roundWait = 20 * time.Second
	}
	round, cancel := context.WithTimeout(ctx, roundWait)
	g.discovery.probing = true
	g.discovery.probeCancel = cancel
	g.discovery.identity = id
	state := DiscoverySnapshot{Status: "probing", ConfigRevision: revision, Chat: chat, Responses: responses}
	g.discovery.state = cloneDiscoverySnapshot(state)
	g.discovery.mu.Unlock()

	defer cancel()
	for _, family := range []struct {
		protocol Protocol
		value    *DiscoveryFamily
	}{{ProtocolChat, &state.Chat}, {ProtocolResponses, &state.Responses}} {
		for i := range family.value.Candidates {
			candidate := &family.value.Candidates[i]
			probeWait := g.discoveryProbeWait
			if probeWait <= 0 {
				probeWait = 5 * time.Second
			}
			operation, stop := context.WithTimeout(round, probeWait)
			candidate.Status, candidate.HTTPStatus = g.probeOpenAIPath(operation, cfg, key, candidate.Path)
			stop()
			if round.Err() != nil {
				break
			}
		}
		selectDiscoveryFamily(family.value)
	}
	state.Status = aggregateDiscovery(state.Chat.Status, state.Responses.Status)
	now := time.Now().UTC()
	expires := now.Add(discoveryTTL)
	state.CheckedAt, state.ExpiresAt = &now, &expires

	currentCfg, currentRevision := g.currentConfigSnapshot()
	currentKey, currentErr := g.key(currentCfg, ProtocolChat)
	currentID := discoveryIdentity(currentCfg, currentKey, currentRevision)
	g.discovery.mu.Lock()
	installed := false
	currentState := g.discovery.state
	if currentErr == nil && currentKey != "" && currentCfg.OpenAIUnified && currentID == id && g.discovery.identity == id && round.Err() == nil {
		preserveVerified(&state.Chat, previous.Chat, g.discovery.state.Chat)
		preserveVerified(&state.Responses, previous.Responses, g.discovery.state.Responses)
		state.Status = aggregateDiscovery(state.Chat.Status, state.Responses.Status)
		g.discovery.state = state
		g.discovery.expires = expires
		g.discovery.alternate = map[Protocol]bool{ProtocolChat: state.Chat.Selected == "alternate", ProtocolResponses: state.Responses.Selected == "alternate"}
		installed = true
	} else if g.discovery.identity == id && round.Err() != nil {
		restored := previous
		restoredExpires := previousExpires
		restoredAlternate := previousAlternate
		if restored.Status == "" {
			restored = idleDiscovery(cfg, revision, "idle")
		}
		if mergePassiveEvidence(&restored, currentState) {
			restoredExpires = g.discovery.expires
		}
		g.discovery.state = restored
		g.discovery.expires = restoredExpires
		g.discovery.alternate = restoredAlternate
	}
	g.discovery.probing = false
	g.discovery.probeCancel = nil
	pending := g.discovery.pendingRefresh
	g.discovery.mu.Unlock()
	if pending {
		go func() { _, _ = g.refreshOpenAIDiscovery(context.Background()) }()
	}
	return g.OpenAIDiscovery(), installed
}

func preserveVerified(destination *DiscoveryFamily, sources ...DiscoveryFamily) {
	for _, source := range sources {
		if source.Verified && source.Selected == destination.Selected {
			destination.Verified = true
			destination.Status = "verified"
			return
		}
	}
}

func mergePassiveEvidence(destination *DiscoverySnapshot, source DiscoverySnapshot) bool {
	if source.CheckedAt == nil {
		return false
	}
	if source.Chat.Status != "idle" && source.Chat.Status != "probing" {
		destination.Chat = source.Chat
	}
	if source.Responses.Status != "idle" && source.Responses.Status != "probing" {
		destination.Responses = source.Responses
	}
	destination.Status = aggregateDiscovery(destination.Chat.Status, destination.Responses.Status)
	destination.CheckedAt = source.CheckedAt
	destination.ExpiresAt = source.ExpiresAt
	return true
}

func cloneDiscoverySnapshot(source DiscoverySnapshot) DiscoverySnapshot {
	clone := source
	clone.Chat.Candidates = append([]DiscoveryCandidate(nil), source.Chat.Candidates...)
	clone.Responses.Candidates = append([]DiscoveryCandidate(nil), source.Responses.Candidates...)
	if source.CheckedAt != nil {
		checked := *source.CheckedAt
		clone.CheckedAt = &checked
	}
	if source.ExpiresAt != nil {
		expires := *source.ExpiresAt
		clone.ExpiresAt = &expires
	}
	return clone
}

func (g *Gateway) InvalidateOpenAIDiscovery() {
	g.discovery.mu.Lock()
	if g.discovery.autoTimer != nil {
		g.discovery.autoTimer.Stop()
		g.discovery.autoTimer = nil
	}
	autoCancel := g.discovery.autoCancel
	probeCancel := g.discovery.probeCancel
	g.discovery.identity = [32]byte{}
	g.discovery.state = DiscoverySnapshot{}
	g.discovery.expires = time.Time{}
	g.discovery.alternate = nil
	g.discovery.autoCompleted = [32]byte{}
	g.discovery.mu.Unlock()
	if autoCancel != nil {
		autoCancel()
	}
	if probeCancel != nil {
		probeCancel()
	}
}

func selectDiscoveryFamily(f *DiscoveryFamily) {
	configured, alternate := f.Candidates[0], f.Candidates[1]
	f.Selected, f.SelectedPath = "configured", f.ConfiguredPath
	if configured.Status == "unsupported" && alternate.Status == "advertised" {
		f.Selected, f.SelectedPath = "alternate", f.AlternatePath
	}
	selected := configured
	if f.Selected == "alternate" {
		selected = alternate
	}
	f.Advertised = selected.Status == "advertised"
	if configured.Status == "advertised" && alternate.Status == "advertised" {
		f.Status = "ambiguous"
		return
	}
	f.Status = selected.Status
	if f.Status == "idle" {
		f.Status = "unknown"
	}
}

func aggregateDiscovery(chat, responses string) string {
	if chat == "verified" && responses == "verified" {
		return "verified"
	}
	for _, status := range []string{"probing", "legacy", "not_configured", "paused", "busy", "auth", "network", "rate_limited", "upstream_error", "ambiguous", "unknown", "unsupported"} {
		if chat == status || responses == status {
			return status
		}
	}
	if chat == "advertised" || responses == "advertised" {
		return "advertised"
	}
	return "idle"
}

func (g *Gateway) probeOpenAIPath(ctx context.Context, cfg config.Host, key, path string) (string, int) {
	return g.probeOpenAIPathHeaders(ctx, cfg, key, path, nil)
}

func (g *Gateway) probeOpenAIPathHeaders(ctx context.Context, cfg config.Host, key, path string, headers map[string]string) (string, int) {
	if g == nil || g.Dialer == nil {
		return "network", 0
	}
	if g.UserPaused() {
		return "paused", 0
	}
	if g.maintenance.Load() || g.UserPaused() {
		return "paused", 0
	}
	for {
		n := g.active.Load()
		if n >= int32(cfg.MaxConcurrent) {
			return "busy", 0
		}
		if g.active.CompareAndSwap(n, n+1) {
			break
		}
	}
	defer g.active.Add(-1)
	if g.maintenance.Load() || g.UserPaused() {
		return "paused", 0
	}
	target, err := url.Parse(cfg.UpstreamURL)
	if err != nil || target.Scheme != "https" {
		return "not_configured", 0
	}
	target.Path, target.RawPath, target.RawQuery = path, "", ""
	req, err := http.NewRequestWithContext(ctx, http.MethodOptions, target.String(), nil)
	if err != nil {
		return "unknown", 0
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	connections := newRequestConnections(g.Dialer, 5*time.Second, 5*time.Second)
	defer connections.close()
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, ForceAttemptHTTP2: false, MaxConnsPerHost: 1, MaxResponseHeaderBytes: 32 << 10, ResponseHeaderTimeout: 5 * time.Second, TLSHandshakeTimeout: 5 * time.Second, TLSClientConfig: g.TLSConfig, DialContext: connections.dial}
	defer tr.CloseIdleConnections()
	response, err := tr.RoundTrip(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return "network", 0
		}
		return "network", 0
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4097))
	if len(body) > 4096 {
		body = nil
	}
	return classifyProbeResponse(response, body), response.StatusCode
}

func classifyProbeResponse(response *http.Response, body []byte) string {
	status := response.StatusCode
	if status >= 200 && status < 300 && headerAllowsPost(response.Header.Get("Allow")) {
		return "advertised"
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "auth"
	case http.StatusTooManyRequests:
		return "rate_limited"
	}
	if (status == http.StatusNotFound || status == http.StatusGone || status == http.StatusNotImplemented) && explicitUnsupported(response.Header.Get("Content-Type"), body) {
		return "unsupported"
	}
	if status >= 500 {
		return "upstream_error"
	}
	return "unknown"
}

func headerAllowsPost(value string) bool {
	for _, method := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(method), http.MethodPost) {
			return true
		}
	}
	return false
}

func explicitUnsupported(contentType string, body []byte) bool {
	if !strings.Contains(strings.ToLower(contentType), "json") || len(body) == 0 {
		return false
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil {
		return false
	}
	errorObject := rawObject(root, "error")
	if errorObject == nil {
		errorObject = root
	}
	var code, message string
	_ = json.Unmarshal(errorObject["code"], &code)
	_ = json.Unmarshal(errorObject["message"], &message)
	code = strings.ToLower(strings.TrimSpace(code))
	switch code {
	case "unsupported_endpoint", "endpoint_not_found", "route_not_found", "path_not_found", "unknown_endpoint", "unknown_route", "no_route":
		return true
	}
	message = strings.ToLower(strings.TrimSpace(message))
	for _, phrase := range []string{"unsupported endpoint", "unsupported route", "unsupported path", "endpoint not found", "route not found", "path not found", "unknown endpoint", "unknown route", "no route for", "no route matched"} {
		if strings.Contains(message, phrase) {
			return true
		}
	}
	return false
}

func (g *Gateway) observeOpenAIRequest(cfg config.Host, revision uint64, key string, protocol Protocol, alternate bool, status int, verified bool) {
	if !cfg.OpenAIUnified {
		return
	}
	id := discoveryIdentity(cfg, key, revision)
	currentCfg, currentRevision := g.currentConfigSnapshot()
	currentKey, err := g.key(currentCfg, ProtocolChat)
	if err != nil || currentKey == "" || discoveryIdentity(currentCfg, currentKey, currentRevision) != id {
		return
	}
	now := time.Now().UTC()
	expires := now.Add(discoveryTTL)
	g.discovery.mu.Lock()
	if g.discovery.identity != id || (!g.discovery.probing && time.Now().After(g.discovery.expires)) {
		chat, responses, err := discoveryRoutes(cfg)
		if err != nil {
			g.discovery.mu.Unlock()
			return
		}
		g.discovery.identity = id
		g.discovery.state = DiscoverySnapshot{Status: "idle", ConfigRevision: revision, Chat: chat, Responses: responses}
		g.discovery.alternate = map[Protocol]bool{}
	}
	family := &g.discovery.state.Chat
	if protocol == ProtocolResponses {
		family = &g.discovery.state.Responses
	}
	family.Selected = "configured"
	family.SelectedPath = family.ConfiguredPath
	if alternate {
		family.Selected = "alternate"
		family.SelectedPath = family.AlternatePath
	}
	if verified {
		family.Verified = true
		family.Status = "verified"
	} else if !family.Verified {
		family.Status = passiveStatus(status)
	}
	g.discovery.state.Status = aggregateDiscovery(g.discovery.state.Chat.Status, g.discovery.state.Responses.Status)
	g.discovery.state.CheckedAt, g.discovery.state.ExpiresAt = &now, &expires
	g.discovery.expires = expires
	g.scheduleAutomaticDiscoveryLocked(id)
	g.discovery.mu.Unlock()
}

func (g *Gateway) scheduleAutomaticDiscoveryLocked(id [32]byte) {
	if g.discovery.autoCompleted != id && g.discovery.autoTimer == nil && g.discovery.autoDone == nil && !g.discovery.probing && (g.discovery.state.Chat.Status == "idle" || g.discovery.state.Responses.Status == "idle") {
		g.discovery.autoTimer = time.AfterFunc(300*time.Millisecond, func() { g.runAutomaticDiscovery(id) })
	}
}

func passiveStatus(status int) string {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "auth"
	case http.StatusTooManyRequests:
		return "rate_limited"
	}
	if status >= 500 {
		return "upstream_error"
	}
	return "unknown"
}

func (g *Gateway) runAutomaticDiscovery(id [32]byte) {
	g.discovery.mu.Lock()
	g.discovery.autoTimer = nil
	if g.discovery.identity != id || g.discovery.probing || g.discovery.autoCompleted == id || g.active.Load() != 0 || g.UserPaused() || g.maintenance.Load() {
		g.discovery.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	g.discovery.autoCancel, g.discovery.autoDone = cancel, done
	g.discovery.mu.Unlock()
	completed := false
	defer func() {
		cancel()
		close(done)
		g.discovery.mu.Lock()
		if g.discovery.autoDone == done {
			g.discovery.autoCancel, g.discovery.autoDone = nil, nil
		}
		g.discovery.mu.Unlock()
	}()
	_, completed = g.refreshOpenAIDiscovery(ctx)
	if completed {
		g.discovery.mu.Lock()
		if g.discovery.identity == id {
			g.discovery.autoCompleted = id
		}
		g.discovery.mu.Unlock()
	}
}

func (g *Gateway) preemptAutomaticDiscovery() <-chan struct{} {
	g.discovery.mu.Lock()
	if g.discovery.autoTimer != nil {
		g.discovery.autoTimer.Stop()
		g.discovery.autoTimer = nil
	}
	cancel, done := g.discovery.autoCancel, g.discovery.autoDone
	g.discovery.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return done
}
