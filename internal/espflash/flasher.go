package espflash

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"uart2llm/internal/serialport"
)

const (
	slipEnd    byte = 0xC0
	slipEsc    byte = 0xDB
	slipEscEnd byte = 0xDC
	slipEscEsc byte = 0xDD

	dirRequest  byte = 0x00
	dirResponse byte = 0x01

	// ESP32-S3 ROM bootloader opcodes (verified against esptool 5.4.0).
	CmdSync           byte = 0x08
	CmdWriteReg       byte = 0x09
	CmdReadReg        byte = 0x0A
	CmdSpiSetParams   byte = 0x0B
	CmdSpiAttach      byte = 0x0D
	CmdFlashDeflBegin byte = 0x10
	CmdFlashDeflData  byte = 0x11
	CmdFlashDeflEnd   byte = 0x12

	// ESP32-S3 RTC watchdog & download control registers.
	rtcCntlWdtConfig0Reg     uint32 = 0x60008098
	rtcCntlWdtWprotectReg    uint32 = 0x600080B0
	rtcCntlWdtWkey           uint32 = 0x50D83AA1
	rtcCntlSwdConfReg        uint32 = 0x600080B4
	rtcCntlSwdAutoFeedEn     uint32 = 1 << 31
	rtcCntlSwdWprotectReg    uint32 = 0x600080B8
	rtcCntlSwdWkey           uint32 = 0x8F1D312A
	rtcCntlOption1Reg        uint32 = 0x6000812C
	rtcCntlForceDownloadMask uint32 = 0x1

	// ROM without stub requires 0x400 (1024-byte) compressed flash blocks.
	ROMBlockSize = 0x400
	checksumSeed = 0xEF
)

// ProgressEvent reports live flashing progress to GUI callers.
type ProgressEvent struct {
	Stage      string `json:"stage"`
	File       string `json:"file,omitempty"`
	Written    int    `json:"written"`
	Total      int    `json:"total"`
	Percent    int    `json:"percent"`
	Detail     string `json:"detail,omitempty"`
}

// Segment describes one flash offset + binary image to write.
type Segment struct {
	Offset uint32
	Name   string
	Data   []byte
}

// Bundle is a parsed ESP-IDF flasher_args.json firmware bundle.
type Bundle struct {
	Dir       string
	Chip      string
	FlashSize uint32
	Segments  []Segment
}

// PortOpener opens a serial port by name (injected for tests or USB re-enumeration).
type PortOpener func(portName string, baud int) (serialport.Port, error)

// Flasher implements the ESP32-S3 ROM SLIP bootloader protocol in pure Go.
type Flasher struct {
	Port              serialport.Port
	PortName          string
	IsUSB             bool
	AutoFallbackReset bool
	Opener            PortOpener
	Progress          func(ProgressEvent)

	// Sleep can be overridden in unit tests to skip reset settle delays.
	Sleep func(time.Duration)
}

// New returns a Flasher bound to an already-open serialport.Port.
func New(port serialport.Port, portName string, isUSB bool) *Flasher {
	return &Flasher{
		Port:     port,
		PortName: portName,
		IsUSB:    isUSB,
		Opener: func(name string, baud int) (serialport.Port, error) {
			return serialport.Open(name, baud, false)
		},
		Sleep: time.Sleep,
	}
}

func (f *Flasher) sleep(d time.Duration) {
	if f.Sleep != nil {
		f.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (f *Flasher) emit(ev ProgressEvent) {
	if f.Progress != nil {
		f.Progress(ev)
	}
}

// SlipEncode frames payload between 0xC0 delimiters, escaping 0xC0 and 0xDB.
func SlipEncode(payload []byte) []byte {
	out := make([]byte, 0, len(payload)+8)
	out = append(out, slipEnd)
	for _, b := range payload {
		switch b {
		case slipEnd:
			out = append(out, slipEsc, slipEscEnd)
		case slipEsc:
			out = append(out, slipEsc, slipEscEsc)
		default:
			out = append(out, b)
		}
	}
	out = append(out, slipEnd)
	return out
}

// SlipDecode unescapes a single SLIP frame (with or without surrounding 0xC0 bytes).
func SlipDecode(frame []byte) ([]byte, error) {
	out := make([]byte, 0, len(frame))
	escaped := false
	for _, b := range frame {
		if b == slipEnd && !escaped {
			continue
		}
		if escaped {
			escaped = false
			switch b {
			case slipEscEnd:
				out = append(out, slipEnd)
			case slipEscEsc:
				out = append(out, slipEsc)
			default:
				return nil, fmt.Errorf("invalid SLIP escape 0x%02x", b)
			}
			continue
		}
		if b == slipEsc {
			escaped = true
			continue
		}
		out = append(out, b)
	}
	if escaped {
		return nil, errors.New("truncated SLIP escape sequence")
	}
	return out, nil
}

// Checksum computes the ESP ROM XOR checksum seeded with 0xEF.
func Checksum(data []byte) uint32 {
	sum := byte(checksumSeed)
	for _, b := range data {
		sum ^= b
	}
	return uint32(sum)
}

func encodeCommand(cmd byte, payload []byte, checksum uint32) []byte {
	pkt := make([]byte, 8+len(payload))
	pkt[0] = dirRequest
	pkt[1] = cmd
	binary.LittleEndian.PutUint16(pkt[2:4], uint16(len(payload)))
	binary.LittleEndian.PutUint32(pkt[4:8], checksum)
	copy(pkt[8:], payload)
	return SlipEncode(pkt)
}

type romResponse struct {
	Cmd   byte
	Value uint32
	Data  []byte
}

func decodeResponse(raw []byte) (romResponse, error) {
	if len(raw) < 8 {
		return romResponse{}, fmt.Errorf("short ROM response (%d bytes)", len(raw))
	}
	if raw[0] != dirResponse {
		return romResponse{}, fmt.Errorf("unexpected response direction 0x%02x", raw[0])
	}
	size := int(binary.LittleEndian.Uint16(raw[2:4]))
	val := binary.LittleEndian.Uint32(raw[4:8])
	if len(raw) < 8+size {
		return romResponse{}, fmt.Errorf("truncated ROM response body: got %d need %d", len(raw)-8, size)
	}
	return romResponse{
		Cmd:   raw[1],
		Value: val,
		Data:  raw[8 : 8+size],
	}, nil
}

func (f *Flasher) readFrame(ctx context.Context, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if f.Port != nil {
		_ = f.Port.SetReadDeadline(deadline)
		defer func() {
			if f.Port != nil {
				_ = f.Port.SetReadDeadline(time.Time{})
			}
		}()
	}
	inFrame := false
	var buf []byte
	one := make([]byte, 1)

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, errors.New("ROM bootloader read timeout")
		}
		n, err := f.Port.Read(one)
		if n > 0 {
			b := one[0]
			if b == slipEnd {
				if inFrame && len(buf) > 0 {
					return SlipDecode(buf)
				}
				inFrame = true
				buf = buf[:0]
				continue
			}
			if inFrame {
				buf = append(buf, b)
				if len(buf) > 4096 {
					return nil, errors.New("ROM frame exceeds 4096 bytes")
				}
			}
			continue
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("ROM bootloader read timeout")
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		f.sleep(2 * time.Millisecond)
	}
}

func (f *Flasher) writeAll(frame []byte) error {
	for written := 0; written < len(frame); {
		n, err := f.Port.Write(frame[written:])
		if n > 0 {
			written += n
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func (f *Flasher) command(ctx context.Context, cmd byte, payload []byte, checksum uint32, timeout time.Duration) (romResponse, error) {
	if f.Port == nil {
		return romResponse{}, errors.New("serial port is closed")
	}
	if err := f.writeAll(encodeCommand(cmd, payload, checksum)); err != nil {
		return romResponse{}, err
	}
	deadline := time.Now().Add(timeout)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return romResponse{}, fmt.Errorf("ROM command 0x%02x timed out", cmd)
		}
		raw, err := f.readFrame(ctx, rem)
		if err != nil {
			return romResponse{}, err
		}
		resp, err := decodeResponse(raw)
		if err != nil {
			continue
		}
		if resp.Cmd != cmd {
			continue
		}
		// ESP32-S3 ROM appends 2+ status bytes: byte 0 != 0 indicates failure.
		if len(resp.Data) >= 2 && resp.Data[0] != 0 {
			return resp, fmt.Errorf("ROM rejected command 0x%02x (status=0x%02x, err=0x%02x)", cmd, resp.Data[0], resp.Data[1])
		}
		return resp, nil
	}
}

// EnterBootloader toggles DTR/RTS to place an ESP32-S3 into ROM download mode.
// Polarity matches esp_pylib.serial_reset: false == PIN_HIGH, true == PIN_LOW.
func (f *Flasher) EnterBootloader(ctx context.Context) error {
	if f.Port == nil {
		return errors.New("serial port is not open")
	}
	_ = f.Port.Flush()

	if f.IsUSB {
		// USB-Serial/JTAG reset sequence from esp_pylib.serial_reset.
		_ = f.Port.SetControlLines(false, false)
		f.sleep(100 * time.Millisecond)
		_ = f.Port.SetControlLines(true, false)
		_ = f.Port.SetControlLines(true, false)
		f.sleep(100 * time.Millisecond)
		_ = f.Port.SetControlLines(true, true)
		_ = f.Port.SetControlLines(false, true)
		_ = f.Port.SetControlLines(false, true)
		f.sleep(100 * time.Millisecond)
		_ = f.Port.SetControlLines(false, false)
		f.sleep(150 * time.Millisecond)

		// Windows Native USB CDC may briefly re-enumerate into bootloader mode.
		if f.Opener != nil && f.PortName != "" {
			_ = f.Port.Close()
			f.Port = nil
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				f.sleep(250 * time.Millisecond)
				p, err := f.Opener(f.PortName, 115200)
				if err == nil {
					f.Port = p
					break
				}
			}
			if f.Port == nil {
				return fmt.Errorf("port %s did not re-appear in ROM download mode", f.PortName)
			}
		}
	} else {
		// Classic UART bridge reset (CH340 / CP210x): IO0=false/EN=true -> IO0=true/EN=false -> release.
		if err := f.Port.SetControlLines(false, true); err != nil {
			return err
		}
		f.sleep(100 * time.Millisecond)
		if err := f.Port.SetControlLines(true, false); err != nil {
			return err
		}
		f.sleep(50 * time.Millisecond)
		if err := f.Port.SetControlLines(false, false); err != nil {
			return err
		}
		f.sleep(100 * time.Millisecond)
	}
	_ = f.Port.Flush()
	return nil
}

// HardReset pulses EN low via RTS to reboot out of the ROM bootloader.
func (f *Flasher) HardReset() error {
	if f.Port == nil {
		return nil
	}
	hold := 100 * time.Millisecond
	post := 50 * time.Millisecond
	if f.IsUSB {
		hold = 200 * time.Millisecond
		post = 200 * time.Millisecond
	}
	if err := f.Port.SetControlLines(false, true); err != nil {
		return err
	}
	f.sleep(hold)
	if err := f.Port.SetControlLines(false, false); err != nil {
		return err
	}
	f.sleep(post)
	return nil
}

// Sync sends ROM sync probes until the ESP32-S3 bootloader acknowledges.
func (f *Flasher) Sync(ctx context.Context) error {
	payload := make([]byte, 36)
	payload[0] = 0x07
	payload[1] = 0x07
	payload[2] = 0x12
	payload[3] = 0x20
	for i := 4; i < len(payload); i++ {
		payload[i] = 0x55
	}

	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = f.Port.Flush()
		_, err := f.command(ctx, CmdSync, payload, 0, 350*time.Millisecond)
		if err == nil {
			// Drain up to 7 trailing sync replies buffered by ROM.
			for i := 0; i < 7; i++ {
				if _, derr := f.readFrame(ctx, 25*time.Millisecond); derr != nil {
					break
				}
			}
			return nil
		}
		lastErr = err
		f.sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("bootloader sync failed: %w", lastErr)
}

// AttachSPI initializes ROM SPI flash access and configures flash geometry.
func (f *Flasher) AttachSPI(ctx context.Context, flashSize uint32) error {
	if flashSize == 0 {
		flashSize = 16 * 1024 * 1024
	}
	attachPayload := make([]byte, 8)
	if _, err := f.command(ctx, CmdSpiAttach, attachPayload, 0, 2*time.Second); err != nil {
		return fmt.Errorf("SPI attach failed: %w", err)
	}
	params := make([]byte, 24)
	binary.LittleEndian.PutUint32(params[0:4], 0)          // id
	binary.LittleEndian.PutUint32(params[4:8], flashSize)  // total size
	binary.LittleEndian.PutUint32(params[8:12], 65536)     // block size
	binary.LittleEndian.PutUint32(params[12:16], 4096)     // sector size
	binary.LittleEndian.PutUint32(params[16:20], 256)      // page size
	binary.LittleEndian.PutUint32(params[20:24], 0xFFFF)   // status mask
	if _, err := f.command(ctx, CmdSpiSetParams, params, 0, 2*time.Second); err != nil {
		return fmt.Errorf("SPI set params failed: %w", err)
	}
	return nil
}

// FlashDeflated zlib-compresses and writes one segment to the target flash offset.
func (f *Flasher) FlashDeflated(ctx context.Context, offset uint32, raw []byte, name string, baseWritten int, grandTotal int) (int, error) {
	if len(raw) == 0 {
		return baseWritten, nil
	}
	var zb bytes.Buffer
	zw, err := zlib.NewWriterLevel(&zb, zlib.BestCompression)
	if err != nil {
		return baseWritten, err
	}
	if _, err := zw.Write(raw); err != nil {
		return baseWritten, err
	}
	if err := zw.Close(); err != nil {
		return baseWritten, err
	}
	comp := zb.Bytes()

	eraseBlocks := (uint32(len(raw)) + ROMBlockSize - 1) / ROMBlockSize
	writeSize := eraseBlocks * ROMBlockSize
	numBlocks := (uint32(len(comp)) + ROMBlockSize - 1) / ROMBlockSize

	begin := make([]byte, 20)
	binary.LittleEndian.PutUint32(begin[0:4], writeSize)
	binary.LittleEndian.PutUint32(begin[4:8], numBlocks)
	binary.LittleEndian.PutUint32(begin[8:12], ROMBlockSize)
	binary.LittleEndian.PutUint32(begin[12:16], offset)
	binary.LittleEndian.PutUint32(begin[16:20], 0) // ESP32-S3 encrypted flag = 0

	f.emit(ProgressEvent{
		Stage:   "erase",
		File:    name,
		Written: baseWritten,
		Total:   grandTotal,
		Percent: pct(baseWritten, grandTotal),
		Detail:  fmt.Sprintf("正在擦除 %s (0x%X)...", name, offset),
	})
	if _, err := f.command(ctx, CmdFlashDeflBegin, begin, 0, 30*time.Second); err != nil {
		return baseWritten, fmt.Errorf("flash begin failed at 0x%X: %w", offset, err)
	}

	writtenSeg := 0
	for seq := uint32(0); seq < numBlocks; seq++ {
		if ctx.Err() != nil {
			return baseWritten + writtenSeg, ctx.Err()
		}
		start := int(seq * ROMBlockSize)
		end := start + ROMBlockSize
		if end > len(comp) {
			end = len(comp)
		}
		chunk := comp[start:end]
		pkt := make([]byte, 16+len(chunk))
		binary.LittleEndian.PutUint32(pkt[0:4], uint32(len(chunk)))
		binary.LittleEndian.PutUint32(pkt[4:8], seq)
		binary.LittleEndian.PutUint32(pkt[8:12], 0)
		binary.LittleEndian.PutUint32(pkt[12:16], 0)
		copy(pkt[16:], chunk)

		if _, err := f.command(ctx, CmdFlashDeflData, pkt, Checksum(chunk), 5*time.Second); err != nil {
			return baseWritten + writtenSeg, fmt.Errorf("flash data block %d failed for %s: %w", seq, name, err)
		}
		// Attribute proportional raw bytes to keep user-facing progress accurate.
		writtenSeg = (int(seq+1) * len(raw)) / int(numBlocks)
		if writtenSeg > len(raw) {
			writtenSeg = len(raw)
		}
		if seq == 0 || (seq+1)%8 == 0 || seq+1 == numBlocks {
			totalNow := baseWritten + writtenSeg
			f.emit(ProgressEvent{
				Stage:   "write",
				File:    name,
				Written: totalNow,
				Total:   grandTotal,
				Percent: pct(totalNow, grandTotal),
				Detail:  fmt.Sprintf("正在写入 %s...", name),
			})
		}
	}

	// Finalize zlib stream for this partition without leaving ROM bootloader prematurely.
	if err := f.FlashEnd(ctx, false); err != nil {
		return baseWritten + len(raw), err
	}
	return baseWritten + len(raw), nil
}

// FlashEnd closes the deflated stream and optionally reboots out of bootloader.
func (f *Flasher) FlashEnd(ctx context.Context, reboot bool) error {
	payload := make([]byte, 4)
	if !reboot {
		binary.LittleEndian.PutUint32(payload[0:4], 1)
	}
	_, err := f.command(ctx, CmdFlashDeflEnd, payload, 0, 5*time.Second)
	if reboot && err != nil {
		// Native USB may drop the CDC interface immediately upon software reset.
		return nil
	}
	return err
}

// WriteReg writes a masked 32-bit register value in the ROM bootloader.
func (f *Flasher) WriteReg(ctx context.Context, addr, value, mask, delayUS uint32) error {
	payload := make([]byte, 16)
	binary.LittleEndian.PutUint32(payload[0:4], addr)
	binary.LittleEndian.PutUint32(payload[4:8], value)
	binary.LittleEndian.PutUint32(payload[8:12], mask)
	binary.LittleEndian.PutUint32(payload[12:16], delayUS)
	_, err := f.command(ctx, CmdWriteReg, payload, 0, 2*time.Second)
	return err
}

// ReadReg reads a 32-bit target register in the ROM bootloader.
func (f *Flasher) ReadReg(ctx context.Context, addr uint32) (uint32, error) {
	payload := make([]byte, 4)
	binary.LittleEndian.PutUint32(payload[0:4], addr)
	resp, err := f.command(ctx, CmdReadReg, payload, 0, 2*time.Second)
	if err != nil {
		return 0, err
	}
	return resp.Value, nil
}

// DisableUSBWatchdogs disables RTC WDT and enables SWD auto-feed so USB-Serial/JTAG does not reset mid-flash.
func (f *Flasher) DisableUSBWatchdogs(ctx context.Context) error {
	if err := f.WriteReg(ctx, rtcCntlWdtWprotectReg, rtcCntlWdtWkey, 0xFFFFFFFF, 0); err != nil {
		return err
	}
	if err := f.WriteReg(ctx, rtcCntlWdtConfig0Reg, 0, 0xFFFFFFFF, 0); err != nil {
		return err
	}
	if err := f.WriteReg(ctx, rtcCntlWdtWprotectReg, 0, 0xFFFFFFFF, 0); err != nil {
		return err
	}

	if err := f.WriteReg(ctx, rtcCntlSwdWprotectReg, rtcCntlSwdWkey, 0xFFFFFFFF, 0); err != nil {
		return err
	}
	cur, err := f.ReadReg(ctx, rtcCntlSwdConfReg)
	if err != nil {
		return err
	}
	if err := f.WriteReg(ctx, rtcCntlSwdConfReg, cur|rtcCntlSwdAutoFeedEn, 0xFFFFFFFF, 0); err != nil {
		return err
	}
	return f.WriteReg(ctx, rtcCntlSwdWprotectReg, 0, 0xFFFFFFFF, 0)
}

func (f *Flasher) enterAndSync(ctx context.Context, grandTotal int) error {
	if err := f.EnterBootloader(ctx); err != nil {
		return err
	}
	f.emit(ProgressEvent{Stage: "sync", Total: grandTotal, Detail: "正在与 ESP32-S3 ROM 建立同步..."})
	return f.Sync(ctx)
}

// FlashBundle executes the complete bootloader-enter -> sync -> SPI -> deflated write -> reboot sequence.
func (f *Flasher) FlashBundle(ctx context.Context, b *Bundle) error {
	if b == nil || len(b.Segments) == 0 {
		return errors.New("firmware bundle contains no segments")
	}
	grandTotal := 0
	for _, seg := range b.Segments {
		grandTotal += len(seg.Data)
	}

	f.emit(ProgressEvent{Stage: "bootloader", Total: grandTotal, Detail: "正在切换芯片至下载模式..."})
	err := f.enterAndSync(ctx, grandTotal)
	if err != nil && f.AutoFallbackReset && f.Opener != nil && f.PortName != "" {
		f.IsUSB = !f.IsUSB
		f.emit(ProgressEvent{Stage: "bootloader", Total: grandTotal, Detail: "正在尝试备用复位时序进入下载模式..."})
		if f.Port == nil {
			if p, oerr := f.Opener(f.PortName, 115200); oerr == nil {
				f.Port = p
			}
		}
		if f.Port != nil {
			err = f.enterAndSync(ctx, grandTotal)
		}
	}
	if err != nil {
		return err
	}
	if f.IsUSB {
		if err := f.DisableUSBWatchdogs(ctx); err != nil {
			return fmt.Errorf("disable USB watchdogs failed: %w", err)
		}
	}
	if err := f.AttachSPI(ctx, b.FlashSize); err != nil {
		return err
	}

	written := 0
	for _, seg := range b.Segments {
		var err error
		written, err = f.FlashDeflated(ctx, seg.Offset, seg.Data, seg.Name, written, grandTotal)
		if err != nil {
			return err
		}
	}

	f.emit(ProgressEvent{Stage: "reboot", Written: grandTotal, Total: grandTotal, Percent: 100, Detail: "烧录完成，正在重启开发板..."})
	_ = f.WriteReg(ctx, rtcCntlOption1Reg, 0, rtcCntlForceDownloadMask, 0)
	_ = f.HardReset()
	return nil
}

// LoadBundle loads flasher_args.json and its referenced firmware segments from dir.
func LoadBundle(dir string) (*Bundle, error) {
	argsPath := filepath.Join(dir, "flasher_args.json")
	raw, err := os.ReadFile(argsPath)
	if err != nil {
		return nil, fmt.Errorf("read flasher_args.json: %w", err)
	}
	return buildBundle(dir, raw, func(relFile string) ([]byte, string, error) {
		cleanRel := filepath.FromSlash(relFile)
		if !filepath.IsLocal(relFile) || !filepath.IsLocal(cleanRel) {
			return nil, "", fmt.Errorf("unsafe flash segment path %q", relFile)
		}
		data, err := os.ReadFile(filepath.Join(dir, cleanRel))
		return data, filepath.Base(cleanRel), err
	})
}

func buildBundle(dir string, rawArgs []byte, readSegment func(relFile string) ([]byte, string, error)) (*Bundle, error) {
	var spec struct {
		FlashSettings struct {
			FlashSize string `json:"flash_size"`
		} `json:"flash_settings"`
		FlashFiles   map[string]string `json:"flash_files"`
		ExtraEsptool struct {
			Chip string `json:"chip"`
		} `json:"extra_esptool_args"`
	}
	if err := json.Unmarshal(rawArgs, &spec); err != nil {
		return nil, fmt.Errorf("parse flasher_args.json: %w", err)
	}
	if len(spec.FlashFiles) == 0 {
		return nil, errors.New("flasher_args.json has empty flash_files")
	}
	chip := strings.TrimSpace(spec.ExtraEsptool.Chip)
	if chip != "" && chip != "esp32s3" {
		return nil, fmt.Errorf("unsupported target chip %q (expected esp32s3)", chip)
	}

	segments := make([]Segment, 0, len(spec.FlashFiles))
	for offStr, relFile := range spec.FlashFiles {
		off64, err := strconv.ParseUint(strings.TrimSpace(offStr), 0, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid flash offset %q: %w", offStr, err)
		}
		data, baseName, err := readSegment(relFile)
		if err != nil {
			return nil, fmt.Errorf("read segment %s: %w", relFile, err)
		}
		segments = append(segments, Segment{
			Offset: uint32(off64),
			Name:   baseName,
			Data:   data,
		})
	}
	sort.Slice(segments, func(i, j int) bool {
		return segments[i].Offset < segments[j].Offset
	})

	return &Bundle{
		Dir:       dir,
		Chip:      chip,
		FlashSize: parseFlashSize(spec.FlashSettings.FlashSize),
		Segments:  segments,
	}, nil
}

func parseFlashSize(spec string) uint32 {
	s := strings.ToUpper(strings.TrimSpace(spec))
	if strings.HasSuffix(s, "MB") {
		if mb, err := strconv.Atoi(strings.TrimSuffix(s, "MB")); err == nil && mb > 0 {
			return uint32(mb) * 1024 * 1024
		}
	}
	return 16 * 1024 * 1024
}

func pct(written, total int) int {
	if total <= 0 {
		return 0
	}
	p := (written * 100) / total
	if p > 100 {
		return 100
	}
	return p
}
