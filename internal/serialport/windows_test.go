//go:build windows

package serialport

import "testing"

func TestClassifySerialIdentifiesEspressifAndBridges(t *testing.T) {
	vid, pid, kind, desc, rec := classifySerial("USB 串行设备 (COM4)", `USB\VID_303A&PID_1001&MI_00`)
	if vid != "303A" || pid != "1001" || kind != "esp32_native_usb" || !rec || desc == "" {
		t.Fatalf("unexpected esp32 classification: vid=%q pid=%q kind=%q rec=%v desc=%q", vid, pid, kind, rec, desc)
	}
	vid2, _, kind2, _, rec2 := classifySerial("USB-Enhanced-SERIAL CH343 (COM7)", `USB\VID_1A86&PID_55D3`)
	if vid2 != "1A86" || kind2 != "usb_uart_bridge" || !rec2 {
		t.Fatalf("unexpected CH343 classification: vid=%q kind=%q rec=%v", vid2, kind2, rec2)
	}
	_, _, kind3, _, rec3 := classifySerial("蓝牙链接上的标准串行 (COM9)", `BTHENUM\...`)
	if kind3 != "serial" || rec3 {
		t.Fatalf("unexpected bluetooth classification: kind=%q rec=%v", kind3, rec3)
	}
}

func TestPrioritizePortsPrefersNativeUSBOverBridge(t *testing.T) {
	dual := prioritizePorts([]Info{
		{Name: "COM21", Kind: "usb_uart_bridge", VID: "1A86", Recommended: true},
		{Name: "COM22", Kind: "esp32_native_usb", VID: "303A", Recommended: true},
		{Name: "COM4", Kind: "serial", Recommended: false},
	})
	if len(dual) != 3 || dual[0].Name != "COM22" || !dual[0].Recommended {
		t.Fatalf("expected COM22 native USB first & recommended, got %+v", dual)
	}
	if dual[1].Name != "COM21" || dual[1].Recommended {
		t.Fatalf("expected COM21 bridge second & demoted from recommended when native USB exists, got %+v", dual)
	}

	bridgeOnly := prioritizePorts([]Info{
		{Name: "COM21", Kind: "usb_uart_bridge", VID: "1A86", Recommended: true},
		{Name: "COM3", Kind: "serial", Recommended: false},
	})
	if bridgeOnly[0].Name != "COM21" || !bridgeOnly[0].Recommended {
		t.Fatalf("expected bridge-only list to retain recommended=true, got %+v", bridgeOnly)
	}
}
