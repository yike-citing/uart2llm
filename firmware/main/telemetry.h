#pragma once

#include <stdbool.h>
#include <stdint.h>
#include "freertos/FreeRTOS.h"
#include "soc/soc_caps.h"

#ifdef CONFIG_FREERTOS_NUMBER_OF_CORES
#define U2_TELEMETRY_CORE_COUNT CONFIG_FREERTOS_NUMBER_OF_CORES
#else
#define U2_TELEMETRY_CORE_COUNT SOC_CPU_CORES_NUM
#endif

/* A fixed-size, lock-protected sample.  RPC serialization only copies this
 * struct; it never performs a sensor read or allocates a sampling buffer. */
typedef struct {
    uint64_t sampled_at_ms;
    bool cpu_valid;
    float cpu_average_percent;
    float cpu_percent[U2_TELEMETRY_CORE_COUNT];
    uint8_t cpu_core_count;
    char cpu_reason[32];
    bool internal_valid;
    bool psram_valid;
    bool memory_valid;
    uint32_t internal_total_bytes;
    uint32_t internal_free_bytes;
    uint32_t psram_total_bytes;
    uint32_t psram_free_bytes;
    char memory_reason[32];
    bool temperature_valid;
    float temperature_celsius;
    char temperature_reason[40];
} u2_telemetry_sample;

void u2_telemetry_init(void);
void u2_telemetry_snapshot(u2_telemetry_sample *out);
