package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"uart2llm/internal/credentials"
	"uart2llm/internal/link"
	"uart2llm/internal/security"
	"uart2llm/internal/serialport"
)

// ErrConfigNotApplied means staging was explicitly rejected and a subsequent
// authenticated snapshot confirmed no pending transaction. No apply was sent.
// Transport failures or a prior pending transaction never imply this guarantee.
var ErrConfigNotApplied = errors.New("configuration was not applied")

// ErrBusy indicates that a foreground device RPC currently holds the serial operation lock.
var ErrBusy = errors.New("device busy")

// RPCRejection is an authenticated device response with the expected request ID,
// as distinct from a timeout or malformed response with an unknown outcome.
type RPCRejection struct {
	Method  string
	Code    any
	Message string
}

func (e *RPCRejection) Error() string { return fmt.Sprintf("device %v: %s", e.Code, e.Message) }

type secureSession interface {
	Ready() bool
	Call(context.Context, string, []byte) ([]byte, error)
}

type deviceIdentity struct {
	BoardID   string `json:"board_id"`
	Mode      string `json:"mode"`
	SlotsUsed int    `json:"slots_used"`
	MaxSlots  int    `json:"max_slots"`
	BootArmed bool   `json:"boot_armed"`
}

type Manager struct {
	mu                sync.RWMutex
	op                sync.Mutex
	l                 *link.Link
	s                 secureSession
	p                 serialport.Port
	store             credentials.Store
	lastError         string
	port              string
	baud              int
	flow              bool
	boardID           string
	pairingMode       string
	slotsUsed         int
	bootArmed         bool
	claimRequiresBoot bool
	rpcID             atomic.Uint64
	recovery          *time.Timer
	configEpoch       uint64
	linkEpoch         uint64
	targets           map[string]bool
	targetOrder       []string
	newSec            func(string, string) (secureSession, error)
	testRPC           func(context.Context, string, []byte) ([]byte, error)
	testSelfTest      func(context.Context) error
	testReconnect     func(context.Context) error
}

func New(store credentials.Store) *Manager { return &Manager{store: store} }
func (m *Manager) Connect(ctx context.Context, name string, baud int, flow bool) error {
	m.op.Lock()
	defer m.op.Unlock()
	m.disconnect()
	m.mu.Lock()
	m.port = name
	m.baud = baud
	m.flow = flow
	m.lastError = ""
	m.mu.Unlock()
	p, e := serialport.Open(name, baud, flow)
	if e != nil {
		m.fail(e)
		return e
	}
	l := link.New(p, link.Options{})
	if e = l.Handshake(ctx); e != nil {
		l.Close()
		m.fail(e)
		return e
	}
	m.mu.Lock()
	m.l = l
	m.p = p
	m.port = name
	m.baud = baud
	m.flow = flow
	m.lastError = ""
	m.boardID = ""
	m.pairingMode = ""
	m.slotsUsed = 0
	m.bootArmed = false
	m.claimRequiresBoot = false
	m.targets = map[string]bool{}
	m.targetOrder = nil
	m.linkEpoch++
	m.mu.Unlock()
	return nil
}
func (m *Manager) disconnect() {
	m.configEpoch++
	if m.recovery != nil {
		m.recovery.Stop()
		m.recovery = nil
	}
	m.mu.Lock()
	l := m.l
	m.l = nil
	m.s = nil
	m.p = nil
	m.targets = nil
	m.targetOrder = nil
	m.linkEpoch++
	m.mu.Unlock()
	if l != nil {
		_ = l.Close()
	}
}
func (m *Manager) Disconnect()  { m.op.Lock(); defer m.op.Unlock(); m.disconnect() }
func (m *Manager) fail(e error) { m.mu.Lock(); m.lastError = e.Error(); m.mu.Unlock() }

func (m *Manager) rawRPC(ctx context.Context, endpoint string, payload []byte) ([]byte, error) {
	if m.testRPC != nil {
		return m.testRPC(ctx, endpoint, payload)
	}
	m.mu.RLock()
	l := m.l
	m.mu.RUnlock()
	if l == nil {
		return nil, errors.New("device disconnected")
	}
	return l.RPC(ctx, endpoint, payload)
}

func (m *Manager) createSec(username, password string) (secureSession, error) {
	if m.newSec != nil {
		return m.newSec(username, password)
	}
	return security.New(username, password)
}

func (m *Manager) pairWith(ctx context.Context, username, password, storePrefix string) error {
	m.op.Lock()
	defer m.op.Unlock()
	if m.testRPC == nil {
		m.mu.RLock()
		l := m.l
		m.mu.RUnlock()
		if l == nil {
			return errors.New("device disconnected")
		}
	}
	s, e := m.createSec(username, password)
	if e == nil {
		e = m.secHandshake(ctx, s)
	}
	if e != nil {
		m.fail(e)
		m.disconnect()
		return e
	}
	if e = m.store.Set(storePrefix+"username", username); e == nil {
		e = m.store.Set(storePrefix+"password", password)
	}
	if e != nil {
		m.disconnect()
		return e
	}
	m.mu.Lock()
	m.s = s
	m.lastError = ""
	m.claimRequiresBoot = false
	m.targets = map[string]bool{}
	m.targetOrder = nil
	m.linkEpoch++
	m.mu.Unlock()
	if m.testSelfTest != nil {
		e = m.testSelfTest(ctx)
	} else {
		_, e = m.rpc(ctx, "device.self_test", map[string]any{})
	}
	if e != nil {
		m.fail(e)
		m.disconnect()
		return e
	}
	return nil
}

func (m *Manager) secHandshake(ctx context.Context, s secureSession) error {
	hs, ok := s.(interface {
		Handshake(context.Context, security.RPC) error
	})
	if !ok {
		return errors.New("invalid security session")
	}
	if m.testRPC != nil {
		return hs.Handshake(ctx, m.testRPC)
	}
	m.mu.RLock()
	l := m.l
	m.mu.RUnlock()
	if l == nil {
		return errors.New("device disconnected")
	}
	return hs.Handshake(ctx, l.RPC)
}

func (m *Manager) Pair(ctx context.Context, username, password string) error {
	return m.pairWith(ctx, username, password, "device-")
}

func (m *Manager) queryIdentity(ctx context.Context) deviceIdentity {
	raw, err := m.rawRPC(ctx, "device.identity", nil)
	if err != nil {
		return deviceIdentity{}
	}
	var id deviceIdentity
	if json.Unmarshal(raw, &id) != nil {
		return deviceIdentity{}
	}
	m.mu.Lock()
	m.boardID = strings.TrimSpace(id.BoardID)
	m.pairingMode = strings.TrimSpace(id.Mode)
	m.slotsUsed = id.SlotsUsed
	m.bootArmed = id.BootArmed
	m.mu.Unlock()
	return id
}

func (m *Manager) ensureConnected(ctx context.Context, port string, baud int, flow bool) error {
	if m.testReconnect != nil {
		return m.testReconnect(ctx)
	}
	m.mu.RLock()
	hasLink := m.l != nil && m.l.Err() == nil
	m.mu.RUnlock()
	if hasLink || port == "" {
		return nil
	}
	return m.Connect(ctx, port, baud, flow)
}

func (m *Manager) autoClaim(ctx context.Context, boardID string) error {
	username, password, salt, verifier, err := security.GenerateCredentials()
	if err != nil {
		return err
	}
	// Extended sec-claim format: salt(16) + verifier(384) + ulen(1) + username(ulen)
	payload := make([]byte, len(salt)+len(verifier)+1+len(username))
	copy(payload, salt)
	copy(payload[len(salt):], verifier)
	payload[len(salt)+len(verifier)] = byte(len(username))
	copy(payload[len(salt)+len(verifier)+1:], username)

	m.op.Lock()
	_, err = m.rawRPC(ctx, "sec-claim", payload)
	m.op.Unlock()
	if err != nil {
		if strings.Contains(err.Error(), "claim_requires_boot_button") {
			m.mu.Lock()
			m.claimRequiresBoot = true
			m.lastError = "claim_requires_boot_button"
			m.mu.Unlock()
		}
		return err
	}
	prefix := "device-"
	if boardID != "" {
		prefix = "device-auto-" + boardID + "-"
	}
	if err := m.pairWith(ctx, username, password, prefix); err != nil {
		return err
	}
	m.mu.Lock()
	m.boardID = boardID
	m.pairingMode = "tofu"
	if m.slotsUsed == 0 {
		m.slotsUsed = 1
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) applyIdentity(id deviceIdentity) {
	if id.BoardID == "" && id.Mode == "" {
		return
	}
	m.mu.Lock()
	m.boardID = strings.TrimSpace(id.BoardID)
	m.pairingMode = strings.TrimSpace(id.Mode)
	m.slotsUsed = id.SlotsUsed
	m.bootArmed = id.BootArmed
	m.mu.Unlock()
}

func (m *Manager) AutoPair(ctx context.Context) error {
	status := m.Status()
	port, _ := status["port"].(string)
	baud, _ := status["baud"].(int)
	flow, _ := status["flow_control"].(bool)

	id := m.queryIdentity(ctx)
	boardID := strings.TrimSpace(id.BoardID)

	if boardID != "" && id.Mode != "enterprise" {
		prefix := "device-auto-" + boardID + "-"
		u, uErr := m.store.Get(prefix + "username")
		p, pErr := m.store.Get(prefix + "password")
		if uErr == nil && pErr == nil {
			m.op.Lock()
			_, selErr := m.rawRPC(ctx, "sec-select", []byte(u))
			m.op.Unlock()
			if selErr == nil || !strings.Contains(selErr.Error(), "slot_not_found") {
				if err := m.pairWith(ctx, u, p, prefix); err == nil {
					return nil
				}
				if ce := m.ensureConnected(ctx, port, baud, flow); ce != nil {
					return ce
				}
				m.applyIdentity(id)
			}
		}
	}

	u, uErr := m.store.Get("device-username")
	p, pErr := m.store.Get("device-password")
	if uErr == nil && pErr == nil {
		if id.Mode == "tofu" && boardID != "" {
			m.op.Lock()
			_, _ = m.rawRPC(ctx, "sec-select", []byte(u))
			m.op.Unlock()
		}
		// Use read-only pair attempt so enterprise credentials are never overwritten.
		m.op.Lock()
		s, se := m.createSec(u, p)
		if se == nil {
			se = m.secHandshake(ctx, s)
		}
		if se == nil {
			m.mu.Lock()
			m.s = s
			m.lastError = ""
			m.claimRequiresBoot = false
			m.targets = map[string]bool{}
			m.targetOrder = nil
			m.linkEpoch++
			m.mu.Unlock()
			if m.testSelfTest != nil {
				se = m.testSelfTest(ctx)
			} else {
				_, se = m.rpc(ctx, "device.self_test", map[string]any{})
			}
			if se == nil {
				m.op.Unlock()
				return nil
			}
		}
		m.fail(se)
		m.disconnect()
		m.op.Unlock()

		if ce := m.ensureConnected(ctx, port, baud, flow); ce != nil {
			return ce
		}
		m.applyIdentity(id)
	}

	if id.Mode == "enterprise" {
		err := errors.New("Device pairing is locked to pre-provisioned credentials")
		m.fail(err)
		return err
	}
	return m.autoClaim(ctx, boardID)
}

func (m *Manager) Status() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	connected := (m.l != nil && m.l.Err() == nil) || m.testRPC != nil
	paired := connected && m.s != nil && m.s.Ready()
	out := map[string]any{
		"connected":           connected,
		"paired":              paired,
		"port":                m.port,
		"baud":                m.baud,
		"flow_control":        m.flow,
		"last_error":          m.lastError,
		"board_id":            m.boardID,
		"pairing_mode":        m.pairingMode,
		"slots_used":          m.slotsUsed,
		"boot_armed":          m.bootArmed,
		"claim_requires_boot": m.claimRequiresBoot,
	}
	if m.l != nil {
		out["link"] = m.l.Stats()
	}
	return out
}
func (m *Manager) SessionEpoch() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.linkEpoch
}

func normalizeTarget(address string) (string, int, string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", 0, "", err
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 || host == "" {
		return "", 0, "", errors.New("invalid target host or port")
	}
	return host, number, net.JoinHostPort(host, strconv.Itoa(number)), nil
}

// SyncTargets pre-authorizes a set of host:port destinations for the current
// serial session. Older firmware without targets.set falls back to lazy target.set.
func (m *Manager) SyncTargets(ctx context.Context, addresses []string) error {
	seen := make(map[string]bool, len(addresses))
	items := make([]map[string]any, 0, len(addresses))
	keys := make([]string, 0, len(addresses))
	for _, addr := range addresses {
		host, port, key, err := normalizeTarget(addr)
		if err != nil || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, map[string]any{"host": host, "port": port})
		keys = append(keys, key)
		if len(items) >= 32 {
			break
		}
	}
	m.op.Lock()
	defer m.op.Unlock()
	m.mu.RLock()
	l, s := m.l, m.s
	m.mu.RUnlock()
	if s == nil || !s.Ready() {
		return errors.New("device disconnected or unpaired")
	}
	if _, err := m.rpc(ctx, "targets.set", map[string]any{"targets": items}); err != nil {
		var rejection *RPCRejection
		if errors.As(err, &rejection) {
			return nil
		}
		return err
	}
	m.mu.Lock()
	if m.l == l && m.s == s {
		m.targets = make(map[string]bool, len(keys))
		m.targetOrder = make([]string, 0, len(keys))
		for _, k := range keys {
			m.targets[k] = true
			m.targetOrder = append(m.targetOrder, k)
		}
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) recordTargetLocked(key string) {
	if m.targets == nil {
		m.targets = map[string]bool{}
		m.targetOrder = nil
	}
	if m.targets[key] {
		return
	}
	if len(m.targetOrder) >= 32 {
		evicted := m.targetOrder[0]
		m.targetOrder = m.targetOrder[1:]
		delete(m.targets, evicted)
	}
	m.targets[key] = true
	m.targetOrder = append(m.targetOrder, key)
}

func (m *Manager) authorizeTarget(ctx context.Context, host string, number int, key string, force bool) (*link.Link, error) {
	m.op.Lock()
	defer m.op.Unlock()
	m.mu.RLock()
	l, s := m.l, m.s
	cached := !force && m.targets != nil && m.targets[key]
	m.mu.RUnlock()
	if l == nil || s == nil || !s.Ready() {
		return nil, errors.New("device disconnected or unpaired")
	}
	if !cached {
		if force {
			m.mu.Lock()
			if m.targets != nil {
				delete(m.targets, key)
				for idx, existing := range m.targetOrder {
					if existing == key {
						m.targetOrder = append(m.targetOrder[:idx], m.targetOrder[idx+1:]...)
						break
					}
				}
			}
			m.mu.Unlock()
		}
		if _, err := m.rpc(ctx, "target.set", map[string]any{"host": host, "port": number}); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if m.l == l && m.s == s {
			m.recordTargetLocked(key)
		}
		m.mu.Unlock()
	}
	return l, nil
}

func (m *Manager) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, number, key, e := normalizeTarget(address)
	if e != nil {
		return nil, e
	}
	m.mu.RLock()
	l, s := m.l, m.s
	cached := m.targets != nil && m.targets[key]
	m.mu.RUnlock()
	if l == nil || s == nil || !s.Ready() {
		return nil, errors.New("device disconnected or unpaired")
	}
	if !cached {
		l, e = m.authorizeTarget(ctx, host, number, key, false)
		if e != nil {
			return nil, e
		}
	}
	conn, err := l.DialContext(ctx, network, key)
	if err != nil && strings.Contains(err.Error(), "Target not authorized") {
		l, e = m.authorizeTarget(ctx, host, number, key, true)
		if e != nil {
			return nil, e
		}
		return l.DialContext(ctx, network, key)
	}
	return conn, err
}

func (m *Manager) TryRPC(ctx context.Context, timeout time.Duration, method string, params any) (json.RawMessage, error) {
	if !m.op.TryLock() {
		return nil, ErrBusy
	}
	defer m.op.Unlock()
	callCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return m.rpc(callCtx, method, params)
}
func (m *Manager) RPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	m.op.Lock()
	defer m.op.Unlock()
	r, e := m.rpc(ctx, method, params)
	if e == nil && method == "config.confirm" && m.recovery != nil {
		m.configEpoch++
		m.recovery.Stop()
		m.recovery = nil
	}
	if e == nil && (method == "config.rollback" || method == "config.reset") {
		m.configEpoch++
		if m.recovery != nil {
			m.recovery.Stop()
			m.recovery = nil
		}
		time.Sleep(1200 * time.Millisecond)
		e = m.setMode(115200, false)
		if e == nil && method == "config.reset" {
			r, e = m.rpc(ctx, "config.confirm", map[string]any{})
		}
	}
	return r, e
}
func (m *Manager) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	m.mu.RLock()
	s := m.s
	m.mu.RUnlock()
	if s == nil {
		return nil, errors.New("device not paired")
	}
	id := m.rpcID.Add(1)
	b, e := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if e != nil {
		return nil, e
	}
	switch {
	case strings.HasPrefix(method, "ota."):
		ctx = link.WithRPCChannel(ctx, link.ChannelOTA)
	case method == "logs.get":
		ctx = link.WithRPCChannel(ctx, link.ChannelLogs)
	case strings.HasPrefix(method, "state.") || method == "tasks.get":
		ctx = link.WithRPCChannel(ctx, link.ChannelTelemetry)
	}
	b, e = s.Call(ctx, "rpc", b)
	if e != nil {
		m.fail(e)
		m.disconnect()
		return nil, e
	}
	var r struct {
		ID     uint64          `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if e = json.Unmarshal(b, &r); e != nil {
		return nil, e
	}
	if r.ID != id {
		return nil, errors.New("device RPC response id mismatch")
	}
	if r.Error != nil {
		return nil, &RPCRejection{Method: method, Code: r.Error.Code, Message: r.Error.Message}
	}
	if r.Result == nil {
		r.Result = json.RawMessage("null")
	}
	return r.Result, nil
}

func parseConfigBaud(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return int(parsed), true
		}
	}
	return 0, false
}

// Config changes own the RPC lock, so telemetry cannot interrupt UART migration.
func (m *Manager) StageApply(ctx context.Context, values map[string]any) (json.RawMessage, error) {
	m.op.Lock()
	defer m.op.Unlock()
	if _, e := m.rpc(ctx, "config.stage", map[string]any{"values": values}); e != nil {
		var rejection *RPCRejection
		if errors.As(e, &rejection) {
			// A restarted host can meet a transaction applied by its predecessor.
			// A stage rejection alone therefore cannot safely resume API traffic.
			if snapshot, queryErr := m.rpc(ctx, "config.get", map[string]any{}); queryErr == nil {
				var state struct {
					Pending *bool `json:"pending"`
				}
				if json.Unmarshal(snapshot, &state) == nil && state.Pending != nil && !*state.Pending {
					return nil, fmt.Errorf("%w: %w", ErrConfigNotApplied, e)
				}
			}
		}
		return nil, e
	}
	result, e := m.rpc(ctx, "config.apply", map[string]any{})
	if e != nil {
		return nil, e
	}
	if m.recovery != nil {
		m.recovery.Stop()
	}
	m.configEpoch++
	epoch := m.configEpoch
	m.recovery = time.AfterFunc(32*time.Second, func() {
		m.op.Lock()
		defer m.op.Unlock()
		if epoch != m.configEpoch {
			return
		}
		_ = m.setMode(115200, false)
		m.recovery = nil
	})
	m.mu.RLock()
	baud, flow, p := m.baud, m.flow, m.p
	m.mu.RUnlock()
	changed := false
	if b, ok := parseConfigBaud(values["uart.baud"]); ok {
		baud = b
		changed = true
	}
	if b, ok := values["uart.flow_control"].(bool); ok {
		flow = b
		changed = true
	}
	if changed {
		// Once config.apply succeeded on the device, firmware is committed to
		// migrating UART mode after ~1s. Never abort host SetMode on caller ctx.Done().
		time.Sleep(1200 * time.Millisecond)
		if p == nil {
			return nil, errors.New("serial disconnected during mode change")
		}
		if e = p.SetMode(baud, flow); e != nil {
			m.fail(e)
			return nil, e
		}
		m.mu.Lock()
		m.baud = baud
		m.flow = flow
		m.mu.Unlock()
	}
	return result, nil
}

func (m *Manager) setMode(baud int, flow bool) error {
	m.mu.RLock()
	p := m.p
	m.mu.RUnlock()
	if p == nil {
		return errors.New("serial disconnected")
	}
	if e := p.SetMode(baud, flow); e != nil {
		return e
	}
	m.mu.Lock()
	m.baud = baud
	m.flow = flow
	m.mu.Unlock()
	return nil
}
