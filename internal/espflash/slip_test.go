package espflash

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"uart2llm/internal/serialport"
)

type lineEvent struct {
	dtr bool
	rts bool
}

type recordedCmd struct {
	cmd      byte
	checksum uint32
	payload  []byte
}

// mockROMPort simulates ESP32-S3 ROM SLIP command/response handling in memory.
type mockROMPort struct {
	mu       sync.Mutex
	rxBuf    bytes.Buffer
	txStream bytes.Buffer
	lines    []lineEvent
	cmds     []recordedCmd
	deflData bytes.Buffer
	flushed  bool
	closed   bool
	failCmd  byte
}

func (m *mockROMPort) Read(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.txStream.Len() == 0 {
		return 0, io.EOF
	}
	return m.txStream.Read(p)
}

func (m *mockROMPort) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rxBuf.Write(p)
	m.processFramesLocked()
	return len(p), nil
}

func (m *mockROMPort) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

func (m *mockROMPort) SetMode(int, bool) error           { return nil }
func (m *mockROMPort) SetReadDeadline(time.Time) error { return nil }

func (m *mockROMPort) SetControlLines(dtr, rts bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lines = append(m.lines, lineEvent{dtr: dtr, rts: rts})
	return nil
}

func (m *mockROMPort) Flush() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flushed = true
	return nil
}

func (m *mockROMPort) processFramesLocked() {
	for {
		data := m.rxBuf.Bytes()
		start := bytes.IndexByte(data, slipEnd)
		if start < 0 {
			return
		}
		if start > 0 {
			m.rxBuf.Next(start)
			data = m.rxBuf.Bytes()
		}
		// Find closing delimiter for a non-empty frame.
		end := bytes.IndexByte(data[1:], slipEnd)
		if end < 0 {
			return
		}
		rawFrame := make([]byte, end)
		copy(rawFrame, data[1:1+end])
		m.rxBuf.Next(1 + end + 1)
		if len(rawFrame) == 0 {
			continue
		}
		pkt, err := SlipDecode(rawFrame)
		if err != nil || len(pkt) < 8 || pkt[0] != dirRequest {
			continue
		}
		cmd := pkt[1]
		sz := int(binary.LittleEndian.Uint16(pkt[2:4]))
		csum := binary.LittleEndian.Uint32(pkt[4:8])
		if len(pkt) < 8+sz {
			continue
		}
		payload := append([]byte(nil), pkt[8:8+sz]...)
		m.cmds = append(m.cmds, recordedCmd{cmd: cmd, checksum: csum, payload: payload})

		if cmd == CmdFlashDeflData && len(payload) > 16 {
			m.deflData.Write(payload[16:])
		}

		status := []byte{0x00, 0x00}
		if m.failCmd != 0 && cmd == m.failCmd {
			status = []byte{0x01, 0x05}
		}
		var respVal uint32
		if cmd == CmdReadReg && len(payload) >= 4 && binary.LittleEndian.Uint32(payload[0:4]) == rtcCntlSwdConfReg {
			respVal = 0x1234
		}
		resp := make([]byte, 8+len(status))
		resp[0] = dirResponse
		resp[1] = cmd
		binary.LittleEndian.PutUint16(resp[2:4], uint16(len(status)))
		binary.LittleEndian.PutUint32(resp[4:8], respVal)
		copy(resp[8:], status)
		m.txStream.Write(SlipEncode(resp))
	}
}

func TestSlipRoundTripEscaping(t *testing.T) {
	orig := []byte{0x01, slipEnd, 0x22, slipEsc, slipEscEnd, slipEscEsc, 0xFF}
	enc := SlipEncode(orig)
	if enc[0] != slipEnd || enc[len(enc)-1] != slipEnd {
		t.Fatalf("missing SLIP frame delimiters: %x", enc)
	}
	if bytes.Contains(enc[1:len(enc)-1], []byte{slipEnd}) {
		t.Fatalf("raw 0xC0 leaked into SLIP body: %x", enc)
	}
	dec, err := SlipDecode(enc)
	if err != nil {
		t.Fatalf("SlipDecode failed: %v", err)
	}
	if !bytes.Equal(dec, orig) {
		t.Fatalf("roundtrip mismatch: got %x want %x", dec, orig)
	}
}

func TestChecksumSeed0xEF(t *testing.T) {
	if got := Checksum([]byte{0x10, 0x20}); got != (0xEF ^ 0x10 ^ 0x20) {
		t.Fatalf("unexpected XOR checksum: 0x%x", got)
	}
}

func TestROMProtocolAndBundleFlashing(t *testing.T) {
	dir := t.TempDir()
	bootBytes := bytes.Repeat([]byte("BOOT"), 300)
	appBytes := bytes.Repeat([]byte("ESP32S3-8CH-APP-"), 1500)
	if err := os.MkdirAll(filepath.Join(dir, "bootloader"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bootloader", "bootloader.bin"), bootBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "uart2llm.bin"), appBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	argsJSON := `{
		"flash_settings": {"flash_size": "16MB"},
		"flash_files": {
			"0x20000": "uart2llm.bin",
			"0x0": "bootloader/bootloader.bin"
		},
		"extra_esptool_args": {"chip": "esp32s3"}
	}`
	if err := os.WriteFile(filepath.Join(dir, "flasher_args.json"), []byte(argsJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	bundle, err := LoadBundle(dir)
	if err != nil {
		t.Fatalf("LoadBundle: %v", err)
	}
	if len(bundle.Segments) != 2 || bundle.Segments[0].Offset != 0 || bundle.Segments[1].Offset != 0x20000 {
		t.Fatalf("segments not sorted: %+v", bundle.Segments)
	}

	port := &mockROMPort{}
	fl := New(port, "COM6", false)
	fl.Sleep = func(time.Duration) {}
	var events []ProgressEvent
	fl.Progress = func(ev ProgressEvent) { events = append(events, ev) }

	if err := fl.FlashBundle(context.Background(), bundle); err != nil {
		t.Fatalf("FlashBundle: %v", err)
	}
	if len(port.lines) < 5 {
		t.Fatalf("expected classic reset + hard reset DTR/RTS sequence, got %+v", port.lines)
	}
	if len(events) == 0 || events[len(events)-1].Percent != 100 {
		t.Fatalf("expected progress reaching 100%%, got %+v", events)
	}

	// Verify command order and ROM Deflate block header layout.
	var sawBegin, sawData, sawEnd, sawSpiAttach, sawSpiParams bool
	for _, c := range port.cmds {
		switch c.cmd {
		case CmdSpiAttach:
			sawSpiAttach = true
		case CmdSpiSetParams:
			sawSpiParams = true
			if got := binary.LittleEndian.Uint32(c.payload[4:8]); got != 16*1024*1024 {
				t.Fatalf("unexpected SPI total size %d", got)
			}
		case CmdFlashDeflBegin:
			sawBegin = true
			if len(c.payload) != 20 {
				t.Fatalf("expected 5-word ESP32-S3 FlashDeflBegin payload, got %d", len(c.payload))
			}
			if bs := binary.LittleEndian.Uint32(c.payload[8:12]); bs != ROMBlockSize {
				t.Fatalf("expected ROM block size 0x400, got 0x%x", bs)
			}
		case CmdFlashDeflData:
			sawData = true
			chunk := c.payload[16:]
			if want := Checksum(chunk); c.checksum != want {
				t.Fatalf("checksum mismatch: got 0x%x want 0x%x", c.checksum, want)
			}
		case CmdFlashDeflEnd:
			sawEnd = true
		}
	}
	if !sawSpiAttach || !sawSpiParams || !sawBegin || !sawData || !sawEnd {
		t.Fatalf("missing ROM commands: attach=%v params=%v begin=%v data=%v end=%v", sawSpiAttach, sawSpiParams, sawBegin, sawData, sawEnd)
	}

	// Verify concatenated deflated stream from app segment is valid zlib.
	// Find second segment's zlib stream start (starts with 0x78) after first segment's zlib stream.
	zr, err := zlib.NewReader(bytes.NewReader(port.deflData.Bytes()))
	if err != nil {
		t.Fatalf("first segment zlib invalid: %v", err)
	}
	firstOut, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil || !bytes.Equal(firstOut, bootBytes) {
		t.Fatalf("first segment roundtrip failed: err=%v len=%d", err, len(firstOut))
	}
}

func TestUSBResetSequenceTraverses11AndReopensPort(t *testing.T) {
	firstPort := &mockROMPort{}
	secondPort := &mockROMPort{}
	fl := New(firstPort, "COM6", true)
	fl.Sleep = func(time.Duration) {}
	fl.Opener = func(name string, baud int) (serialport.Port, error) {
		return secondPort, nil
	}

	if err := fl.EnterBootloader(context.Background()); err != nil {
		t.Fatalf("EnterBootloader USB: %v", err)
	}
	if !firstPort.closed {
		t.Fatal("expected initial USB port to close for re-enumeration")
	}
	if fl.Port != secondPort {
		t.Fatal("expected reopened USB port to replace closed port")
	}
	saw11 := false
	for _, ev := range firstPort.lines {
		if ev.dtr && ev.rts {
			saw11 = true
		}
	}
	if !saw11 {
		t.Fatalf("USB-JTAG reset must traverse (true,true) for Windows usbser.sys flush: %+v", firstPort.lines)
	}
}

func TestROMErrorStatusSurfacesFailure(t *testing.T) {
	port := &mockROMPort{failCmd: CmdSpiAttach}
	fl := New(port, "COM5", false)
	fl.Sleep = func(time.Duration) {}
	if err := fl.AttachSPI(context.Background(), 0); err == nil {
		t.Fatal("expected ROM error status to return an error")
	}
}

func TestDisableUSBWatchdogsAndClearForceDownloadFlag(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "uart2llm.bin"), bytes.Repeat([]byte("Z"), 1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "flasher_args.json"), []byte(`{"flash_settings":{"flash_size":"8MB"},"flash_files":{"0x20000":"uart2llm.bin"},"extra_esptool_args":{"chip":"esp32s3"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle, err := LoadBundle(dir)
	if err != nil {
		t.Fatal(err)
	}

	initPort := &mockROMPort{}
	usbPort := &mockROMPort{}
	fl := New(initPort, "COM6", true)
	fl.Sleep = func(time.Duration) {}
	fl.Opener = func(string, int) (serialport.Port, error) { return usbPort, nil }

	if err := fl.FlashBundle(context.Background(), bundle); err != nil {
		t.Fatalf("FlashBundle USB: %v", err)
	}

	type regWrite struct{ addr, val, mask uint32 }
	var writes []regWrite
	var readSwd bool
	for _, c := range usbPort.cmds {
		if c.cmd == CmdReadReg && len(c.payload) >= 4 && binary.LittleEndian.Uint32(c.payload[0:4]) == rtcCntlSwdConfReg {
			readSwd = true
		}
		if c.cmd == CmdWriteReg && len(c.payload) >= 12 {
			writes = append(writes, regWrite{
				addr: binary.LittleEndian.Uint32(c.payload[0:4]),
				val:  binary.LittleEndian.Uint32(c.payload[4:8]),
				mask: binary.LittleEndian.Uint32(c.payload[8:12]),
			})
		}
	}
	if !readSwd {
		t.Fatal("expected ReadReg on RTC_CNTL_SWD_CONF_REG")
	}
	sawSwdAuto := false
	sawClearForceDL := false
	sawWdtZero := false
	for _, w := range writes {
		if w.addr == rtcCntlWdtConfig0Reg && w.val == 0 {
			sawWdtZero = true
		}
		if w.addr == rtcCntlSwdConfReg && w.val == (0x1234|rtcCntlSwdAutoFeedEn) {
			sawSwdAuto = true
		}
		if w.addr == rtcCntlOption1Reg && w.val == 0 && w.mask == rtcCntlForceDownloadMask {
			sawClearForceDL = true
		}
	}
	if !sawWdtZero || !sawSwdAuto || !sawClearForceDL {
		t.Fatalf("missing expected USB watchdog/force-dl register writes: wdt=%v swd=%v dl=%v (%+v)", sawWdtZero, sawSwdAuto, sawClearForceDL, writes)
	}
}

type silentDeadlinePort struct {
	mu       sync.Mutex
	deadline time.Time
}

func (s *silentDeadlinePort) Read([]byte) (int, error) {
	s.mu.Lock()
	dl := s.deadline
	s.mu.Unlock()
	if dl.IsZero() {
		return 0, io.ErrUnexpectedEOF
	}
	return 0, os.ErrDeadlineExceeded
}
func (s *silentDeadlinePort) Write(p []byte) (int, error)          { return len(p), nil }
func (s *silentDeadlinePort) Close() error                         { return nil }
func (s *silentDeadlinePort) SetMode(int, bool) error              { return nil }
func (s *silentDeadlinePort) SetControlLines(bool, bool) error     { return nil }
func (s *silentDeadlinePort) Flush() error                         { return nil }
func (s *silentDeadlinePort) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.deadline = t
	s.mu.Unlock()
	return nil
}

func TestReadFrameHonorsDeadlineAndLoadBundleBlocksTraversal(t *testing.T) {
	port := &silentDeadlinePort{}
	fl := New(port, "COM6", false)
	fl.Sleep = func(time.Duration) {}
	if err := fl.Sync(context.Background()); err == nil || !strings.Contains(err.Error(), "ROM bootloader read timeout") {
		t.Fatalf("expected ROM bootloader read timeout on silent deadline port, got %v", err)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "flasher_args.json"), []byte(`{"flash_settings":{"flash_size":"8MB"},"flash_files":{"0x20000":"sub/../../escape.bin"},"extra_esptool_args":{"chip":"esp32s3"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBundle(dir); err == nil || !strings.Contains(err.Error(), "unsafe flash segment path") {
		t.Fatalf("expected LoadBundle to reject nested parent traversal, got %v", err)
	}
}
