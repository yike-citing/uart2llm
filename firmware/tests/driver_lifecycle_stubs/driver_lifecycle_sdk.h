#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

typedef int esp_err_t;
#define ESP_OK 0
#define ESP_FAIL 0x101
#define ESP_ERR_NO_MEM 0x102
#define ESP_ERR_INVALID_ARG 0x103
#define ESP_ERR_INVALID_STATE 0x104
#define ESP_ERR_NOT_SUPPORTED 0x106
#define ESP_ERR_TIMEOUT 0x107

typedef struct esp_netif esp_netif_t;
typedef struct {
    const char *if_key;
    const char *if_desc;
} esp_netif_inherent_config_t;
typedef struct {
    const esp_netif_inherent_config_t *base;
    const void *stack;
} esp_netif_config_t;
esp_netif_t *esp_netif_new(const esp_netif_config_t *config);
void esp_netif_destroy(esp_netif_t *netif);
esp_err_t esp_netif_attach(esp_netif_t *netif, void *glue);
#define ESP_NETIF_DEFAULT_PPP() ((esp_netif_config_t){0})
#define ESP_NETIF_INHERENT_DEFAULT_ETH() ((esp_netif_inherent_config_t){0})
#define ESP_NETIF_NETSTACK_DEFAULT_ETH ((const void *)1)

typedef struct cJSON cJSON;

typedef struct esp_modem_dce esp_modem_dce_t;
typedef enum {
    ESP_MODEM_DCE_GENERIC,
    ESP_MODEM_DCE_SIM7600,
    ESP_MODEM_DCE_SIM7070,
    ESP_MODEM_DCE_SIM7000,
    ESP_MODEM_DCE_BG96,
    ESP_MODEM_DCE_EC20,
    ESP_MODEM_DCE_SIM800,
    ESP_MODEM_DCE_SQNGM02S,
} esp_modem_dce_device_t;
typedef enum { ESP_MODEM_MODE_COMMAND, ESP_MODEM_MODE_DATA } esp_modem_dce_mode_t;
typedef enum { ESP_MODEM_FLOW_CONTROL_NONE, ESP_MODEM_FLOW_CONTROL_SW,
               ESP_MODEM_FLOW_CONTROL_HW } esp_modem_flow_ctrl_t;
typedef struct {
    struct {
        int port_num, tx_io_num, rx_io_num, rts_io_num, cts_io_num, baud_rate;
        esp_modem_flow_ctrl_t flow_control;
    } uart_config;
} esp_modem_dte_config_t;
typedef struct { const char *apn; } esp_modem_dce_config_t;
#define ESP_MODEM_DTE_DEFAULT_CONFIG() ((esp_modem_dte_config_t){0})
#define ESP_MODEM_DCE_DEFAULT_CONFIG(value) ((esp_modem_dce_config_t){.apn = (value)})
esp_modem_dce_t *esp_modem_new(const esp_modem_dte_config_t *dte,
                               const esp_modem_dce_config_t *config, esp_netif_t *netif);
esp_modem_dce_t *esp_modem_new_dev(esp_modem_dce_device_t type,
                                   const esp_modem_dte_config_t *dte,
                                   const esp_modem_dce_config_t *config, esp_netif_t *netif);
void esp_modem_destroy(esp_modem_dce_t *dce);
esp_err_t esp_modem_set_mode(esp_modem_dce_t *dce, esp_modem_dce_mode_t mode);
esp_err_t esp_modem_set_flow_control(esp_modem_dce_t *dce, int dce_flow, int dte_flow);

typedef struct iot_eth_driver {
    esp_err_t (*deinit)(struct iot_eth_driver *driver);
} iot_eth_driver_t;
typedef void *iot_eth_handle_t;
typedef void *iot_eth_netif_glue_handle_t;
typedef struct {
    iot_eth_driver_t *driver;
    void *stack_input;
} iot_eth_config_t;
esp_err_t iot_eth_install(const iot_eth_config_t *config, iot_eth_handle_t *handle);
esp_err_t iot_eth_uninstall(iot_eth_handle_t handle);
esp_err_t iot_eth_start(iot_eth_handle_t handle);
esp_err_t iot_eth_stop(iot_eth_handle_t handle);
iot_eth_netif_glue_handle_t iot_eth_new_netif_glue(iot_eth_handle_t handle);
esp_err_t iot_eth_del_netif_glue(iot_eth_netif_glue_handle_t glue);

typedef struct {
    unsigned match_flags;
    uint16_t idVendor;
    uint16_t idProduct;
} usb_device_match_id_t;
#define USB_DEVICE_ID_MATCH_VENDOR 1U
#define USB_DEVICE_ID_MATCH_PRODUCT 2U
#define USB_DEVICE_VENDOR_ANY 0U
#define USB_DEVICE_PRODUCT_ANY 0U
typedef struct { const usb_device_match_id_t *match_id_list; } iot_usbh_rndis_config_t;
esp_err_t iot_eth_new_usb_rndis(const iot_usbh_rndis_config_t *config,
                                iot_eth_driver_t **driver);

typedef struct {
    int task_stack_size, task_priority, task_coreid;
    bool skip_init_usb_host_driver;
} usbh_cdc_driver_config_t;
esp_err_t usbh_cdc_driver_install(const usbh_cdc_driver_config_t *config);
esp_err_t usbh_cdc_driver_uninstall(void);

typedef struct { int token; } StaticSemaphore_t;
typedef StaticSemaphore_t *SemaphoreHandle_t;
typedef void (*TaskFunction_t)(void *);
typedef int BaseType_t;
typedef unsigned TickType_t;
#define pdTRUE 1
#define pdFALSE 0
#define pdPASS 1
#define pdMS_TO_TICKS(value) ((TickType_t)(value))
SemaphoreHandle_t xSemaphoreCreateBinaryStatic(StaticSemaphore_t *storage);
BaseType_t xSemaphoreTake(SemaphoreHandle_t semaphore, TickType_t ticks);
BaseType_t xSemaphoreGive(SemaphoreHandle_t semaphore);
BaseType_t xTaskCreate(TaskFunction_t task, const char *name, unsigned stack,
                       void *arg, unsigned priority, void *handle);
void vTaskDelete(void *task);
void taskYIELD(void);

typedef struct {
    uint64_t pin_bit_mask;
    int mode;
} gpio_config_t;
#define GPIO_MODE_OUTPUT 1
esp_err_t gpio_config(const gpio_config_t *config);
esp_err_t gpio_set_level(int gpio, int level);
