package device

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"uart2llm/internal/credentials"
	"uart2llm/internal/security"
)

type fakeTOFUsec struct {
	user string
	ok   bool
}

func (f *fakeTOFUsec) Ready() bool { return f.ok }
func (f *fakeTOFUsec) Call(context.Context, string, []byte) ([]byte, error) {
	return nil, nil
}
var _ interface {
	Handshake(context.Context, security.RPC) error
} = (*security.Client)(nil)

func (f *fakeTOFUsec) Handshake(ctx context.Context, rpc security.RPC) error {
	if f.user == "enterprise-admin" {
		return errors.New("enterprise mismatch on other board")
	}
	f.ok = true
	return nil
}

func TestPerBoardAutoPairPreservesEnterpriseAndHandlesBootLock(t *testing.T) {
	store := &credentials.Memory{}
	if err := store.Set("device-username", "enterprise-admin"); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("device-password", "enterprise-pass"); err != nil {
		t.Fatal(err)
	}

	var calls []string
	var claimedUser string
	bootArmed := false
	currentBoard := "aabbccddeeff"
	mode := "unclaimed"
	slotsUsed := 0

	m := New(store)
	m.newSec = func(u, p string) (secureSession, error) { return &fakeTOFUsec{user: u}, nil }
	m.testSelfTest = func(context.Context) error { return nil }
	m.testReconnect = func(context.Context) error { return nil }
	m.testRPC = func(ctx context.Context, ep string, payload []byte) ([]byte, error) {
		calls = append(calls, ep)
		switch ep {
		case "device.identity":
			return json.Marshal(deviceIdentity{
				BoardID:   currentBoard,
				Mode:      mode,
				SlotsUsed: slotsUsed,
				MaxSlots:  4,
				BootArmed: bootArmed,
			})
		case "sec-select":
			if string(payload) != claimedUser {
				return nil, errors.New("slot_not_found")
			}
			return []byte("selected"), nil
		case "sec-claim":
			if slotsUsed > 0 && !bootArmed {
				return nil, errors.New("claim_requires_boot_button")
			}
			if len(payload) <= 401 {
				return nil, errors.New("expected extended username payload")
			}
			ulen := int(payload[400])
			claimedUser = string(payload[401 : 401+ulen])
			mode = "tofu"
			slotsUsed = 1
			return []byte("claimed"), nil
		default:
			return nil, nil
		}
	}

	// 1. Initial claim on unclaimed board A: saves per-board creds WITHOUT overwriting enterprise creds.
	if err := m.AutoPair(context.Background()); err != nil {
		t.Fatalf("AutoPair board A: %v", err)
	}
	if entUser, _ := store.Get("device-username"); entUser != "enterprise-admin" {
		t.Fatalf("enterprise username overwritten: got %q", entUser)
	}
	autoUser, err := store.Get("device-auto-aabbccddeeff-username")
	if err != nil || autoUser == "" || autoUser != claimedUser {
		t.Fatalf("missing per-board credential: %q err=%v", autoUser, err)
	}

	// 2. Subsequent AutoPair on board A selects slot and succeeds without calling sec-claim.
	calls = nil
	if err := m.AutoPair(context.Background()); err != nil {
		t.Fatalf("second AutoPair board A: %v", err)
	}
	for _, ep := range calls {
		if ep == "sec-claim" {
			t.Fatalf("did not expect sec-claim when per-board credential exists: %v", calls)
		}
	}

	// 3. Board B with slotsUsed > 0 and boot not armed surfaces claim_requires_boot.
	currentBoard = "112233445566"
	mode = "tofu"
	slotsUsed = 1
	bootArmed = false
	err = m.AutoPair(context.Background())
	if err == nil || !strings.Contains(err.Error(), "claim_requires_boot_button") {
		t.Fatalf("expected claim_requires_boot_button, got %v", err)
	}
	if st := m.Status(); st["claim_requires_boot"] != true {
		t.Fatalf("expected claim_requires_boot=true in status, got %+v", st)
	}

	// 4. Arm BOOT button and retry -> succeeds and isolates board B credentials.
	bootArmed = true
	if err := m.AutoPair(context.Background()); err != nil {
		t.Fatalf("AutoPair board B after BOOT arming: %v", err)
	}
	if st := m.Status(); st["claim_requires_boot"] != false || st["paired"] != true {
		t.Fatalf("expected paired=true and claim_requires_boot=false, got %+v", st)
	}
	if bUser, err := store.Get("device-auto-112233445566-username"); err != nil || bUser == autoUser {
		t.Fatalf("expected distinct credential for board B, got %q err=%v", bUser, err)
	}
}
