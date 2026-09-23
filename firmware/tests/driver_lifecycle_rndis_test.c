#include <assert.h>
#include <pthread.h>
#include <sched.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include "driver_lifecycle_sdk.h"
#include "cellular_driver.h"

struct esp_netif { bool destroyed; };
typedef struct { iot_eth_driver_t *driver; } fake_eth_t;

static bool fail_eth_stop, fail_glue_delete, fail_eth_uninstall, fail_cdc_uninstall;
static bool delay_next_task;
static bool delay_in_uninstall;
static TaskFunction_t pending_task;
static void *pending_arg;
static int netif_destroy_count;
static int eth_uninstall_calls;
static bool eth_uninstall_terminal;
static atomic_bool eth_uninstall_entered;
static atomic_bool release_eth_uninstall;
static atomic_bool background_done;
static TaskFunction_t background_task;
static void *background_arg;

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
    assert(netif && glue);
    return ESP_OK;
}
esp_err_t iot_eth_new_usb_rndis(const iot_usbh_rndis_config_t *config,
                                iot_eth_driver_t **driver) {
    assert(config && config->match_id_list && driver);
    *driver = calloc(1, sizeof(iot_eth_driver_t));
    return *driver ? ESP_OK : ESP_ERR_NO_MEM;
}
esp_err_t iot_eth_install(const iot_eth_config_t *config, iot_eth_handle_t *handle) {
    fake_eth_t *eth = calloc(1, sizeof(*eth));
    assert(config && config->driver && handle);
    if (!eth) return ESP_ERR_NO_MEM;
    eth->driver = config->driver;
    *handle = eth;
    return ESP_OK;
}
esp_err_t iot_eth_start(iot_eth_handle_t handle) {
    assert(handle);
    return ESP_OK;
}
esp_err_t iot_eth_stop(iot_eth_handle_t handle) {
    assert(handle);
    return fail_eth_stop ? ESP_FAIL : ESP_OK;
}
esp_err_t iot_eth_uninstall(iot_eth_handle_t handle) {
    fake_eth_t *eth = handle;
    assert(eth);
    eth_uninstall_calls++;
    assert(!eth_uninstall_terminal);
    if (delay_in_uninstall) {
        atomic_store(&eth_uninstall_entered, true);
        while (!atomic_load(&release_eth_uninstall))
            sched_yield();
    }
    if (fail_eth_uninstall) {
        // Match the SDK ordering: the RNDIS task has already exited before a
        // later callback-unregister failure is returned.
        eth_uninstall_terminal = true;
        return ESP_FAIL;
    }
    free(eth->driver);
    free(eth);
    return ESP_OK;
}
iot_eth_netif_glue_handle_t iot_eth_new_netif_glue(iot_eth_handle_t handle) {
    assert(handle);
    return malloc(1);
}
esp_err_t iot_eth_del_netif_glue(iot_eth_netif_glue_handle_t glue) {
    assert(glue);
    if (fail_glue_delete) return ESP_FAIL;
    free(glue);
    return ESP_OK;
}
esp_err_t usbh_cdc_driver_install(const usbh_cdc_driver_config_t *config) {
    assert(config && !config->skip_init_usb_host_driver);
    return ESP_OK;
}
esp_err_t usbh_cdc_driver_uninstall(void) {
    return fail_cdc_uninstall ? ESP_FAIL : ESP_OK;
}
esp_err_t gpio_config(const gpio_config_t *config) {
    assert(config && config->pin_bit_mask);
    return ESP_OK;
}
esp_err_t gpio_set_level(int gpio, int level) {
    (void)gpio; (void)level;
    return ESP_OK;
}
SemaphoreHandle_t xSemaphoreCreateBinaryStatic(StaticSemaphore_t *storage) {
    storage->token = 0;
    return storage;
}
BaseType_t xSemaphoreTake(SemaphoreHandle_t semaphore, TickType_t ticks) {
    (void)ticks;
    if (!semaphore->token) return pdFALSE;
    semaphore->token = 0;
    return pdTRUE;
}
BaseType_t xSemaphoreGive(SemaphoreHandle_t semaphore) {
    semaphore->token = 1;
    return pdTRUE;
}
static void *run_background_task(void *unused) {
    (void)unused;
    background_task(background_arg);
    atomic_store(&background_done, true);
    return NULL;
}
BaseType_t xTaskCreate(TaskFunction_t task, const char *name, unsigned stack,
                       void *arg, unsigned priority, void *handle) {
    (void)name; (void)stack; (void)priority; (void)handle;
    if (delay_in_uninstall) {
        pthread_t thread;
        background_task = task;
        background_arg = arg;
        assert(pthread_create(&thread, NULL, run_background_task, NULL) == 0);
        pthread_detach(thread);
        while (!atomic_load(&eth_uninstall_entered))
            sched_yield();
    } else if (delay_next_task) {
        delay_next_task = false;
        pending_task = task;
        pending_arg = arg;
    } else {
        task(arg);
    }
    return pdPASS;
}
void vTaskDelete(void *task) { (void)task; }
void taskYIELD(void) {}

#ifndef TEST_UNWIRED
static esp_netif_t *start(void) {
    esp_netif_t *netif = (esp_netif_t *)(uintptr_t)1;
    assert(u2_cellular_rndis_start(&netif) == ESP_OK);
    assert(netif && !netif->destroyed);
    return netif;
}
static void assert_restart_blocked(esp_netif_t *owned) {
    esp_netif_t *replacement = (esp_netif_t *)(uintptr_t)1;
    assert(u2_cellular_rndis_start(&replacement) == ESP_ERR_INVALID_STATE);
    assert(replacement == NULL);
    assert(!owned->destroyed);
}
static void fail_then_retry(bool *fault) {
    esp_netif_t *netif = start();
    *fault = true;
    assert(u2_cellular_rndis_stop(netif) == ESP_FAIL);
    assert(!netif->destroyed);
    assert_restart_blocked(netif);
    *fault = false;
    assert(u2_cellular_rndis_stop(netif) == ESP_OK);
    assert(netif->destroyed);
}
static void test_late_uninstall_failure_is_terminal(void) {
    esp_netif_t *netif = start();
    delay_in_uninstall = true;
    fail_eth_uninstall = true;
    atomic_store(&eth_uninstall_entered, false);
    atomic_store(&release_eth_uninstall, false);
    atomic_store(&background_done, false);
    int calls_before = eth_uninstall_calls;
    assert(u2_cellular_rndis_stop(netif) == ESP_ERR_TIMEOUT);
    assert(u2_cellular_rndis_cleanup_retryable());

    atomic_store(&release_eth_uninstall, true);
    while (u2_cellular_rndis_cleanup_retryable())
        sched_yield();
    assert(!u2_cellular_rndis_cleanup_retryable());
    assert(eth_uninstall_calls == calls_before + 1);
    assert(!netif->destroyed);
    assert_restart_blocked(netif);
    assert(u2_cellular_rndis_stop(netif) == ESP_FAIL);
    assert(eth_uninstall_calls == calls_before + 1);
}
static void test_late_success_is_reaped(void) {
    esp_netif_t *netif = start();
    delay_in_uninstall = true;
    fail_eth_uninstall = false;
    atomic_store(&eth_uninstall_entered, false);
    atomic_store(&release_eth_uninstall, false);
    atomic_store(&background_done, false);
    int calls_before = eth_uninstall_calls;
    assert(u2_cellular_rndis_stop(netif) == ESP_ERR_TIMEOUT);
    atomic_store(&release_eth_uninstall, true);
    while (!atomic_load(&background_done))
        sched_yield();
    delay_in_uninstall = false;
    assert(u2_cellular_rndis_stop(netif) == ESP_OK);
    assert(netif->destroyed);
    assert(eth_uninstall_calls == calls_before + 1);
}
static void test_delayed_teardown(void) {
    esp_netif_t *netif = start();
    delay_next_task = true;
    assert(u2_cellular_rndis_stop(netif) == ESP_ERR_TIMEOUT);
    assert(pending_task && !netif->destroyed);
    assert_restart_blocked(netif);

    TaskFunction_t task = pending_task;
    void *arg = pending_arg;
    pending_task = NULL;
    pending_arg = NULL;
    task(arg);
    assert(!netif->destroyed);
    assert_restart_blocked(netif);

    assert(u2_cellular_rndis_stop(netif) == ESP_OK);
    assert(netif->destroyed);
}
#endif

int main(void) {
#ifdef TEST_UNWIRED
    esp_netif_t *netif = (esp_netif_t *)(uintptr_t)1;
    assert(u2_cellular_rndis_start(&netif) == ESP_ERR_NOT_SUPPORTED);
    assert(netif == NULL);
    assert(u2_cellular_rndis_stop(NULL) == ESP_OK);
    puts("RNDIS unwired capability test passed");
    return 0;
#else
    test_delayed_teardown();
    fail_then_retry(&fail_eth_stop);
    fail_then_retry(&fail_glue_delete);
    fail_then_retry(&fail_cdc_uninstall);
    test_late_success_is_reaped();
    test_late_uninstall_failure_is_terminal();
    assert(netif_destroy_count == 5);
    puts("RNDIS driver lifecycle fault tests passed");
    return 0;
#endif
}
