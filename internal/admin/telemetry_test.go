package admin

import (
	"testing"
	"time"
)

func TestNormalizeTelemetryDoesNotInventMissingValues(t *testing.T) {
	state := map[string]any{"memory": map[string]any{"internal_free": float64(12)}}
	now := time.Now().UTC()
	normalizeTelemetry(state, now)
	tel := state["telemetry"].(map[string]any)
	if tel["internal_free"].(map[string]any)["valid"] != true {
		t.Fatal("reported memory marked invalid")
	}
	missing := tel["cpu_load_percent"].(map[string]any)
	if missing["valid"] != false || missing["value"] != nil || missing["unavailable_reason"] == "" {
		t.Fatalf("missing telemetry fabricated: %#v", missing)
	}
}

func TestNormalizeTelemetryPreservesDeviceSampleAndInvalidity(t *testing.T) {
	now := time.Date(2026, 9, 21, 12, 0, 10, 0, time.UTC)
	state := map[string]any{
		"sample_time_ms": float64(12_000),
		"telemetry": map[string]any{
			"sampled_at_ms": float64(10_000), "source": "esp-idf",
			"cpu":         map[string]any{"average_percent": nil, "per_core_percent": []any{nil, nil}, "valid": false, "reason": "warming_up"},
			"memory":      map[string]any{"internal_total_bytes": float64(100), "internal_free_bytes": float64(40), "psram_total_bytes": nil, "psram_free_bytes": nil, "valid": false, "reason": "psram_unavailable"},
			"temperature": map[string]any{"celsius": nil, "valid": false, "reason": "sensor_read_failed"},
		},
	}
	normalizeTelemetry(state, now)
	tel := state["telemetry"].(map[string]any)
	if tel["cpu_load_percent"].(map[string]any)["valid"] != false || tel["cpu_load_percent"].(map[string]any)["value"] != nil {
		t.Fatalf("invalid CPU sample was accepted: %#v", tel["cpu_load_percent"])
	}
	entry := tel["internal_free"].(map[string]any)
	if entry["valid"] != false || entry["value"] != nil {
		t.Fatalf("invalid memory aggregate was accepted: %#v", entry)
	}
	if _, ok := entry["source_uptime_ms"]; !ok {
		t.Fatal("source uptime was not preserved")
	}
	if state["hardware_telemetry"] == nil {
		t.Fatal("raw hardware telemetry was discarded")
	}
	expected := now.Add(-2 * time.Second)
	if got := entry["sampled_at"].(time.Time); !got.Equal(expected) {
		t.Fatalf("sample timestamp = %v, want %v", got, expected)
	}
}

func TestNormalizeTelemetryRejectsNegativeSampleTime(t *testing.T) {
	state := map[string]any{
		"sample_time_ms": float64(0),
		"telemetry": map[string]any{
			"sampled_at_ms": float64(-1),
			"cpu":           map[string]any{"average_percent": float64(10), "per_core_percent": []any{float64(10)}, "valid": true},
			"memory":        map[string]any{"internal_total_bytes": float64(10), "internal_free_bytes": float64(5), "psram_total_bytes": float64(10), "psram_free_bytes": float64(5), "valid": true},
			"temperature":   map[string]any{"celsius": float64(20), "valid": true},
		},
	}
	normalizeTelemetry(state, time.Now().UTC())
	tel := state["telemetry"].(map[string]any)
	if tel["cpu_load_percent"].(map[string]any)["valid"] != false {
		t.Fatal("negative device sample timestamp accepted")
	}
}

func TestPreserveTelemetrySampleTimeRequiresSessionAndSourceUptime(t *testing.T) {
	old := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	previous := map[string]any{"session": "s1", "telemetry": map[string]any{"cpu_load_percent": map[string]any{"sampled_at": old, "source_uptime_ms": float64(100)}}}
	current := map[string]any{"session": "s1", "telemetry": map[string]any{"cpu_load_percent": map[string]any{"sampled_at": old.Add(time.Second), "source_uptime_ms": float64(100)}}}
	preserveTelemetrySampleTime(previous, current)
	if got := current["telemetry"].(map[string]any)["cpu_load_percent"].(map[string]any)["sampled_at"].(time.Time); !got.Equal(old) {
		t.Fatalf("same sample timestamp moved: %v", got)
	}
	newSample := map[string]any{"session": "s1", "telemetry": map[string]any{"cpu_load_percent": map[string]any{"sampled_at": old.Add(2 * time.Second), "source_uptime_ms": float64(101)}}}
	preserveTelemetrySampleTime(previous, newSample)
	if got := newSample["telemetry"].(map[string]any)["cpu_load_percent"].(map[string]any)["sampled_at"].(time.Time); !got.Equal(old.Add(2 * time.Second)) {
		t.Fatalf("new sample timestamp was inherited: %v", got)
	}
	missing := map[string]any{"session": "s1", "telemetry": map[string]any{"cpu_load_percent": map[string]any{"sampled_at": old.Add(3 * time.Second)}}}
	preserveTelemetrySampleTime(previous, missing)
	if got := missing["telemetry"].(map[string]any)["cpu_load_percent"].(map[string]any)["sampled_at"].(time.Time); !got.Equal(old.Add(3 * time.Second)) {
		t.Fatalf("missing source uptime was inherited: %v", got)
	}
	newSession := map[string]any{"session": "s2", "telemetry": map[string]any{"cpu_load_percent": map[string]any{"sampled_at": old.Add(4 * time.Second), "source_uptime_ms": float64(100)}}}
	preserveTelemetrySampleTime(previous, newSession)
	if got := newSession["telemetry"].(map[string]any)["cpu_load_percent"].(map[string]any)["sampled_at"].(time.Time); !got.Equal(old.Add(4 * time.Second)) {
		t.Fatalf("new session timestamp was inherited: %v", got)
	}
}
