---
title: ESP32-S3 cellular uplink with USB ownership arbitration
type: feature
created: 2026-09-18
status: in-review
baseline_commit: 0d703d5
context: []
---

## Intent

Add optional 4G connectivity using USB RNDIS or UART PPP. When the PC tunnel uses native ESP32 USB, retain that management/tunnel link and automatically choose cellular UART. Continue the separately scoped unified OpenAI work; do not discard its changes.

## Hardware facts and unresolved inputs

ESP32-S3 USB-OTG and USB-Serial-JTAG share the internal PHY. Firmware cannot connect a PC host and a modem device to the same physical wires simultaneously. A USB-UART bridge uses a UART peripheral and does not itself occupy native USB. An external PHY or board USB switch requires an explicitly described board implementation.

The modem model, firmware, PPP support, UART wiring, voltage levels, supply and board USB topology are not yet supplied. Generic implementation can be built and tested without inventing those facts. Hardware activation and claims of cellular connectivity remain pending those inputs. No eFuse changes, automatic modem USB-composition changes or blind flashing.

## Resource policy

- Native USB PC tunnel reserves the internal PHY for the entire running profile, including temporary PC disconnects. Cellular `auto` and `usb_rndis` resolve to UART with reason `pc_native_usb`; UART must actually be wired and supported.
- UART PC tunnel may allow RNDIS only when the internal PHY is not reserved by USB console/debug and the board provides correctly powered, isolated modem USB wiring. Otherwise fall back to configured UART or report an unavailable resource.
- No hot physical USB ownership transfer is claimed without a board switch, VBUS detection and safe power sequencing. Preserve the ability for the PC to reconnect.
- Modem UART controller/pins and optional control pins are board build settings with unset defaults and conflict validation. Never silently reuse the tunnel UART, flash/PSRAM pins or native USB pins.

## Implementation outline

1. Add a small cellular driver boundary with an ESP-IDF modem PPP implementation and official RNDIS host implementation, selected by validated build capabilities. Default cellular is disabled.
2. Add a serialized uplink manager selecting Wi-Fi or cellular. Tentative default is Wi-Fi first, cellular fallback; offer Wi-Fi-only, cellular-only and cellular-first settings. All choices expose desired and effective uplink.
3. A usable link requires its own IP and DNS state. Switching changes network epoch, closes old tunnel sockets, selects the default netif/DNS and allows new requests; do not claim TCP/TLS session migration or replay model requests. Apply bounded reconnect backoff and recovery hysteresis.
4. Extend authenticated configuration transactions with cellular enable/transport/APN and network preference. Avoid persisting or logging IMSI, ICCID, SIM PIN or passwords as ordinary state. Only supported configuration is exposed; unsupported modem features report unavailable.
5. Report driver capability, desired/effective modem transport, downgrade reason, connection phase, registration/signal availability, active interface, IP/DNS, reconnect count and fixed error categories. Data absent while PPP is active must be null with a reason, not a fictitious measurement.
6. Add management form and device status for uplink choice/APN/transport, using the existing secret handling and confirmation/rollback model. Retain current Wi-Fi setup and working old firmware behavior.

## Validation gates

- Pure policy tests: PC native USB + modem auto/RNDIS yields UART; UART PC + permitted host permits RNDIS; missing UART and conflicting resources fail explicitly; preference/failover hysteresis and epoch changes are deterministic.
- Compile actual firmware profiles with ESP-IDF 6.0.1: existing UART and native USB, cellular PPP on native USB, and RNDIS on UART PC. Verify application partition size and component versions. No mocked stub may be represented as a working driver.
- Test management validation/redaction/rollback, old config defaults, unavailable capabilities and UI states.
- Real modem gate after hardware details: SIM/APN attach, DNS/TCP/model SSE, unplug/replug, Wi-Fi/cellular failover, PC USB forcing UART, no simultaneous PHY owners, bounded memory and four streams. Missing hardware means unverified, never passed.

## Sources

- [Espressif USB host and external PHY](https://docs.espressif.com/projects/esp-usb/en/latest/esp32s3/usb_host.html)
- [Espressif RNDIS host driver](https://docs.espressif.com/projects/esp-iot-solution/en/latest/usb/usb_host/usb_rndis.html)

## Frozen driver and routing decisions

- Pin `espressif/iot_usbh_rndis` to `0.5.0` and `espressif/esp_modem` to `2.1.0`; resolve and record transitive dependencies. Use the actual RNDIS Ethernet glue and modem C API, with PPP enabled only in capable builds.
- A single serialized manager owns default-interface decisions. Explicitly call `esp_netif_set_default_netif` when selecting an IP-ready interface and enable `CONFIG_ESP_NETIF_SET_DNS_PER_DEFAULT_NETIF`. Do not rely on stock route priorities to implement the preference policy.
- Invalidate readiness and the existing socket epoch before switching interfaces. During total outage, retain no eligible active interface even if the SDK retains a stale default-netif pointer.
- RNDIS hotplug must release driver resources safely. UART PPP consumes the AT channel; signal/registration telemetry is unavailable with reason `ppp_data_mode` unless the actual modem provides a separately validated control channel.
- USB host wiring/power and modem UART pins are explicit build capabilities, disabled/unset by default. Preserve existing Wi-Fi-only builds and existing board operation.

Implementation uses GPT-5.6 Sol high subagents as requested. This plan authorizes code and isolated compilation; missing hardware details continue to gate physical modem validation.

## 2026-09-20 scope confirmation

The user confirmed that the modem supports PPP and RNDIS but is not connected, and explicitly requested code completion now with hardware validation later. This delivery gate is therefore completed implementation, independent review, host/policy/lifecycle/payload regression and actual firmware builds. Physical SIM/network/load/failover validation remains a documented future gate; do not flash unknown board wiring or report simulated/compiled behavior as live cellular success.

Final implementation and independent code review passed with host policy/lifecycle/payload/header checks. Twenty-four final-source objects compile against ESP-IDF 6.0.1 in the four existing profiles. Complete image linking remains blocked by Windows Application Control; therefore the firmware-build gate is still open and no current image is claimed validated. See `docs/development/2026-09-20-cellular-build-results.md` for the exact evidence and deferred hardware gates.

## Management contract

Runtime fields are `uplink.preference` (`wifi_only`, `wifi_first`, `cellular_first`, `cellular_only`; default `wifi_first`), `cellular.enabled` (default false), `cellular.transport` (`auto`, `uart_ppp`, `usb_rndis`; default `auto`), and `cellular.apn` (maximum 100 bytes). Firmware merges defaults into old NVS configurations. Enabling cellular does not imply hardware is wired.

`network.connected` reports overall selected-uplink readiness. `network.active_uplink` is `wifi`, `cellular`, or `none`; `wifi_connected` separately identifies Wi-Fi. Top-level address/gateway/netmask/DNS belong to the selected interface; SSID/channel/RSSI remain Wi-Fi-only data. Host UI and tray must use explicit source labels and preserve compatibility with older Wi-Fi-only firmware.

`network.cellular` reports enabled/build-supported, phase, desired/effective transport, downgrade reason, error category, reconnect count, IP/DNS and unavailable signal/registration measurements. `capabilities.cellular` advertises compiled driver and board wiring support; the UI uses the device capabilities response to gate configuration. Hardware absence is never reported as a successful fallback.

APN validation is empty or ASCII `[A-Za-z0-9._-]{1,100}`. Reject AT-command metacharacters before staging. Nonempty APN cannot be claimed applied through RNDIS alone: reject it when RNDIS is the effective transport and explain that the module's USB network profile must be preconfigured.

Preserve the existing 3,800-byte authenticated RPC JSON budget. Capability `config_schema_paged` permits bounded `config.schema {offset,limit}` replies `{items,total,next_offset}`; old firmware arrays remain accepted by the host. `state.get` carries summary telemetry, while `state.detail` carries cellular details and paged connection data with `{session,revision,network_epoch,section,data}`. Host enrichment must match that freshness tuple, cap every page loop, and expose unavailable detail without inventing values or mixing network generations.
