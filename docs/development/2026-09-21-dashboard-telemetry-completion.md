# Dashboard telemetry implementation record (2026-09-21)

## Contract

The ESP32 management `state.get` response now includes a fixed-size `telemetry` object. `sampled_at_ms` is the device monotonic sample time and `source` is `esp-idf`. `cpu` reports `average_percent`, `per_core_percent`, `source`, `valid`, and `reason`; `memory` reports internal and PSRAM total/free bytes with the same validity metadata; `temperature` reports chip `celsius` with the same metadata. Unknown values are JSON `null`, never zero. The pre-existing `memory.*` and `temperature_celsius` fields remain as compatibility projections.

The daemon preserves the raw object as `hardware_telemetry` and projects flat dashboard entries (`cpu_load_percent`, `cpu_load_percent_per_core`, `internal_free`, `psram_free`, `internal_total`, `psram_total`, and `chip_temperature_c`) with `source_uptime_ms`, validity, reason, and a UTC `sampled_at` derived from the device snapshot and telemetry monotonic timestamps. New firmware invalidity and bad sample timing override legacy fallback values.

## Implementation

- `telemetry.c` runs a dedicated one-second task. CPU load is computed from per-core FreeRTOS idle runtime deltas against the ESP timer interval, with uint64 counters, reset detection, first-sample warm-up, and a bounded counter-read skew tolerance. Sampling never runs inside an RPC handler. The existing `telemetry.interval_ms` setting controls cached management snapshot publication; it does not change the fixed one-second hardware sampler.
- Internal and PSRAM capacity/free values use matching `MALLOC_CAP_INTERNAL` and `MALLOC_CAP_SPIRAM` heap APIs. The TSENS driver is installed and enabled in the telemetry task using the ESP32-S3 calibrated range.
- Runtime statistics and uint64 counters are enabled in the default, USB validation, and both cellular sdkconfig profiles. Existing build sdkconfigs were refreshed where present.

## Verification and limits

`firmware/tests/telemetry_math_test.py` compiles and executes the actual C interval helper, covering normal intervals, idle/full-load bounds, counter reset, skew tolerance, zero interval, and independent core inputs. It does not claim to execute the full FreeRTOS task warm-up or baseline publication path. `management_payload_budget_test.py` covers the expanded worst-case state response at 3,521/3,800 bytes. The USB profile was reconfigured with its correct `build-usb/sdkconfig`; targeted compilation of the final `telemetry.c`, `telemetry_math.c`, `management.c`, `main.c`, and `link.c` objects then succeeded. The earlier console-guard failure came from a stale `project_description.json` pointing at the repository-level sdkconfig. The final ELF link was not retried because of the known Windows application-control linker restriction; no flash, COM4, or hardware test was performed. Temperature, CPU response, and memory values therefore still require real-device verification.
