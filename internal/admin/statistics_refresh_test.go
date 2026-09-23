package admin

import (
	"testing"
	"time"

	"uart2llm/internal/gateway"
)

func TestLiveSnapshotKeepsDeviceTimestampAndRefreshesLLMSample(t *testing.T) {
	deviceSample := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	s := &Server{Gateway: &gateway.Gateway{}, snapshot: map[string]any{"sampled_at": deviceSample, "device": map[string]any{"sampled_at": deviceSample}}}
	first := s.liveSnapshot()
	time.Sleep(time.Millisecond)
	second := s.liveSnapshot()
	if got := second["sampled_at"]; got != deviceSample {
		t.Fatalf("device sample changed: %v", got)
	}
	if !second["llm_sampled_at"].(time.Time).After(first["llm_sampled_at"].(time.Time)) {
		t.Fatalf("llm sample did not advance: first=%v second=%v", first["llm_sampled_at"], second["llm_sampled_at"])
	}
}
