#pragma once

#include <stdbool.h>
#include <stdint.h>

bool u2_telemetry_counter_delta(uint64_t current, uint64_t previous, uint64_t *delta);
bool u2_telemetry_cpu_load(uint64_t idle_delta, uint64_t elapsed_us, float *load_percent);
