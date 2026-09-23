#pragma once

#include <stdbool.h>
#include <stdint.h>

typedef enum {
    U2_CELL_TRANSPORT_AUTO,
    U2_CELL_TRANSPORT_UART_PPP,
    U2_CELL_TRANSPORT_USB_RNDIS,
} u2_cell_transport_t;

typedef enum {
    U2_CELL_DOWNGRADE_NONE,
    U2_CELL_DOWNGRADE_PC_NATIVE_USB,
    U2_CELL_DOWNGRADE_USB_CONSOLE_RESERVED,
    U2_CELL_DOWNGRADE_USB_DRIVER_UNAVAILABLE,
    U2_CELL_DOWNGRADE_USB_HOST_UNWIRED,
    U2_CELL_DOWNGRADE_UART_DRIVER_UNAVAILABLE,
    U2_CELL_DOWNGRADE_UART_UNWIRED,
} u2_cell_downgrade_t;

typedef enum {
    U2_UPLINK_WIFI_ONLY,
    U2_UPLINK_WIFI_FIRST,
    U2_UPLINK_CELLULAR_FIRST,
    U2_UPLINK_CELLULAR_ONLY,
} u2_uplink_preference_t;

typedef enum {
    U2_UPLINK_NONE,
    U2_UPLINK_WIFI,
    U2_UPLINK_CELLULAR,
} u2_uplink_t;

typedef struct {
    bool enabled;
    bool pc_native_usb;
    bool usb_console_reserved;
    bool uart_driver;
    bool uart_wired;
    bool rndis_driver;
    bool usb_host_wired;
} u2_cell_resources_t;

typedef struct {
    u2_cell_transport_t effective;
    u2_cell_downgrade_t reason;
} u2_cell_resolution_t;

typedef struct {
    u2_uplink_t active;
    int64_t preferred_ready_since_ms;
} u2_uplink_policy_state_t;

u2_cell_resolution_t u2_cell_resolve(u2_cell_transport_t desired,
                                     const u2_cell_resources_t *resources);
u2_uplink_t u2_uplink_select(u2_uplink_policy_state_t *state,
                             u2_uplink_preference_t preference, bool wifi_ready,
                             bool cellular_ready, int64_t now_ms, int64_t failback_ms);
bool u2_uplink_requires_epoch(u2_uplink_t active, u2_uplink_t selected,
                              bool active_route_changed, bool force_reset);
bool u2_network_snapshot_current(bool ready, uint32_t observed_epoch,
                                 uint32_t current_epoch);
uint32_t u2_cellular_retry_delay_ms(unsigned failures);
const char *u2_cell_transport_name(u2_cell_transport_t value);
const char *u2_cell_downgrade_name(u2_cell_downgrade_t value);
const char *u2_uplink_name(u2_uplink_t value);
