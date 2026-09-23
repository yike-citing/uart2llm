#include "telemetry_math.h"

bool u2_telemetry_counter_delta(uint64_t current, uint64_t previous, uint64_t *delta) {
    if (!delta || current < previous) {
        if (delta)
            *delta = 0;
        return false;
    }
    *delta = current - previous;
    return true;
}

bool u2_telemetry_cpu_load(uint64_t idle_delta, uint64_t elapsed_us, float *load_percent) {
    if (!load_percent || !elapsed_us || idle_delta > elapsed_us + 10000) {
        if (load_percent)
            *load_percent = 0;
        return false;
    }
    if (idle_delta > elapsed_us)
        idle_delta = elapsed_us;
    float load = 100.0f - ((float)idle_delta * 100.0f / (float)elapsed_us);
    if (load < 0)
        load = 0;
    if (load > 100)
        load = 100;
    *load_percent = load;
    return true;
}
