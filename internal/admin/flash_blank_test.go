package admin

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"uart2llm/internal/espflash"
	"uart2llm/internal/serialport"
)

type fakeROMSerial struct {
	mu    sync.Mutex
	rxBuf bytes.Buffer
	txBuf bytes.Buffer
}

func (f *fakeROMSerial) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.txBuf.Len() == 0 {
		return 0, io.EOF
	}
	return f.txBuf.Read(p)
}

func (f *fakeROMSerial) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rxBuf.Write(p)
	for {
		data := f.rxBuf.Bytes()
		s := bytes.IndexByte(data, 0xC0)
		if s < 0 {
			break
		}
		if s > 0 {
			f.rxBuf.Next(s)
			data = f.rxBuf.Bytes()
		}
		e := bytes.IndexByte(data[1:], 0xC0)
		if e < 0 {
			break
		}
		raw := make([]byte, e)
		copy(raw, data[1:1+e])
		f.rxBuf.Next(1 + e + 1)
		pkt, err := espflash.SlipDecode(raw)
		if err != nil || len(pkt) < 2 {
			continue
		}
		resp := make([]byte, 10)
		resp[0] = 0x01
		resp[1] = pkt[1]
		binary.LittleEndian.PutUint16(resp[2:4], 2)
		f.txBuf.Write(espflash.SlipEncode(resp))
	}
	return len(p), nil
}

func (f *fakeROMSerial) Close() error                       { return nil }
func (f *fakeROMSerial) SetMode(int, bool) error            { return nil }
func (f *fakeROMSerial) SetControlLines(bool, bool) error   { return nil }
func (f *fakeROMSerial) SetReadDeadline(time.Time) error    { return nil }
func (f *fakeROMSerial) Flush() error                       { return nil }

func TestFlashBlankPresetsAndStreaming(t *testing.T) {
	s := testAdmin(t)

	usbDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(usbDir, "uart2llm.bin"), bytes.Repeat([]byte("A"), 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(usbDir, "flasher_args.json"), []byte(`{"flash_settings":{"flash_size":"16MB"},"flash_files":{"0x20000":"uart2llm.bin"},"extra_esptool_args":{"chip":"esp32s3"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s.FirmwarePresetDirs = map[string][]string{
		"usb":  {usbDir},
		"uart": {filepath.Join(t.TempDir(), "missing")},
	}
	s.FlashPortOpener = func(name string, baud int) (serialport.Port, error) {
		return &fakeROMSerial{}, nil
	}

	w := callAdmin(s, "GET", "/flash-blank/presets", "", "admin-secret", "http://localhost:8766")
	if w.Code != http.StatusOK {
		t.Fatalf("presets status=%d body=%s", w.Code, w.Body.String())
	}
	var pres struct {
		Presets []flashPresetInfo `json:"presets"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pres); err != nil {
		t.Fatal(err)
	}
	if len(pres.Presets) != 2 || !pres.Presets[0].Available || pres.Presets[1].Available {
		t.Fatalf("unexpected presets response: %+v", pres.Presets)
	}

	wBad := callAdmin(s, "POST", "/flash-blank", `{"port":"COM6","preset":"bad"}`, "admin-secret", "http://localhost:8766")
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad preset, got %d", wBad.Code)
	}

	wFlash := callAdmin(s, "POST", "/flash-blank", `{"port":"COM6","preset":"usb","auto_connect":true}`, "admin-secret", "http://localhost:8766")
	if wFlash.Code != http.StatusOK {
		t.Fatalf("flash-blank status=%d body=%s", wFlash.Code, wFlash.Body.String())
	}
	lines := strings.Split(strings.TrimSpace(wFlash.Body.String()), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected multiple NDJSON progress events, got: %s", wFlash.Body.String())
	}
	var last map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatalf("invalid trailing NDJSON line: %v", err)
	}
	if last["stage"] != "done" || last["percent"] != float64(100) || last["connected"] != true {
		t.Fatalf("unexpected final event: %+v", last)
	}
}

func TestFlashBlankEmbeddedUniversalDefault(t *testing.T) {
	s := testAdmin(t)
	s.FlashPortOpener = func(name string, baud int) (serialport.Port, error) {
		return &fakeROMSerial{}, nil
	}

	w := callAdmin(s, "GET", "/flash-blank/presets", "", "admin-secret", "http://localhost:8766")
	if w.Code != http.StatusOK {
		t.Fatalf("presets status=%d body=%s", w.Code, w.Body.String())
	}
	var pres struct {
		Presets []flashPresetInfo `json:"presets"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pres); err != nil {
		t.Fatal(err)
	}
	if len(pres.Presets) != 1 || pres.Presets[0].ID != "universal" || !pres.Presets[0].Available || !pres.Presets[0].Builtin {
		t.Fatalf("unexpected embedded presets response: %+v", pres.Presets)
	}
}
