#include "telemetry.h"
#include "telemetry_math.h"

#include <string.h>

#include "driver/temperature_sensor.h"
#include "esp_err.h"
#include "esp_heap_caps.h"
#include "esp_log.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "freertos/portmacro.h"

static const char *TAG = "telemetry";
static u2_telemetry_sample sample;
static portMUX_TYPE sample_lock = portMUX_INITIALIZER_UNLOCKED;
static TaskHandle_t task_handle;

static void reason_copy(char *dst, size_t size, const char *reason) {
    if (!reason)
        reason = "unknown";
    strlcpy(dst, reason, size);
}

static void sample_once(uint64_t now_us, uint64_t *previous_idle, uint64_t *previous_time,
                        bool *have_baseline, temperature_sensor_handle_t sensor,
                        bool sensor_ready) {
    u2_telemetry_sample next = {0};
    next.sampled_at_ms = now_us / 1000;
    next.cpu_core_count = U2_TELEMETRY_CORE_COUNT;

#if CONFIG_FREERTOS_GENERATE_RUN_TIME_STATS && !CONFIG_FREERTOS_SMP
    bool cpu_ok = true;
    bool counter_reset = false;
    if (!*have_baseline) {
        for (int core = 0; core < U2_TELEMETRY_CORE_COUNT; core++)
            previous_idle[core] = (uint64_t)ulTaskGetIdleRunTimeCounterForCore(core);
        *previous_time = now_us;
        *have_baseline = true;
        cpu_ok = false;
        reason_copy(next.cpu_reason, sizeof(next.cpu_reason), "warming_up");
    } else {
        uint64_t elapsed = now_us - *previous_time;
        if (!elapsed) {
            cpu_ok = false;
            reason_copy(next.cpu_reason, sizeof(next.cpu_reason), "runtime_interval_invalid");
        }
        float sum = 0;
        for (int core = 0; core < U2_TELEMETRY_CORE_COUNT; core++) {
            uint64_t idle = (uint64_t)ulTaskGetIdleRunTimeCounterForCore(core);
            uint64_t idle_delta = 0;
            bool reset = !u2_telemetry_counter_delta(idle, previous_idle[core], &idle_delta);
            previous_idle[core] = idle;
            if (reset) {
                next.cpu_percent[core] = 0;
                cpu_ok = false;
                counter_reset = true;
                continue;
            }
            /* Each core counter is read a few microseconds apart. Treat that
             * bounded read skew as idle time rather than a false reset. */
            float load = 0;
            if (!u2_telemetry_cpu_load(idle_delta, elapsed, &load)) {
                next.cpu_percent[core] = 0;
                cpu_ok = false;
                counter_reset = true;
                continue;
            }
            next.cpu_percent[core] = load;
            sum += load;
        }
        if (cpu_ok) {
            next.cpu_average_percent = sum / (float)U2_TELEMETRY_CORE_COUNT;
            next.cpu_valid = true;
            reason_copy(next.cpu_reason, sizeof(next.cpu_reason), "");
        } else {
            reason_copy(next.cpu_reason, sizeof(next.cpu_reason),
                        counter_reset ? "runtime_counter_reset" : "runtime_interval_invalid");
        }
    }
    *previous_time = now_us;
    *have_baseline = true;
#else
    (void)previous_idle;
    (void)previous_time;
    (void)have_baseline;
#if CONFIG_FREERTOS_SMP
    reason_copy(next.cpu_reason, sizeof(next.cpu_reason), "smp_runtime_api_unavailable");
#else
    reason_copy(next.cpu_reason, sizeof(next.cpu_reason), "runtime_stats_disabled");
#endif
#endif

    size_t internal_total = heap_caps_get_total_size(MALLOC_CAP_INTERNAL);
    size_t internal_free = heap_caps_get_free_size(MALLOC_CAP_INTERNAL);
    size_t psram_total = heap_caps_get_total_size(MALLOC_CAP_SPIRAM);
    size_t psram_free = heap_caps_get_free_size(MALLOC_CAP_SPIRAM);
    if (internal_total && internal_free <= internal_total) {
        next.internal_total_bytes = (uint32_t)internal_total;
        next.internal_free_bytes = (uint32_t)internal_free;
    }
    if (psram_total && psram_free <= psram_total) {
        next.psram_total_bytes = (uint32_t)psram_total;
        next.psram_free_bytes = (uint32_t)psram_free;
    }
    next.internal_valid = next.internal_total_bytes != 0;
    next.psram_valid = next.psram_total_bytes != 0;
    next.memory_valid = next.internal_valid && next.psram_valid;
    reason_copy(next.memory_reason, sizeof(next.memory_reason),
                next.memory_valid ? "" : (!next.internal_valid ? "internal_memory_unavailable"
                                                               : "psram_unavailable"));

    float celsius = 0;
    if (sensor_ready && sensor && temperature_sensor_get_celsius(sensor, &celsius) == ESP_OK &&
        celsius > -100.0f && celsius < 200.0f) {
        next.temperature_celsius = celsius;
        next.temperature_valid = true;
        reason_copy(next.temperature_reason, sizeof(next.temperature_reason), "");
    } else {
        reason_copy(next.temperature_reason, sizeof(next.temperature_reason),
                    sensor_ready ? "sensor_read_failed" : "sensor_unavailable");
    }

    portENTER_CRITICAL(&sample_lock);
    sample = next;
    portEXIT_CRITICAL(&sample_lock);
}

static void telemetry_task(void *arg) {
    (void)arg;
    temperature_sensor_handle_t sensor = NULL;
    bool sensor_ready = false;
    temperature_sensor_config_t config = TEMPERATURE_SENSOR_CONFIG_DEFAULT(-10, 80);
    esp_err_t err = temperature_sensor_install(&config, &sensor);
    if (err == ESP_OK)
        err = temperature_sensor_enable(sensor);
    if (err == ESP_OK) {
        sensor_ready = true;
    } else {
        ESP_LOGW(TAG, "temperature sensor unavailable: %s", esp_err_to_name(err));
        if (sensor)
            temperature_sensor_uninstall(sensor);
        sensor = NULL;
    }

    uint64_t previous_idle[U2_TELEMETRY_CORE_COUNT] = {0};
    uint64_t previous_time = 0;
    bool have_baseline = false;
    for (;;) {
        uint64_t now = (uint64_t)esp_timer_get_time();
        sample_once(now, previous_idle, &previous_time, &have_baseline, sensor, sensor_ready);
        vTaskDelay(pdMS_TO_TICKS(1000));
    }
}

void u2_telemetry_init(void) {
    if (task_handle)
        return;
    memset(&sample, 0, sizeof(sample));
    sample.cpu_core_count = U2_TELEMETRY_CORE_COUNT;
    reason_copy(sample.cpu_reason, sizeof(sample.cpu_reason), "warming_up");
    reason_copy(sample.memory_reason, sizeof(sample.memory_reason), "warming_up");
    reason_copy(sample.temperature_reason, sizeof(sample.temperature_reason), "warming_up");
    configASSERT(xTaskCreate(telemetry_task, "telemetry", 4096, NULL, 4, &task_handle) == pdPASS);
}

void u2_telemetry_snapshot(u2_telemetry_sample *out) {
    if (!out)
        return;
    portENTER_CRITICAL(&sample_lock);
    *out = sample;
    portEXIT_CRITICAL(&sample_lock);
}
