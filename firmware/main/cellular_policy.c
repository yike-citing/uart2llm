#include "cellular_policy.h"

static bool allowed(u2_uplink_preference_t preference, u2_uplink_t uplink) {
    if (uplink == U2_UPLINK_WIFI)
        return preference != U2_UPLINK_CELLULAR_ONLY;
    if (uplink == U2_UPLINK_CELLULAR)
        return preference != U2_UPLINK_WIFI_ONLY;
    return false;
}

u2_cell_resolution_t u2_cell_resolve(u2_cell_transport_t desired,
                                     const u2_cell_resources_t *r) {
    u2_cell_resolution_t result = {.effective = U2_CELL_TRANSPORT_AUTO,
                                   .reason = U2_CELL_DOWNGRADE_NONE};
    if (!r || !r->enabled)
        return result;
    bool usb_blocked = r->pc_native_usb || r->usb_console_reserved;
    bool usb_ready = r->rndis_driver && r->usb_host_wired && !usb_blocked;
    bool uart_ready = r->uart_driver && r->uart_wired;
    if (desired != U2_CELL_TRANSPORT_UART_PPP && usb_ready) {
        result.effective = U2_CELL_TRANSPORT_USB_RNDIS;
        return result;
    }
    if (desired != U2_CELL_TRANSPORT_UART_PPP) {
        if (r->pc_native_usb)
            result.reason = U2_CELL_DOWNGRADE_PC_NATIVE_USB;
        else if (r->usb_console_reserved)
            result.reason = U2_CELL_DOWNGRADE_USB_CONSOLE_RESERVED;
        else if (!r->rndis_driver)
            result.reason = U2_CELL_DOWNGRADE_USB_DRIVER_UNAVAILABLE;
        else
            result.reason = U2_CELL_DOWNGRADE_USB_HOST_UNWIRED;
    }
    if (uart_ready) {
        result.effective = U2_CELL_TRANSPORT_UART_PPP;
        return result;
    }
    if (result.reason == U2_CELL_DOWNGRADE_NONE)
        result.reason = r->uart_driver ? U2_CELL_DOWNGRADE_UART_UNWIRED
                                       : U2_CELL_DOWNGRADE_UART_DRIVER_UNAVAILABLE;
    return result;
}

u2_uplink_t u2_uplink_select(u2_uplink_policy_state_t *state,
                             u2_uplink_preference_t preference, bool wifi_ready,
                             bool cellular_ready, int64_t now_ms, int64_t failback_ms) {
    bool ready[3] = {false, wifi_ready, cellular_ready};
    u2_uplink_t preferred = preference == U2_UPLINK_CELLULAR_FIRST ||
                                    preference == U2_UPLINK_CELLULAR_ONLY
                                ? U2_UPLINK_CELLULAR
                                : U2_UPLINK_WIFI;
    u2_uplink_t fallback = preferred == U2_UPLINK_WIFI ? U2_UPLINK_CELLULAR : U2_UPLINK_WIFI;
    if (state->active != U2_UPLINK_NONE && !allowed(preference, state->active)) {
        state->active = U2_UPLINK_NONE;
        state->preferred_ready_since_ms = -1;
    }
    if (!allowed(preference, preferred) || !ready[preferred]) {
        state->preferred_ready_since_ms = -1;
        preferred = allowed(preference, fallback) && ready[fallback] ? fallback : U2_UPLINK_NONE;
    } else if (state->active != preferred && state->active != U2_UPLINK_NONE &&
               ready[state->active] && failback_ms > 0) {
        if (state->preferred_ready_since_ms < 0)
            state->preferred_ready_since_ms = now_ms;
        if (now_ms - state->preferred_ready_since_ms < failback_ms)
            preferred = state->active;
    } else {
        state->preferred_ready_since_ms = -1;
    }
    state->active = preferred;
    return preferred;
}

bool u2_uplink_requires_epoch(u2_uplink_t active, u2_uplink_t selected,
                              bool active_route_changed, bool force_reset) {
    return force_reset || active != selected ||
           (selected != U2_UPLINK_NONE && active_route_changed);
}

bool u2_network_snapshot_current(bool ready, uint32_t observed_epoch,
                                 uint32_t current_epoch) {
    return ready && observed_epoch == current_epoch;
}

uint32_t u2_cellular_retry_delay_ms(unsigned failures) {
    unsigned shift = failures > 5 ? 5 : failures > 0 ? failures - 1 : 0;
    return 1000U << shift;
}

const char *u2_cell_transport_name(u2_cell_transport_t value) {
    switch (value) {
    case U2_CELL_TRANSPORT_UART_PPP: return "uart_ppp";
    case U2_CELL_TRANSPORT_USB_RNDIS: return "usb_rndis";
    default: return "none";
    }
}

const char *u2_cell_downgrade_name(u2_cell_downgrade_t value) {
    switch (value) {
    case U2_CELL_DOWNGRADE_PC_NATIVE_USB: return "pc_native_usb";
    case U2_CELL_DOWNGRADE_USB_CONSOLE_RESERVED: return "usb_console_reserved";
    case U2_CELL_DOWNGRADE_USB_DRIVER_UNAVAILABLE: return "usb_driver_unavailable";
    case U2_CELL_DOWNGRADE_USB_HOST_UNWIRED: return "usb_host_unwired";
    case U2_CELL_DOWNGRADE_UART_DRIVER_UNAVAILABLE: return "uart_driver_unavailable";
    case U2_CELL_DOWNGRADE_UART_UNWIRED: return "uart_unwired";
    default: return "none";
    }
}

const char *u2_uplink_name(u2_uplink_t value) {
    switch (value) {
    case U2_UPLINK_WIFI: return "wifi";
    case U2_UPLINK_CELLULAR: return "cellular";
    default: return "none";
    }
}
