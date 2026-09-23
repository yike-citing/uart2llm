#include <assert.h>
#include <stdint.h>
#include "../main/telemetry_math.h"

int main(void) {
    uint64_t delta;
    float load;
    assert(u2_telemetry_counter_delta(1100, 1000, &delta) && delta == 100);
    assert(!u2_telemetry_counter_delta(10, UINT64_MAX - 15, &delta) && delta == 0);
    assert(!u2_telemetry_cpu_load(1, 0, &load));
    assert(u2_telemetry_cpu_load(0, 1000000, &load) && load == 100.0f);
    assert(u2_telemetry_cpu_load(1000000, 1000000, &load) && load == 0.0f);
    assert(u2_telemetry_cpu_load(1000005, 1000000, &load) && load == 0.0f);
    assert(!u2_telemetry_cpu_load(1020000, 1000000, &load));
    /* Two independent cores retain their own baselines; each interval is
     * evaluated against the corresponding counter and elapsed time. */
    uint64_t core0 = 1000, core1 = 2000;
    assert(u2_telemetry_counter_delta(core0 + 500, core0, &delta) && delta == 500);
    assert(u2_telemetry_counter_delta(core1 + 250, core1, &delta) && delta == 250);
    return 0;
}
