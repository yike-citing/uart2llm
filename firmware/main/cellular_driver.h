#pragma once

#include <stdbool.h>
#include "esp_err.h"
#include "esp_netif.h"

esp_err_t u2_cellular_ppp_start(const char *apn, esp_netif_t **out_netif);
esp_err_t u2_cellular_ppp_stop(esp_netif_t *netif);
esp_err_t u2_cellular_rndis_start(esp_netif_t **out_netif);
esp_err_t u2_cellular_rndis_stop(esp_netif_t *netif);
bool u2_cellular_rndis_cleanup_retryable(void);
