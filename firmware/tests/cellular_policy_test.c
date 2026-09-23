#include <assert.h>
#include <stdio.h>
#include "cellular_policy.h"

static u2_cell_resources_t resources(void) {
    return (u2_cell_resources_t){.enabled = true, .uart_driver = true, .uart_wired = true,
                                 .rndis_driver = true, .usb_host_wired = true};
}

int main(void) {
    u2_cell_resources_t r = resources();
    r.pc_native_usb = true;
    u2_cell_resolution_t x = u2_cell_resolve(U2_CELL_TRANSPORT_AUTO, &r);
    assert(x.effective == U2_CELL_TRANSPORT_UART_PPP);
    assert(x.reason == U2_CELL_DOWNGRADE_PC_NATIVE_USB);
    x = u2_cell_resolve(U2_CELL_TRANSPORT_USB_RNDIS, &r);
    assert(x.effective == U2_CELL_TRANSPORT_UART_PPP);
    assert(x.reason == U2_CELL_DOWNGRADE_PC_NATIVE_USB);

    r.pc_native_usb = false;
    x = u2_cell_resolve(U2_CELL_TRANSPORT_AUTO, &r);
    assert(x.effective == U2_CELL_TRANSPORT_USB_RNDIS);
    assert(x.reason == U2_CELL_DOWNGRADE_NONE);
    r.usb_host_wired = false;
    x = u2_cell_resolve(U2_CELL_TRANSPORT_USB_RNDIS, &r);
    assert(x.effective == U2_CELL_TRANSPORT_UART_PPP);
    assert(x.reason == U2_CELL_DOWNGRADE_USB_HOST_UNWIRED);
    r.uart_wired = false;
    x = u2_cell_resolve(U2_CELL_TRANSPORT_USB_RNDIS, &r);
    assert(x.effective == U2_CELL_TRANSPORT_AUTO);
    assert(x.reason == U2_CELL_DOWNGRADE_USB_HOST_UNWIRED);
    x = u2_cell_resolve(U2_CELL_TRANSPORT_UART_PPP, &r);
    assert(x.effective == U2_CELL_TRANSPORT_AUTO);
    assert(x.reason == U2_CELL_DOWNGRADE_UART_UNWIRED);
    r.uart_driver = false;
    x = u2_cell_resolve(U2_CELL_TRANSPORT_UART_PPP, &r);
    assert(x.reason == U2_CELL_DOWNGRADE_UART_DRIVER_UNAVAILABLE);
    r.rndis_driver = false;
    x = u2_cell_resolve(U2_CELL_TRANSPORT_USB_RNDIS, &r);
    assert(x.reason == U2_CELL_DOWNGRADE_USB_DRIVER_UNAVAILABLE);

    u2_uplink_policy_state_t p = {.active = U2_UPLINK_NONE,
                                  .preferred_ready_since_ms = -1};
    assert(u2_uplink_select(&p, U2_UPLINK_WIFI_FIRST, false, true, 0, 15000) ==
           U2_UPLINK_CELLULAR);
    assert(u2_uplink_select(&p, U2_UPLINK_WIFI_FIRST, true, true, 1000, 15000) ==
           U2_UPLINK_CELLULAR);
    assert(u2_uplink_select(&p, U2_UPLINK_WIFI_FIRST, true, true, 15999, 15000) ==
           U2_UPLINK_CELLULAR);
    assert(u2_uplink_select(&p, U2_UPLINK_WIFI_FIRST, true, true, 16000, 15000) ==
           U2_UPLINK_WIFI);
    assert(u2_uplink_select(&p, U2_UPLINK_WIFI_FIRST, false, true, 16001, 15000) ==
           U2_UPLINK_CELLULAR);
    assert(u2_uplink_select(&p, U2_UPLINK_WIFI_ONLY, false, true, 16002, 15000) ==
           U2_UPLINK_NONE);
    p = (u2_uplink_policy_state_t){.active = U2_UPLINK_CELLULAR,
                                   .preferred_ready_since_ms = 100};
    assert(u2_uplink_select(&p, U2_UPLINK_WIFI_ONLY, true, true, 200, 15000) ==
           U2_UPLINK_WIFI);
    assert(!u2_uplink_requires_epoch(U2_UPLINK_CELLULAR, U2_UPLINK_CELLULAR,
                                     false, false));
    assert(u2_uplink_requires_epoch(U2_UPLINK_CELLULAR, U2_UPLINK_CELLULAR,
                                    true, false));
    assert(u2_uplink_requires_epoch(U2_UPLINK_CELLULAR, U2_UPLINK_WIFI,
                                    false, false));
    assert(u2_uplink_requires_epoch(U2_UPLINK_NONE, U2_UPLINK_NONE, false, true));
    assert(u2_network_snapshot_current(true, 7, 7));
    assert(!u2_network_snapshot_current(false, 7, 7));
    assert(!u2_network_snapshot_current(true, 7, 8));
    assert(u2_cellular_retry_delay_ms(0) == 1000);
    assert(u2_cellular_retry_delay_ms(1) == 1000);
    assert(u2_cellular_retry_delay_ms(2) == 2000);
    assert(u2_cellular_retry_delay_ms(6) == 32000);
    assert(u2_cellular_retry_delay_ms(100) == 32000);
    puts("cellular policy tests passed");
    return 0;
}
