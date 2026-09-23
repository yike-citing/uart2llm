#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include "driver_lifecycle_sdk.h"
#include "cellular_driver.h"

struct esp_netif { bool destroyed; };
struct esp_modem_dce { bool destroyed; };

static bool fail_command_mode;
static int netif_destroy_count;
static int modem_destroy_count;

esp_netif_t *esp_netif_new(const esp_netif_config_t *config) {
    (void)config;
    return calloc(1, sizeof(esp_netif_t));
}
void esp_netif_destroy(esp_netif_t *netif) {
    assert(netif && !netif->destroyed);
    netif->destroyed = true;
    netif_destroy_count++;
}
esp_err_t esp_netif_attach(esp_netif_t *netif, void *glue) {
    (void)netif; (void)glue;
    return ESP_OK;
}
esp_modem_dce_t *esp_modem_new(const esp_modem_dte_config_t *dte,
                               const esp_modem_dce_config_t *config, esp_netif_t *netif) {
    (void)dte; (void)config; (void)netif;
    return calloc(1, sizeof(esp_modem_dce_t));
}
esp_modem_dce_t *esp_modem_new_dev(esp_modem_dce_device_t type,
                                   const esp_modem_dte_config_t *dte,
                                   const esp_modem_dce_config_t *config, esp_netif_t *netif) {
    (void)type;
    return esp_modem_new(dte, config, netif);
}
void esp_modem_destroy(esp_modem_dce_t *dce) {
    assert(dce && !dce->destroyed);
    dce->destroyed = true;
    modem_destroy_count++;
}
esp_err_t esp_modem_set_mode(esp_modem_dce_t *dce, esp_modem_dce_mode_t mode) {
    assert(dce && !dce->destroyed);
    return mode == ESP_MODEM_MODE_COMMAND && fail_command_mode ? ESP_FAIL : ESP_OK;
}
esp_err_t esp_modem_set_flow_control(esp_modem_dce_t *dce, int dce_flow, int dte_flow) {
    (void)dce; (void)dce_flow; (void)dte_flow;
    return ESP_OK;
}

int main(void) {
#ifdef TEST_UNWIRED
    esp_netif_t *netif = (esp_netif_t *)(uintptr_t)1;
    assert(u2_cellular_ppp_start("internet", &netif) == ESP_ERR_NOT_SUPPORTED);
    assert(netif == NULL);
    assert(u2_cellular_ppp_stop(NULL) == ESP_OK);
    puts("PPP unwired capability test passed");
    return 0;
#else
    esp_netif_t *netif = (esp_netif_t *)(uintptr_t)1;
    assert(u2_cellular_ppp_start("internet", &netif) == ESP_OK);
    assert(netif && !netif->destroyed);

    fail_command_mode = true;
    assert(u2_cellular_ppp_stop(netif) == ESP_OK);
    assert(netif->destroyed);
    assert(netif_destroy_count == 1 && modem_destroy_count == 1);

    fail_command_mode = false;
    esp_netif_t *replacement = (esp_netif_t *)(uintptr_t)1;
    assert(u2_cellular_ppp_start("", &replacement) == ESP_OK);
    assert(replacement != NULL);
    assert(u2_cellular_ppp_stop(replacement) == ESP_OK);
    puts("PPP driver lifecycle fault tests passed");
    return 0;
#endif
}
