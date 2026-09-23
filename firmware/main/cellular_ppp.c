#include "cellular_driver.h"
#include "cellular.h"

#if CONFIG_U2_CELLULAR_UART_PPP_DRIVER
#include "esp_modem_api.h"
#include "esp_modem_config.h"
#include "esp_modem_dce_config.h"
#include "esp_netif_defaults.h"

static esp_modem_dce_t *dce;
static esp_netif_t *owned_netif;

esp_err_t u2_cellular_ppp_start(const char *apn, esp_netif_t **out_netif) {
    if (!out_netif)
        return ESP_ERR_INVALID_ARG;
    *out_netif = NULL;
    if (!apn)
        return ESP_ERR_INVALID_ARG;
#if !CONFIG_U2_CELLULAR_UART_WIRED
    return ESP_ERR_NOT_SUPPORTED;
#endif
    if (dce || owned_netif)
        return ESP_ERR_INVALID_STATE;
    esp_netif_config_t netif_config = ESP_NETIF_DEFAULT_PPP();
    esp_netif_t *netif = esp_netif_new(&netif_config);
    if (!netif)
        return ESP_ERR_NO_MEM;
    esp_modem_dte_config_t dte = ESP_MODEM_DTE_DEFAULT_CONFIG();
    dte.uart_config.port_num = CONFIG_U2_CELLULAR_UART_NUM;
    dte.uart_config.tx_io_num = CONFIG_U2_CELLULAR_UART_TX;
    dte.uart_config.rx_io_num = CONFIG_U2_CELLULAR_UART_RX;
    dte.uart_config.rts_io_num = CONFIG_U2_CELLULAR_UART_RTS;
    dte.uart_config.cts_io_num = CONFIG_U2_CELLULAR_UART_CTS;
    dte.uart_config.baud_rate = CONFIG_U2_CELLULAR_UART_BAUD;
    dte.uart_config.flow_control = CONFIG_U2_CELLULAR_UART_RTS >= 0 &&
                                           CONFIG_U2_CELLULAR_UART_CTS >= 0
                                       ? ESP_MODEM_FLOW_CONTROL_HW
                                       : ESP_MODEM_FLOW_CONTROL_NONE;
    esp_modem_dce_config_t modem = ESP_MODEM_DCE_DEFAULT_CONFIG(apn);
    dce = CONFIG_U2_CELLULAR_MODEM_TYPE == ESP_MODEM_DCE_GENERIC
              ? esp_modem_new(&dte, &modem, netif)
              : esp_modem_new_dev((esp_modem_dce_device_t)CONFIG_U2_CELLULAR_MODEM_TYPE, &dte,
                                  &modem, netif);
    if (!dce) {
        esp_netif_destroy(netif);
        return ESP_FAIL;
    }
    if (dte.uart_config.flow_control == ESP_MODEM_FLOW_CONTROL_HW &&
        esp_modem_set_flow_control(dce, 2, 2) != ESP_OK) {
        esp_modem_destroy(dce);
        dce = NULL;
        esp_netif_destroy(netif);
        return ESP_FAIL;
    }
    if (esp_modem_set_mode(dce, ESP_MODEM_MODE_DATA) != ESP_OK) {
        esp_modem_destroy(dce);
        dce = NULL;
        esp_netif_destroy(netif);
        return ESP_FAIL;
    }
    owned_netif = netif;
    *out_netif = netif;
    return ESP_OK;
}

esp_err_t u2_cellular_ppp_stop(esp_netif_t *netif) {
    if (!dce && !owned_netif)
        return ESP_OK;
    if (!netif || netif != owned_netif || !dce)
        return ESP_ERR_INVALID_ARG;

    // DATA->COMMAND stops PPP before AT command-mode negotiation. A modem that
    // no longer answers may fail that negotiation, but destroy still owns and
    // releases the DCE/DTE event handlers and UART resources.
    (void)esp_modem_set_mode(dce, ESP_MODEM_MODE_COMMAND);
    esp_modem_destroy(dce);
    dce = NULL;
    esp_netif_destroy(owned_netif);
    owned_netif = NULL;
    return ESP_OK;
}
#else
esp_err_t u2_cellular_ppp_start(const char *apn, esp_netif_t **out_netif) {
    if (!out_netif)
        return ESP_ERR_INVALID_ARG;
    *out_netif = NULL;
    return ESP_ERR_NOT_SUPPORTED;
}
esp_err_t u2_cellular_ppp_stop(esp_netif_t *netif) { return ESP_OK; }
#endif
