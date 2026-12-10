"""Source-aware checks for management RPC responses that approach the 3800-byte limit."""

import json
import pathlib
import re


ROOT = pathlib.Path(__file__).resolve().parents[2]
SOURCE = (ROOT / "firmware/main/management.c").read_text(encoding="utf-8")
NETWORK_SOURCE = (ROOT / "firmware/main/network.c").read_text(encoding="utf-8")
MAX_RESPONSE = 3800
MAX_ID = '"' * 32


def encoded(result):
    return json.dumps({"id": MAX_ID, "result": result}, separators=(",", ":"))


def assert_fits(name, result):
    size = len(encoded(result).encode("utf-8"))
    assert size <= MAX_RESPONSE, f"{name} is {size} bytes (limit {MAX_RESPONSE})"
    print(f"{name}: {size}/{MAX_RESPONSE} bytes")


def fields_from_source():
    block = re.search(r"static const field fields\[\] = \{(.*?)\};", SOURCE, re.S)
    assert block, "management field table not found"
    pattern = re.compile(
        r'\{\s*"([^"]+)",\s*"([^"]+)",\s*(NULL|"[^"]*"),\s*'
        r'(-?\d+),\s*(-?\d+),\s*(-?\d+),\s*(true|false),\s*'
        r'"([^"]+)",\s*(NULL|"[^"]*")\s*\}',
        re.S,
    )
    fields = []
    for match in pattern.finditer(block.group(1)):
        key, kind, text, minimum, maximum, integer, secret, apply, choices = match.groups()
        default = None if text == "NULL" else text[1:-1]
        if kind == "boolean":
            default = bool(int(integer))
        elif kind == "integer":
            default = int(integer)
        fields.append(
            {
                "key": key,
                "type": kind,
                "min": int(minimum),
                "max": int(maximum),
                "secret": secret == "true",
                "apply": apply,
                "default": default,
                "choices": None if choices == "NULL" else choices[1:-1].split(","),
            }
        )
    assert len(fields) == 18, f"expected 18 production fields, found {len(fields)}"
    return fields


def schema_item(field, unsupported=True, native_usb=True):
    item = {
        "key": field["key"],
        "type": field["type"],
        "min": field["min"],
        "max": field["max"],
        "secret": field["secret"],
        "apply": field["apply"],
        "persistence": "nvs-confirmed",
        "scope": "runtime",
        "default": field["default"],
    }
    if field["choices"]:
        item["enum"] = field["choices"]
    key = field["key"]
    if key.startswith("cellular."):
        item.update(
            supported=not unsupported,
            readOnly=unsupported,
        )
        if unsupported:
            item["unavailable_reason"] = "Cellular drivers are not compiled in this firmware"
    if key.startswith("ip.") and key != "ip.dhcp":
        item["depends_on"] = "ip.dhcp=false"
    if key == "uart.flow_control":
        item["depends_on"] = "build.uart.rts>=0 && build.uart.cts>=0"
    if native_usb and key.startswith("uart."):
        item.update(
            readOnly=True,
            supported=False,
            unavailable_reason="Native USB validation transport has no UART baud/flow control",
        )
    if key == "cellular.apn":
        item["depends_on"] = "UART PPP only; RNDIS modem profiles must be preconfigured"
    return item


fields = fields_from_source()
legacy_count = re.search(r"#define LEGACY_FIELD_COUNT\s+(\d+)", SOURCE)
assert legacy_count and int(legacy_count.group(1)) == 14
assert_fits("config.schema legacy", [schema_item(f) for f in fields[:14]])

for start in range(0, len(fields), 12):
    items = [schema_item(f) for f in fields[start : start + 12]]
    end = start + len(items)
    assert_fits(
        f"config.schema page {start}",
        {"items": items, "total": len(fields), "next_offset": end if end < len(fields) else None},
    )

escaped_target = '"' * 250 + ":65535"
connection = {
    "channel": 8,
    "open": True,
    "phase": "connecting",
    "target": escaped_target,
    "rx_bytes": 18446744073709551615,
    "tx_bytes": 18446744073709551615,
    "last_error": -2147483648,
    "tcp_nodelay": True,
}
assert_fits(
    "state.detail connections",
    {
        "session": 4294967295,
        "revision": 4294967295,
        "network_epoch": 4294967295,
        "section": "connections",
        "data": {"items": [connection, connection], "total": 8, "next_offset": 2},
    },
)

cellular = {
    "enabled": True,
    "build_supported": True,
    "phase": "unavailable",
    "desired_transport": "usb_rndis",
    "effective_transport": "uart_ppp",
    "downgrade_reason": "usb_driver_unavailable",
    "error_category": "driver_reboot_required",
    "reconnects": 4294967295,
    "registration": None,
    "registration_unavailable_reason": "ppp_data_mode",
    "signal_dbm": None,
    "signal_unavailable_reason": "ppp_data_mode",
    "address": "255.255.255.255",
    "gateway": "255.255.255.255",
    "netmask": "255.255.255.255",
    "dns": "255.255.255.255",
}
assert_fits(
    "state.detail cellular",
    {
        "session": 4294967295,
        "revision": 4294967295,
        "network_epoch": 4294967295,
        "section": "cellular",
        "data": cellular,
    },
)

maximum = 18446744073709551615
brief_connection = {"channel": 8, "open": True, "phase": "connecting"}
state = {
    "device_id": "ff:ff:ff:ff:ff:ff",
    "transport": "usb_serial_jtag",
    "sample_time_ms": maximum,
    "uptime_ms": maximum,
    "reset_reason": 2147483647,
    "revision": 4294967295,
    "session": 4294967295,
    "authenticated": True,
    "uart": {
        "active": True,
        "baud": 3000000,
        "flow_control": True,
        "controller": 2,
        "tx_gpio": 48,
        "rx_gpio": 48,
        "rts_gpio": 48,
        "cts_gpio": 48,
    },
    "temperature_celsius": None,
    "telemetry": {
        "sampled_at_ms": maximum,
        "source": "esp-idf",
        "cpu": {
            "average_percent": 100,
            "per_core_percent": [100, 100],
            "source": "freertos_idle_runtime",
            "valid": False,
            "reason": '"' * 80,
        },
        "memory": {
            "internal_total_bytes": maximum,
            "internal_free_bytes": maximum,
            "psram_total_bytes": maximum,
            "psram_free_bytes": maximum,
            "source": "esp_heap_caps",
            "internal_valid": False,
            "psram_valid": False,
            "valid": False,
            "reason": '"' * 80,
        },
        "temperature": {
            "celsius": None,
            "source": "esp_driver_tsens",
            "valid": False,
            "reason": '"' * 80,
        },
    },
    "memory": {
        "internal_free": maximum,
        "internal_min_free": maximum,
        "psram_free": maximum,
        "largest_internal_block": maximum,
        "tasks": 4294967295,
        "minimum_task_stack_free": 4294967295,
    },
    "link": {
        "rx_bytes": maximum,
        "tx_bytes": maximum,
        "rx_frames": maximum,
        "tx_frames": maximum,
        "crc_errors": maximum,
        "framing_errors": maximum,
        "retries": maximum,
        "duplicates": maximum,
        "queue_full": maximum,
        "resets": maximum,
        "rx_queue_depth": [4294967295] * 12,
    },
    "logs": {"retained_events": 32},
    "network": {
        "connected": True,
        "network_epoch": 4294967295,
        "active_uplink": "cellular",
        "preference": "cellular_first",
        "wifi_connected": True,
        "wifi_ip_ready": True,
        "disconnect_reason": 2147483647,
        "reconnects": 4294967295,
        "rssi_dbm": -128,
        "channel": 255,
        "ssid": '"' * 32,
        "max_tx_power_dbm": 127.75,
        "power_save": 2147483647,
        "power_save_error": 2147483647,
        "address": "255.255.255.255",
        "gateway": "255.255.255.255",
        "netmask": "255.255.255.255",
        "dns": "255.255.255.255",
        "baidu_ms": 9999,
        "ustc_ms": 9999,
        "cellular": {
            key: cellular[key]
            for key in (
                "enabled",
                "build_supported",
                "phase",
                "desired_transport",
                "effective_transport",
                "downgrade_reason",
            )
        },
        "connections": [brief_connection] * 8,
    },
    "ota": {
        "active": True,
        "size": maximum,
        "offset": maximum,
        "running_partition": '"' * 16,
        "image_state": 2147483647,
    },
    "storage": {"used_entries": maximum, "free_entries": maximum},
    "crash": {"available": True, "size_bytes": maximum},
    "validity": {
        "wifi.rssi_dbm": "null while disconnected",
        "temperature": "sensor_unavailable",
        "cpu": "warming_up",
        "memory": "psram_unavailable",
    },
}
assert_fits("state.get compact worst case", state)

assert "esp_netif_set_default_netif(NULL)" not in NETWORK_SOURCE
assert "cached_epoch->valuedouble != u2_network_epoch()" in SOURCE
assert "u2_network_snapshot_current(atomic_load(&connected), open_epoch" in NETWORK_SOURCE
assert "return atomic_load(&connected) && atomic_load(&active_uplink) != U2_UPLINK_NONE" in NETWORK_SOURCE
assert "network_state_snapshot_t network = network_state_snapshot();" in NETWORK_SOURCE
assert "publish_network_state(false, U2_UPLINK_NONE, NULL, true);" in NETWORK_SOURCE
assert "publish_network_state(true, selected, &selected_route, false);" in NETWORK_SOURCE
assert "stop_active(atomic_load(&cell.running_transport))" in (ROOT / "firmware/main/cellular.c").read_text(encoding="utf-8")
assert "u2_cellular_rndis_cleanup_retryable()" in (ROOT / "firmware/main/cellular.c").read_text(encoding="utf-8")
assert '"driver_reboot_required"' in (ROOT / "firmware/main/cellular.c").read_text(encoding="utf-8")
