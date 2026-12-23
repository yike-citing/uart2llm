//go:build windows

package serialport

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var getCommState = kernel.NewProc("GetCommState")
var setCommState = kernel.NewProc("SetCommState")
var setCommTimeouts = kernel.NewProc("SetCommTimeouts")
var setupComm = kernel.NewProc("SetupComm")
var escapeCommFunction = kernel.NewProc("EscapeCommFunction")
var purgeComm = kernel.NewProc("PurgeComm")
var createEvent = kernel.NewProc("CreateEventW")
var resetEvent = kernel.NewProc("ResetEvent")
var getOverlapped = kernel.NewProc("GetOverlappedResult")
var cancelIO = kernel.NewProc("CancelIoEx")
var queryDosDevice = kernel.NewProc("QueryDosDeviceW")

var setupapi = syscall.NewLazyDLL("setupapi.dll")
var setupDiGetClassDevs = setupapi.NewProc("SetupDiGetClassDevsW")
var setupDiEnumDeviceInfo = setupapi.NewProc("SetupDiEnumDeviceInfo")
var setupDiGetDeviceRegistryProperty = setupapi.NewProc("SetupDiGetDeviceRegistryPropertyW")
var setupDiDestroyDeviceInfoList = setupapi.NewProc("SetupDiDestroyDeviceInfoList")

var guidDevClassPorts = syscall.GUID{
	Data1: 0x4d36e978,
	Data2: 0xe325,
	Data3: 0x11ce,
	Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18},
}

const (
	digcfPresent      = 0x00000002
	spdrpHardwareID   = 0x00000001
	spdrpFriendlyName = 0x0000000C
	setRTS            = 3
	clrRTS            = 4
	setDTR            = 5
	clrDTR            = 6
	purgeAll          = 0x000F
)

type spDevinfoData struct {
	CbSize    uint32
	ClassGuid syscall.GUID
	DevInst   uint32
	Reserved  uintptr
}

type dcb struct {
	Length, Baud, Flags                            uint32
	Reserved, XonLim, XoffLim                      uint16
	ByteSize, Parity, StopBits                     byte
	XonChar, XoffChar, ErrorChar, EofChar, EvtChar byte
	Reserved1                                      uint16
}
type timeouts struct{ ReadInterval, ReadMultiplier, ReadConstant, WriteMultiplier, WriteConstant uint32 }
type port struct {
	h               syscall.Handle
	mu              sync.Mutex
	closed          bool
	readDeadline    time.Time
	readMu, writeMu sync.Mutex
}

func Open(name string, baud int, flow bool) (Port, error) {
	if !strings.HasPrefix(strings.ToUpper(name), "COM") {
		return nil, errors.New("expected Windows COM port")
	}
	for _, c := range name[3:] {
		if c < '0' || c > '9' {
			return nil, errors.New("invalid COM port")
		}
	}
	if len(name) <= 3 {
		return nil, errors.New("missing COM port number")
	}
	p, e := syscall.UTF16PtrFromString(`\\.\` + name)
	if e != nil {
		return nil, e
	}
	h, e := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED, 0)
	if e != nil {
		return nil, e
	}
	s := &port{h: h}
	if e = s.SetMode(baud, flow); e != nil {
		s.Close()
		return nil, e
	}
	setupComm.Call(uintptr(h), 65536, 65536)
	// MAXDWORD for both fields selects Windows' first-byte return mode.
	// With a zero multiplier short ACK/DATA frames can wait for the 100 ms
	// total timeout, serializing every stop-and-wait protocol exchange.
	t := timeouts{0xffffffff, 0xffffffff, 100, 0, 5000}
	r, _, e := setCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&t)))
	if r == 0 {
		s.Close()
		return nil, fmt.Errorf("SetCommTimeouts: %w", e)
	}
	return s, nil
}
func (p *port) SetMode(baud int, flow bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return io.ErrClosedPipe
	}
	var d dcb
	d.Length = uint32(unsafe.Sizeof(d))
	r, _, e := getCommState.Call(uintptr(p.h), uintptr(unsafe.Pointer(&d)))
	if r == 0 {
		return e
	}
	d.Baud = uint32(baud)
	d.ByteSize = 8
	d.Parity = 0
	d.StopBits = 0
	d.Flags = 1
	if flow {
		d.Flags |= 8 | (2 << 12)
	}
	r, _, e = setCommState.Call(uintptr(p.h), uintptr(unsafe.Pointer(&d)))
	if r == 0 {
		return fmt.Errorf("SetCommState: %w", e)
	}
	return nil
}
func (p *port) SetControlLines(dtr, rts bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return io.ErrClosedPipe
	}
	dtrOp := uintptr(clrDTR)
	if dtr {
		dtrOp = uintptr(setDTR)
	}
	if r, _, e := escapeCommFunction.Call(uintptr(p.h), dtrOp); r == 0 {
		return fmt.Errorf("EscapeCommFunction(DTR): %w", e)
	}
	rtsOp := uintptr(clrRTS)
	if rts {
		rtsOp = uintptr(setRTS)
	}
	if r, _, e := escapeCommFunction.Call(uintptr(p.h), rtsOp); r == 0 {
		return fmt.Errorf("EscapeCommFunction(RTS): %w", e)
	}
	return nil
}
func (p *port) SetReadDeadline(t time.Time) error {
	p.mu.Lock()
	p.readDeadline = t
	p.mu.Unlock()
	return nil
}
func (p *port) Flush() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return io.ErrClosedPipe
	}
	if r, _, e := purgeComm.Call(uintptr(p.h), purgeAll); r == 0 {
		return fmt.Errorf("PurgeComm: %w", e)
	}
	return nil
}
func (p *port) transfer(b []byte, write bool) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	h := p.h
	p.mu.Unlock()
	ev, _, e := createEvent.Call(0, 1, 0, 0)
	if ev == 0 {
		return 0, e
	}
	defer syscall.CloseHandle(syscall.Handle(ev))
	ov := syscall.Overlapped{HEvent: syscall.Handle(ev)}
	var n uint32
	// Submit while holding the close-state lock. Otherwise Close could cancel
	// all pending operations just before this call submits a new one, leaving
	// shutdown waiting on an operation that missed cancellation.
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	if write {
		e = syscall.WriteFile(h, b, &n, &ov)
	} else {
		e = syscall.ReadFile(h, b, &n, &ov)
	}
	p.mu.Unlock()
	if e == syscall.ERROR_IO_PENDING {
		r, _, we := getOverlapped.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&n)), 1)
		if r == 0 {
			return int(n), we
		}
		e = nil
	}
	return int(n), e
}
func (p *port) Read(b []byte) (int, error) {
	p.readMu.Lock()
	defer p.readMu.Unlock()
	for {
		p.mu.Lock()
		dl := p.readDeadline
		p.mu.Unlock()
		if !dl.IsZero() && !time.Now().Before(dl) {
			return 0, os.ErrDeadlineExceeded
		}
		n, e := p.transfer(b, false)
		if n > 0 || e != nil {
			return n, e
		}
		p.mu.Lock()
		dl = p.readDeadline
		p.mu.Unlock()
		if !dl.IsZero() && !time.Now().Before(dl) {
			return 0, os.ErrDeadlineExceeded
		}
	}
}
func (p *port) Write(b []byte) (int, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.transfer(b, true)
}
func (p *port) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	cancelIO.Call(uintptr(p.h), 0)
	p.readMu.Lock()
	defer p.readMu.Unlock()
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return syscall.CloseHandle(p.h)
}

var (
	comSuffixRe = regexp.MustCompile(`\((COM\d+)\)`)
	vidPidRe    = regexp.MustCompile(`(?i)VID_([0-9A-F]{4})&PID_([0-9A-F]{4})`)
)

func classifySerial(friendly, hwid string) (vid, pid, kind, desc string, recommended bool) {
	if m := vidPidRe.FindStringSubmatch(hwid); len(m) == 3 {
		vid = strings.ToUpper(m[1])
		pid = strings.ToUpper(m[2])
	}
	lowerFriendly := strings.ToLower(friendly)
	switch vid {
	case "303A":
		kind = "esp32_native_usb"
		recommended = true
		desc = "ESP32-S3 原生 USB 通道 (推荐高速直连)"
		if strings.TrimSpace(friendly) != "" {
			desc = friendly + " · ESP32-S3 原生 USB"
		}
	case "1A86", "10C4", "0403", "067B":
		kind = "usb_uart_bridge"
		recommended = true
		chip := map[string]string{"1A86": "CH340/CH343", "10C4": "CP210x", "0403": "FTDI", "067B": "Prolific"}[vid]
		desc = chip + " USB 转串口"
		if strings.TrimSpace(friendly) != "" {
			desc = friendly + " · " + chip
		}
	default:
		kind = "serial"
		if strings.Contains(lowerFriendly, "bluetooth") || strings.Contains(lowerFriendly, "蓝牙") {
			desc = friendly + " · 蓝牙虚拟串口"
		} else if strings.TrimSpace(friendly) != "" {
			desc = friendly
		} else {
			desc = "Windows 串口设备"
		}
	}
	return vid, pid, kind, desc, recommended
}

func readRegistryProp(devInfo uintptr, devData *spDevinfoData, prop uint32) string {
	var buf [512]uint16
	var req uint32
	r, _, _ := setupDiGetDeviceRegistryProperty.Call(
		devInfo,
		uintptr(unsafe.Pointer(devData)),
		uintptr(prop),
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&req)),
	)
	if r == 0 {
		return ""
	}
	// SPDRP_HARDWAREID is REG_MULTI_SZ (null-separated), UTF16ToString reads first most-specific ID.
	return strings.TrimSpace(syscall.UTF16ToString(buf[:]))
}

func enumerateSetupAPIPorts() map[string]Info {
	out := make(map[string]Info)
	devInfo, _, _ := setupDiGetClassDevs.Call(
		uintptr(unsafe.Pointer(&guidDevClassPorts)),
		0,
		0,
		digcfPresent,
	)
	const invalidHandle = ^uintptr(0)
	if devInfo == 0 || devInfo == invalidHandle {
		return out
	}
	defer setupDiDestroyDeviceInfoList.Call(devInfo)

	for idx := uint32(0); ; idx++ {
		var devData spDevinfoData
		devData.CbSize = uint32(unsafe.Sizeof(devData))
		r, _, _ := setupDiEnumDeviceInfo.Call(devInfo, uintptr(idx), uintptr(unsafe.Pointer(&devData)))
		if r == 0 {
			break
		}
		friendly := readRegistryProp(devInfo, &devData, spdrpFriendlyName)
		m := comSuffixRe.FindStringSubmatch(friendly)
		if len(m) != 2 {
			continue
		}
		comName := strings.ToUpper(m[1])
		hwid := readRegistryProp(devInfo, &devData, spdrpHardwareID)
		vid, pid, kind, desc, recommended := classifySerial(friendly, hwid)
		out[comName] = Info{
			Name:         comName,
			Description:  desc,
			FriendlyName: friendly,
			VID:          vid,
			PID:          pid,
			Kind:         kind,
			Recommended:  recommended,
		}
	}
	return out
}

func comNumber(name string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(name), "COM"))
	if err != nil {
		return 1 << 20
	}
	return n
}

func kindRank(kind string) int {
	switch kind {
	case "esp32_native_usb":
		return 0
	case "usb_uart_bridge":
		return 1
	default:
		return 2
	}
}

func prioritizePorts(out []Info) []Info {
	hasNativeUSB := false
	for _, p := range out {
		if p.Kind == "esp32_native_usb" || strings.EqualFold(p.VID, "303A") {
			hasNativeUSB = true
			break
		}
	}
	if hasNativeUSB {
		for i := range out {
			if out[i].Kind == "usb_uart_bridge" {
				out[i].Recommended = false
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Recommended != out[j].Recommended {
			return out[i].Recommended
		}
		ri, rj := kindRank(out[i].Kind), kindRank(out[j].Kind)
		if ri != rj {
			return ri < rj
		}
		return comNumber(out[i].Name) < comNumber(out[j].Name)
	})
	return out
}

func List() ([]Info, error) {
	b := make([]uint16, 65536)
	n, _, e := queryDosDevice.Call(0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	if n == 0 {
		return nil, e
	}
	meta := enumerateSetupAPIPorts()
	seen := make(map[string]bool)
	out := []Info{}
	start := 0
	for i := 0; i < int(n); i++ {
		if b[i] != 0 {
			continue
		}
		s := strings.ToUpper(syscall.UTF16ToString(b[start:i]))
		start = i + 1
		if strings.HasPrefix(s, "COM") && len(s) > 3 {
			valid := true
			for _, c := range s[3:] {
				if c < '0' || c > '9' {
					valid = false
					break
				}
			}
			if valid && !seen[s] {
				seen[s] = true
				if info, ok := meta[s]; ok {
					out = append(out, info)
				} else {
					out = append(out, Info{Name: s, Description: "Windows 串口设备", Kind: "serial"})
				}
			}
		}
	}
	return prioritizePorts(out), nil
}
