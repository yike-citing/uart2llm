#include "cellular_driver.h"
#include "cellular.h"

#if CONFIG_U2_CELLULAR_RNDIS_DRIVER
#include <stdatomic.h>
#include <stdlib.h>
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"
#include "freertos/task.h"
#include "iot_eth.h"
#include "iot_eth_netif_glue.h"
#include "iot_usbh_cdc.h"
#include "iot_usbh_rndis.h"
#include "esp_netif_defaults.h"
#include "driver/gpio.h"

static iot_eth_handle_t eth;
static iot_eth_netif_glue_handle_t glue;
static esp_netif_t *owned_netif;
static bool cdc_installed;
static bool eth_started;
static bool vbus_enabled;
#define TEARDOWN_TIMEOUT_MS 15000
static StaticSemaphore_t teardown_done_storage;
static SemaphoreHandle_t teardown_done;
static _Atomic bool teardown_running;
static _Atomic bool teardown_completed;
static _Atomic bool teardown_cancelled;
static _Atomic bool teardown_poisoned;
static _Atomic bool teardown_retryable;
static esp_err_t teardown_result;
static esp_err_t set_vbus(bool enabled) {
#if CONFIG_U2_CELLULAR_USB_HOST_WIRED
    gpio_config_t vbus = {.pin_bit_mask = 1ULL << CONFIG_U2_CELLULAR_USB_VBUS_ENABLE_GPIO,
                          .mode = GPIO_MODE_OUTPUT};
    esp_err_t err = gpio_config(&vbus);
    if (err == ESP_OK)
        err = gpio_set_level(CONFIG_U2_CELLULAR_USB_VBUS_ENABLE_GPIO,
                             enabled ? CONFIG_U2_CELLULAR_USB_VBUS_ENABLE_LEVEL
                                     : !CONFIG_U2_CELLULAR_USB_VBUS_ENABLE_LEVEL);
    if (err == ESP_OK)
        vbus_enabled = enabled;
    return err;
#else
    (void)enabled;
    return ESP_ERR_NOT_SUPPORTED;
#endif
}

static esp_err_t teardown_resources(void) {
    esp_err_t err;
    atomic_store(&teardown_retryable, true);
    if (atomic_load(&teardown_cancelled))
        return ESP_ERR_TIMEOUT;
    if (eth_started) {
        err = iot_eth_stop(eth);
        if (err != ESP_OK)
            return err;
        eth_started = false;
    }
    if (atomic_load(&teardown_cancelled))
        return ESP_ERR_TIMEOUT;
    if (glue) {
        err = iot_eth_del_netif_glue(glue);
        if (err != ESP_OK)
            return err;
        glue = NULL;
    }
    if (atomic_load(&teardown_cancelled))
        return ESP_ERR_TIMEOUT;
    if (eth) {
        // RNDIS deinit stops and joins its task before unregistering callbacks. If
        // unregister then fails, calling uninstall again can wait forever for a
        // task that has already exited.
        atomic_store(&teardown_retryable, false);
        err = iot_eth_uninstall(eth);
        if (err != ESP_OK)
            return err;
        eth = NULL;
        atomic_store(&teardown_retryable, true);
    }
    if (atomic_load(&teardown_cancelled))
        return ESP_ERR_TIMEOUT;
    if (cdc_installed) {
        err = usbh_cdc_driver_uninstall();
        if (err != ESP_OK)
            return err;
        cdc_installed = false;
    }
    if (atomic_load(&teardown_cancelled))
        return ESP_ERR_TIMEOUT;
    if (vbus_enabled) {
        atomic_store(&teardown_retryable, false);
        err = set_vbus(false);
        if (err != ESP_OK)
            return err;
    }
    return ESP_OK;
}

static void teardown_task(void *unused) {
    (void)unused;
    teardown_result = teardown_resources();
    atomic_store(&teardown_completed, true);
    xSemaphoreGive(teardown_done);
    atomic_store(&teardown_running, false);
    vTaskDelete(NULL);
}

static esp_err_t teardown(void) {
    if (atomic_load(&teardown_running))
        return ESP_ERR_INVALID_STATE;
    if (atomic_load(&teardown_poisoned) && atomic_load(&teardown_completed)) {
        if (teardown_result == ESP_OK)
            goto released;
        if (!atomic_load(&teardown_retryable))
            return teardown_result;
    }
    if (!teardown_done)
        teardown_done = xSemaphoreCreateBinaryStatic(&teardown_done_storage);
    if (!teardown_done)
        return ESP_ERR_NO_MEM;
    while (xSemaphoreTake(teardown_done, 0) == pdTRUE) {}
    atomic_store(&teardown_cancelled, false);
    atomic_store(&teardown_completed, false);
    atomic_store(&teardown_running, true);
    if (xTaskCreate(teardown_task, "cell_rndis_stop", 4096, NULL, 5, NULL) != pdPASS) {
        atomic_store(&teardown_running, false);
        return ESP_ERR_NO_MEM;
    }
    if (xSemaphoreTake(teardown_done, pdMS_TO_TICKS(TEARDOWN_TIMEOUT_MS)) != pdTRUE) {
        atomic_store(&teardown_cancelled, true);
        atomic_store(&teardown_poisoned, true);
        // The teardown task may finish later, but only a subsequent successful stop may
        // destroy the published netif. The caller must treat it as unusable after timeout.
        return ESP_ERR_TIMEOUT;
    }
    while (atomic_load(&teardown_running))
        taskYIELD();
    if (teardown_result != ESP_OK)
        return teardown_result;
released:
    if (owned_netif) {
        esp_netif_destroy(owned_netif);
        owned_netif = NULL;
    }
    atomic_store(&teardown_poisoned, false);
    return ESP_OK;
}

esp_err_t u2_cellular_rndis_start(esp_netif_t **out_netif) {
    if (!out_netif)
        return ESP_ERR_INVALID_ARG;
    *out_netif = NULL;
#if !CONFIG_U2_CELLULAR_USB_HOST_WIRED
    return ESP_ERR_NOT_SUPPORTED;
#endif
    if (atomic_load(&teardown_poisoned) || atomic_load(&teardown_running))
        return ESP_ERR_INVALID_STATE;
    if (eth || glue || owned_netif || cdc_installed || vbus_enabled) {
        esp_err_t cleanup = teardown();
        if (cleanup != ESP_OK) {
            *out_netif = owned_netif;
            return cleanup;
        }
    }

    esp_netif_inherent_config_t inherent = ESP_NETIF_INHERENT_DEFAULT_ETH();
    inherent.if_key = "CELL_RNDIS";
    inherent.if_desc = "cellular-rndis";
    esp_netif_config_t netif_config = {.base = &inherent,
                                       .stack = ESP_NETIF_NETSTACK_DEFAULT_ETH};
    owned_netif = esp_netif_new(&netif_config);
    if (!owned_netif)
        return ESP_ERR_NO_MEM;

    esp_err_t err = set_vbus(true);
    if (err != ESP_OK)
        goto fail;
    usbh_cdc_driver_config_t cdc_config = {
        .task_stack_size = 4096,
        .task_priority = 5,
        .task_coreid = 0,
        .skip_init_usb_host_driver = false,
    };
    err = usbh_cdc_driver_install(&cdc_config);
    if (err != ESP_OK)
        goto fail;
    cdc_installed = true;

    static const usb_device_match_id_t matches[] = {
        {.match_flags = USB_DEVICE_ID_MATCH_VENDOR | USB_DEVICE_ID_MATCH_PRODUCT,
         .idVendor = USB_DEVICE_VENDOR_ANY,
         .idProduct = USB_DEVICE_PRODUCT_ANY},
        {0},
    };
    iot_eth_driver_t *driver = NULL;
    iot_usbh_rndis_config_t rndis = {.match_id_list = matches};
    err = iot_eth_new_usb_rndis(&rndis, &driver);
    if (err != ESP_OK)
        goto fail;
    iot_eth_config_t eth_config = {.driver = driver, .stack_input = NULL};
    err = iot_eth_install(&eth_config, &eth);
    if (err != ESP_OK) {
        free(driver);
        goto fail;
    }

    glue = iot_eth_new_netif_glue(eth);
    if (!glue) {
        err = ESP_ERR_NO_MEM;
        goto fail;
    }
    err = esp_netif_attach(owned_netif, glue);
    if (err != ESP_OK)
        goto fail;
    err = iot_eth_start(eth);
    if (err != ESP_OK)
        goto fail;
    eth_started = true;
    *out_netif = owned_netif;
    return ESP_OK;

fail: {
        esp_err_t cleanup = teardown();
        if (cleanup != ESP_OK)
            *out_netif = owned_netif;
        return cleanup == ESP_OK ? err : cleanup;
    }
}

esp_err_t u2_cellular_rndis_stop(esp_netif_t *netif) {
    if (!eth && !glue && !owned_netif && !cdc_installed && !vbus_enabled)
        return ESP_OK;
    if (!netif || netif != owned_netif)
        return ESP_ERR_INVALID_ARG;
    esp_err_t err = teardown();
    atomic_store(&teardown_poisoned, err != ESP_OK);
    return err;
}
bool u2_cellular_rndis_cleanup_retryable(void) {
    return atomic_load(&teardown_retryable) || atomic_load(&teardown_running);
}
#else
esp_err_t u2_cellular_rndis_start(esp_netif_t **out_netif) {
    if (!out_netif)
        return ESP_ERR_INVALID_ARG;
    *out_netif = NULL;
    return ESP_ERR_NOT_SUPPORTED;
}
esp_err_t u2_cellular_rndis_stop(esp_netif_t *netif) { return ESP_OK; }
bool u2_cellular_rndis_cleanup_retryable(void) { return false; }
#endif
