#include "cellular.h"
#include "cellular_driver.h"
#include "u2.h"
#include <stdatomic.h>
#include <stdio.h>
#include <string.h>
#include "driver/gpio.h"
#include "esp_event.h"
#if CONFIG_U2_CELLULAR_UART_PPP_DRIVER
#include "esp_netif_ppp.h"
#endif
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include "freertos/semphr.h"
#include "freertos/task.h"

#define ATTACH_TIMEOUT_MS 60000

typedef enum { PHASE_DISABLED, PHASE_UNAVAILABLE, PHASE_STARTING, PHASE_ATTACHING,
               PHASE_IP_READY, PHASE_BACKOFF } phase_t;
typedef enum { ERROR_NONE, ERROR_UNSUPPORTED, ERROR_RESOURCE_CONFLICT,
               ERROR_POWER_UNAVAILABLE, ERROR_DEVICE_ABSENT, ERROR_ATTACH,
               ERROR_PPP, ERROR_DHCP, ERROR_DRIVER, ERROR_DRIVER_REBOOT_REQUIRED } error_t;
typedef struct { u2_cellular_config_t config; uint32_t generation; } cellular_command_t;
typedef struct {
    SemaphoreHandle_t lock;
    QueueHandle_t commands;
    u2_cellular_config_t config;
    u2_cell_resolution_t resolution;
    _Atomic(esp_netif_t *) netif;
    atomic_bool ip_ready;
    atomic_bool restart_requested;
    atomic_bool detaching;
    atomic_bool poisoned;
    atomic_bool cleanup_retryable;
    atomic_int phase, error;
    atomic_int running_transport;
    atomic_uint reconnects;
    atomic_uint generation;
    esp_netif_ip_info_t ip_info;
    esp_netif_dns_info_t dns_info;
    bool address_valid;
} cellular_context_t;
static cellular_context_t cell;

static const char *phase_name(phase_t value) {
    static const char *names[] = {"disabled", "unavailable", "starting", "attaching",
                                  "ip_ready", "backoff"};
    return names[value];
}
static const char *error_name(error_t value) {
    static const char *names[] = {"none", "unsupported", "resource_conflict",
                                  "power_unavailable", "device_absent", "attach", "ppp",
                                  "dhcp", "driver", "driver_reboot_required"};
    return names[value];
}
static u2_cell_resources_t resources(bool enabled) {
    return (u2_cell_resources_t){
        .enabled = enabled,
        .pc_native_usb = CONFIG_U2_USB_VALIDATION || CONFIG_U2_DUAL_TRANSPORT,
#if CONFIG_ESP_CONSOLE_USB_SERIAL_JTAG || CONFIG_ESP_CONSOLE_SECONDARY_USB_SERIAL_JTAG || \
    CONFIG_ESP_CONSOLE_USB_CDC
        .usb_console_reserved = true,
#endif
        .uart_driver = CONFIG_U2_CELLULAR_UART_PPP_DRIVER,
        .uart_wired = CONFIG_U2_CELLULAR_UART_WIRED,
        .rndis_driver = CONFIG_U2_CELLULAR_RNDIS_DRIVER,
        .usb_host_wired = CONFIG_U2_CELLULAR_USB_HOST_WIRED,
    };
}
static bool event_is_ours(void *event_data) {
    ip_event_got_ip_t *event = event_data;
    if (atomic_load(&cell.detaching) || atomic_load(&cell.poisoned) || !event || !event->esp_netif)
        return false;
    esp_netif_t *active = atomic_load(&cell.netif);
    if (active)
        return event->esp_netif == active;
    return atomic_load(&cell.phase) == PHASE_ATTACHING || atomic_load(&cell.phase) == PHASE_STARTING;
}
static void cellular_ip_event(void *arg, esp_event_base_t base, int32_t id, void *event_data) {
    if (!event_is_ours(event_data)) return;
    if (id == IP_EVENT_PPP_GOT_IP || id == IP_EVENT_ETH_GOT_IP) {
        atomic_store(&cell.ip_ready, true);
        atomic_store(&cell.phase, PHASE_IP_READY);
        atomic_store(&cell.error, ERROR_NONE);
    } else if (id == IP_EVENT_PPP_LOST_IP || id == IP_EVENT_ETH_LOST_IP) {
        atomic_store(&cell.ip_ready, false);
        atomic_store(&cell.phase, PHASE_BACKOFF);
        atomic_store(&cell.error, atomic_load(&cell.running_transport) == U2_CELL_TRANSPORT_UART_PPP
                                      ? ERROR_PPP : ERROR_DHCP);
        atomic_store(&cell.restart_requested, true);
        uint32_t wake = atomic_load(&cell.generation);
        if (cell.commands)
            xQueueOverwrite(cell.commands, &wake);
    }
    u2_network_cellular_changed();
}
#if CONFIG_U2_CELLULAR_UART_PPP_DRIVER
static void cellular_ppp_status_event(void *arg, esp_event_base_t base, int32_t id,
                                      void *event_data) {
    (void)arg;
    (void)base;
    bool terminal_error = (id > NETIF_PPP_ERRORNONE && id <= NETIF_PPP_ERRORLOOPBACK) ||
                          id == NETIF_PPP_CONNECT_FAILED;
    esp_netif_t *active_netif = atomic_load(&cell.netif);
    int cur_phase = atomic_load(&cell.phase);
    bool starting_ppp = !active_netif && (cur_phase == PHASE_ATTACHING || cur_phase == PHASE_STARTING);
    bool event_is_active = id == NETIF_PPP_CONNECT_FAILED
                               ? (active_netif && atomic_load(&cell.running_transport) ==
                                                      U2_CELL_TRANSPORT_UART_PPP) ||
                                     starting_ppp
                               : event_data &&
                                     ((active_netif && *(esp_netif_t **)event_data == active_netif) ||
                                      (starting_ppp && *(esp_netif_t **)event_data != NULL));
    if (!terminal_error || atomic_load(&cell.detaching) || atomic_load(&cell.poisoned) ||
        !event_is_active)
        return;
    atomic_store(&cell.ip_ready, false);
    atomic_store(&cell.phase, PHASE_BACKOFF);
    atomic_store(&cell.error, ERROR_PPP);
    atomic_store(&cell.restart_requested, true);
    uint32_t wake = atomic_load(&cell.generation);
    if (cell.commands)
        xQueueOverwrite(cell.commands, &wake);
    u2_network_cellular_changed();
}
#endif
static esp_err_t modem_power(bool enabled) {
#if CONFIG_U2_CELLULAR_POWER_ENABLE_GPIO >= 0
    gpio_config_t config = {.pin_bit_mask = 1ULL << CONFIG_U2_CELLULAR_POWER_ENABLE_GPIO,
                            .mode = GPIO_MODE_OUTPUT};
    esp_err_t err = gpio_config(&config);
    if (err == ESP_OK)
        err = gpio_set_level(CONFIG_U2_CELLULAR_POWER_ENABLE_GPIO,
                             enabled ? CONFIG_U2_CELLULAR_POWER_ENABLE_LEVEL
                                     : !CONFIG_U2_CELLULAR_POWER_ENABLE_LEVEL);
    return err;
#else
    return ESP_OK;
#endif
}
static void clear_address_cache(void) {
    xSemaphoreTake(cell.lock, portMAX_DELAY);
    memset(&cell.ip_info, 0, sizeof(cell.ip_info));
    memset(&cell.dns_info, 0, sizeof(cell.dns_info));
    cell.address_valid = false;
    xSemaphoreGive(cell.lock);
}
static void refresh_address_cache(esp_netif_t *netif) {
    esp_netif_ip_info_t ip = {0};
    esp_netif_dns_info_t dns = {0};
    bool has_ip = netif && esp_netif_get_ip_info(netif, &ip) == ESP_OK && ip.ip.addr != 0;
    bool has_dns = has_ip && esp_netif_get_dns_info(netif, ESP_NETIF_DNS_MAIN, &dns) == ESP_OK &&
                   dns.ip.type == ESP_IPADDR_TYPE_V4 && dns.ip.u_addr.ip4.addr != 0;
    if (has_ip && !has_dns) {
        esp_netif_dns_info_t backup = {0};
        if (esp_netif_get_dns_info(netif, ESP_NETIF_DNS_BACKUP, &backup) == ESP_OK &&
            backup.ip.type == ESP_IPADDR_TYPE_V4 && backup.ip.u_addr.ip4.addr != 0) {
            dns = backup;
            esp_netif_set_dns_info(netif, ESP_NETIF_DNS_MAIN, &backup);
            has_dns = true;
        } else {
            esp_netif_dns_info_t fallback = {.ip.type = ESP_IPADDR_TYPE_V4};
            fallback.ip.u_addr.ip4.addr = esp_ip4addr_aton("223.5.5.5");
            esp_netif_set_dns_info(netif, ESP_NETIF_DNS_MAIN, &fallback);
            dns = fallback;
            has_dns = true;
        }
    }
    bool valid = has_ip && has_dns;
    xSemaphoreTake(cell.lock, portMAX_DELAY);
    cell.ip_info = ip;
    cell.dns_info = dns;
    cell.address_valid = valid;
    xSemaphoreGive(cell.lock);
    if (valid) {
        atomic_store(&cell.ip_ready, true);
        atomic_store(&cell.phase, PHASE_IP_READY);
        atomic_store(&cell.error, ERROR_NONE);
    }
}
static esp_err_t stop_active(u2_cell_transport_t transport) {
    esp_netif_t *netif = atomic_load(&cell.netif);
    if (!netif) return ESP_OK;
    atomic_store(&cell.detaching, true);
    atomic_store(&cell.ip_ready, false);
    clear_address_cache();
    u2_network_cellular_detaching();
    esp_err_t result = transport == U2_CELL_TRANSPORT_UART_PPP
                           ? u2_cellular_ppp_stop(netif) : u2_cellular_rndis_stop(netif);
    if (result == ESP_OK) {
        atomic_store(&cell.netif, NULL);
        atomic_store(&cell.running_transport, U2_CELL_TRANSPORT_AUTO);
        atomic_store(&cell.ip_ready, false);
        result = modem_power(false);
        if (result == ESP_OK) {
            atomic_store(&cell.detaching, false);
            atomic_store(&cell.cleanup_retryable, false);
            atomic_store(&cell.poisoned, false);
        } else {
            atomic_store(&cell.error, ERROR_POWER_UNAVAILABLE);
            atomic_store(&cell.cleanup_retryable, false);
            atomic_store(&cell.poisoned, true);
        }
    } else {
        bool retryable = transport == U2_CELL_TRANSPORT_USB_RNDIS &&
                         u2_cellular_rndis_cleanup_retryable();
        atomic_store(&cell.cleanup_retryable, retryable);
        if (!retryable)
            atomic_store(&cell.error, ERROR_DRIVER_REBOOT_REQUIRED);
        atomic_store(&cell.poisoned, true);
    }
    u2_network_cellular_changed();
    return result;
}
static esp_err_t start_active(const cellular_command_t *command,
                              u2_cell_transport_t transport, esp_netif_t **out_netif) {
    if (modem_power(true) != ESP_OK) {
        atomic_store(&cell.error, ERROR_POWER_UNAVAILABLE);
        return ESP_FAIL;
    }
    atomic_store(&cell.phase, PHASE_ATTACHING);
    *out_netif = NULL;
    esp_err_t result = transport == U2_CELL_TRANSPORT_UART_PPP
                           ? u2_cellular_ppp_start(command->config.apn, out_netif)
                           : u2_cellular_rndis_start(out_netif);
    if (result != ESP_OK) {
        if (!*out_netif && modem_power(false) != ESP_OK) {
            atomic_store(&cell.error, ERROR_POWER_UNAVAILABLE);
            atomic_store(&cell.cleanup_retryable, false);
            atomic_store(&cell.poisoned, true);
            return ESP_FAIL;
        }
        atomic_store(&cell.error, transport == U2_CELL_TRANSPORT_UART_PPP ? ERROR_PPP
                                                                          : ERROR_DRIVER);
    }
    return result;
}
static void cellular_worker(void *unused) {
    u2_cell_transport_t running = U2_CELL_TRANSPORT_AUTO;
    uint32_t running_generation = 0;
    unsigned failures = 0;
    unsigned cleanup_failures = 0;
    int64_t retry_at = 0, attach_deadline = 0, cleanup_retry_at = 0;
    for (;;) {
        uint32_t wake;
        xQueueReceive(cell.commands, &wake, pdMS_TO_TICKS(500));
        (void)wake;
        xSemaphoreTake(cell.lock, portMAX_DELAY);
        cellular_command_t command = {.config = cell.config,
                                      .generation = atomic_load(&cell.generation)};
        u2_cell_resolution_t resolution = cell.resolution;
        xSemaphoreGive(cell.lock);
        int64_t now = esp_timer_get_time() / 1000;
        if (atomic_load(&cell.poisoned)) {
            atomic_store(&cell.phase, PHASE_UNAVAILABLE);
            if (atomic_load(&cell.cleanup_retryable) && now >= cleanup_retry_at) {
                esp_err_t recovered = stop_active(atomic_load(&cell.running_transport));
                if (recovered == ESP_OK) {
                    running = U2_CELL_TRANSPORT_AUTO;
                    running_generation = 0;
                    attach_deadline = 0;
                    cleanup_failures = 0;
                    failures++;
                    atomic_fetch_add(&cell.reconnects, 1);
                    retry_at = now + u2_cellular_retry_delay_ms(failures);
                } else if (atomic_load(&cell.cleanup_retryable)) {
                    cleanup_failures++;
                    cleanup_retry_at =
                        now + u2_cellular_retry_delay_ms(cleanup_failures);
                }
            }
            if (atomic_load(&cell.error) != ERROR_POWER_UNAVAILABLE &&
                atomic_load(&cell.error) != ERROR_DRIVER_REBOOT_REQUIRED)
                atomic_store(&cell.error, ERROR_DRIVER);
            continue;
        }
        bool restart = atomic_exchange(&cell.restart_requested, false);
        bool attach_expired = atomic_load(&cell.netif) && !atomic_load(&cell.ip_ready) &&
                              attach_deadline && now >= attach_deadline;
        bool changed = running_generation != command.generation ||
                       running != resolution.effective || !command.config.enabled;
        if (atomic_load(&cell.netif) && (changed || restart || attach_expired)) {
            esp_err_t stopped = stop_active(running);
            if (stopped != ESP_OK) {
                atomic_store(&cell.phase, PHASE_UNAVAILABLE);
                if (atomic_load(&cell.error) != ERROR_POWER_UNAVAILABLE &&
                    atomic_load(&cell.error) != ERROR_DRIVER_REBOOT_REQUIRED)
                    atomic_store(&cell.error, ERROR_DRIVER);
                continue;
            }
            running = U2_CELL_TRANSPORT_AUTO;
            running_generation = 0;
            attach_deadline = 0;
            if (restart || attach_expired) {
                failures++;
                atomic_fetch_add(&cell.reconnects, 1);
                if (attach_expired)
                    atomic_store(&cell.error, ERROR_ATTACH);
                retry_at = now + u2_cellular_retry_delay_ms(failures);
            } else {
                failures = 0;
                retry_at = 0;
            }
        }
        if (!command.config.enabled) {
            failures = 0;
            atomic_store(&cell.phase, PHASE_DISABLED);
            atomic_store(&cell.error, ERROR_NONE);
            continue;
        }
        if (resolution.effective == U2_CELL_TRANSPORT_AUTO) {
            atomic_store(&cell.phase, PHASE_UNAVAILABLE);
            atomic_store(&cell.error, ERROR_UNSUPPORTED);
            continue;
        }
        esp_netif_t *active = atomic_load(&cell.netif);
        if (active) {
            refresh_address_cache(active);
            if (atomic_load(&cell.ip_ready)) {
                failures = 0;
                retry_at = 0;
            } else {
                atomic_store(&cell.phase, PHASE_ATTACHING);
            }
            continue;
        }
        if (now < retry_at) {
            atomic_store(&cell.phase, PHASE_BACKOFF);
            continue;
        }
        atomic_store(&cell.phase, PHASE_STARTING);
        atomic_store(&cell.error, ERROR_NONE);
        esp_netif_t *new_netif = NULL;
        esp_err_t started = start_active(&command, resolution.effective, &new_netif);
        bool current = command.generation == atomic_load(&cell.generation);
        if (new_netif && (started != ESP_OK || !current)) {
            esp_err_t stopped = resolution.effective == U2_CELL_TRANSPORT_UART_PPP
                                    ? u2_cellular_ppp_stop(new_netif)
                                    : u2_cellular_rndis_stop(new_netif);
            if (stopped != ESP_OK) {
                atomic_store(&cell.netif, new_netif);
                atomic_store(&cell.running_transport, resolution.effective);
                atomic_store(&cell.detaching, true);
                bool retryable = resolution.effective == U2_CELL_TRANSPORT_USB_RNDIS &&
                                 u2_cellular_rndis_cleanup_retryable();
                atomic_store(&cell.cleanup_retryable, retryable);
                atomic_store(&cell.poisoned, true);
                atomic_store(&cell.phase, PHASE_UNAVAILABLE);
                atomic_store(&cell.error, retryable ? ERROR_DRIVER
                                                    : ERROR_DRIVER_REBOOT_REQUIRED);
                continue;
            }
            new_netif = NULL;
            if (modem_power(false) != ESP_OK) {
                atomic_store(&cell.poisoned, true);
                atomic_store(&cell.cleanup_retryable, false);
                atomic_store(&cell.phase, PHASE_UNAVAILABLE);
                atomic_store(&cell.error, ERROR_POWER_UNAVAILABLE);
                continue;
            }
            if (!current)
                continue;
        }
        if (started == ESP_OK && new_netif) {
            running = resolution.effective;
            running_generation = command.generation;
            atomic_store(&cell.running_transport, running);
            atomic_store(&cell.netif, new_netif);
            attach_deadline = esp_timer_get_time() / 1000 + ATTACH_TIMEOUT_MS;
            retry_at = 0;
            refresh_address_cache(new_netif);
            u2_network_cellular_changed();
            continue;
        }
        failures++;
        atomic_fetch_add(&cell.reconnects, 1);
        atomic_store(&cell.phase, PHASE_BACKOFF);
        retry_at = esp_timer_get_time() / 1000 + u2_cellular_retry_delay_ms(failures);
    }
}

void u2_cellular_init(void) {
    cell.lock = xSemaphoreCreateMutex();
    cell.commands = xQueueCreate(1, sizeof(uint32_t));
    configASSERT(cell.lock && cell.commands);
    atomic_store(&cell.phase, PHASE_DISABLED);
    ESP_ERROR_CHECK(esp_event_handler_register(IP_EVENT, IP_EVENT_PPP_GOT_IP, cellular_ip_event, NULL));
    ESP_ERROR_CHECK(esp_event_handler_register(IP_EVENT, IP_EVENT_PPP_LOST_IP, cellular_ip_event, NULL));
    ESP_ERROR_CHECK(esp_event_handler_register(IP_EVENT, IP_EVENT_ETH_GOT_IP, cellular_ip_event, NULL));
    ESP_ERROR_CHECK(esp_event_handler_register(IP_EVENT, IP_EVENT_ETH_LOST_IP, cellular_ip_event, NULL));
#if CONFIG_U2_CELLULAR_UART_PPP_DRIVER
    ESP_ERROR_CHECK(esp_event_handler_register(NETIF_PPP_STATUS, ESP_EVENT_ANY_ID,
                                               cellular_ppp_status_event, NULL));
#endif
    configASSERT(xTaskCreate(cellular_worker, "cellular", 6144, NULL, 4, NULL) == pdPASS);
}
esp_err_t u2_cellular_configure(const u2_cellular_config_t *config) {
    if (!config || !cell.lock) return ESP_ERR_INVALID_ARG;
    u2_cell_resources_t available = resources(config->enabled);
    u2_cell_resolution_t resolution = u2_cell_resolve(config->desired_transport, &available);
    if (config->apn[0] && resolution.effective == U2_CELL_TRANSPORT_USB_RNDIS)
        return ESP_ERR_INVALID_ARG;
    xSemaphoreTake(cell.lock, portMAX_DELAY);
    cell.config = *config;
    cell.resolution = resolution;
    uint32_t generation = atomic_fetch_add(&cell.generation, 1) + 1;
    xSemaphoreGive(cell.lock);
    return xQueueOverwrite(cell.commands, &generation) == pdPASS ? ESP_OK : ESP_FAIL;
}
esp_netif_t *u2_cellular_netif(void) {
    return atomic_load(&cell.detaching) || atomic_load(&cell.poisoned)
               ? NULL : atomic_load(&cell.netif);
}
bool u2_cellular_ip_ready(void) {
    return !atomic_load(&cell.detaching) && !atomic_load(&cell.poisoned) &&
           atomic_load(&cell.ip_ready);
}

static void add_ip_state(cJSON *o, bool valid, const esp_netif_ip_info_t *ip,
                         const esp_netif_dns_info_t *dns) {
    char text[20];
    if (!valid)
        return;
    snprintf(text, sizeof(text), IPSTR, IP2STR(&ip->ip)); cJSON_AddStringToObject(o, "address", text);
    snprintf(text, sizeof(text), IPSTR, IP2STR(&ip->gw)); cJSON_AddStringToObject(o, "gateway", text);
    snprintf(text, sizeof(text), IPSTR, IP2STR(&ip->netmask)); cJSON_AddStringToObject(o, "netmask", text);
    snprintf(text, sizeof(text), IPSTR, IP2STR(&dns->ip.u_addr.ip4)); cJSON_AddStringToObject(o, "dns", text);
}

bool u2_cellular_add_address(cJSON *o) {
    if (!cell.lock || !o)
        return false;
    xSemaphoreTake(cell.lock, portMAX_DELAY);
    bool valid = cell.address_valid;
    esp_netif_ip_info_t ip = cell.ip_info;
    esp_netif_dns_info_t dns = cell.dns_info;
    xSemaphoreGive(cell.lock);
    if (valid)
        add_ip_state(o, true, &ip, &dns);
    return valid;
}
cJSON *u2_cellular_state(bool summary) {
    cJSON *o = cJSON_CreateObject();
    xSemaphoreTake(cell.lock, portMAX_DELAY);
    cJSON_AddBoolToObject(o, "enabled", cell.config.enabled);
    cJSON_AddBoolToObject(o, "build_supported", CONFIG_U2_CELLULAR_UART_PPP_DRIVER || CONFIG_U2_CELLULAR_RNDIS_DRIVER);
    cJSON_AddStringToObject(o, "phase", phase_name(atomic_load(&cell.phase)));
    cJSON_AddStringToObject(o, "desired_transport", cell.config.desired_transport == U2_CELL_TRANSPORT_AUTO ? "auto" : u2_cell_transport_name(cell.config.desired_transport));
    cJSON_AddStringToObject(o, "effective_transport", u2_cell_transport_name(cell.resolution.effective));
    cJSON_AddStringToObject(o, "downgrade_reason", u2_cell_downgrade_name(cell.resolution.reason));
    if (!summary) {
        cJSON_AddStringToObject(o, "error_category", error_name(atomic_load(&cell.error)));
        cJSON_AddNumberToObject(o, "reconnects", atomic_load(&cell.reconnects));
        esp_netif_ip_info_t ip = cell.ip_info;
        esp_netif_dns_info_t dns = cell.dns_info;
        bool address_valid = cell.address_valid;
        const char *reason = cell.resolution.effective == U2_CELL_TRANSPORT_UART_PPP ? "ppp_data_mode" : "unavailable";
        cJSON_AddNullToObject(o, "registration");
        cJSON_AddStringToObject(o, "registration_unavailable_reason", reason);
        cJSON_AddNullToObject(o, "signal_dbm");
        cJSON_AddStringToObject(o, "signal_unavailable_reason", reason);
        add_ip_state(o, address_valid, &ip, &dns);
    }
    xSemaphoreGive(cell.lock);
    return o;
}
void u2_cellular_add_capabilities(cJSON *parent) {
    cJSON *o = cJSON_AddObjectToObject(parent, "cellular");
    cJSON_AddBoolToObject(o, "supported", CONFIG_U2_CELLULAR_UART_PPP_DRIVER || CONFIG_U2_CELLULAR_RNDIS_DRIVER);
    cJSON_AddBoolToObject(o, "uart_ppp", CONFIG_U2_CELLULAR_UART_PPP_DRIVER);
    cJSON_AddBoolToObject(o, "usb_rndis", CONFIG_U2_CELLULAR_RNDIS_DRIVER);
    cJSON_AddBoolToObject(o, "uart_wired", CONFIG_U2_CELLULAR_UART_WIRED);
    cJSON_AddBoolToObject(o, "usb_host_wired", CONFIG_U2_CELLULAR_USB_HOST_WIRED);
    cJSON_AddBoolToObject(o, "usb_phy_reserved", U2_INTERNAL_USB_PHY_RESERVED);
    cJSON_AddNumberToObject(o, "uart_number", CONFIG_U2_CELLULAR_UART_NUM);
    cJSON_AddNumberToObject(o, "uart_tx_gpio", CONFIG_U2_CELLULAR_UART_TX);
    cJSON_AddNumberToObject(o, "uart_rx_gpio", CONFIG_U2_CELLULAR_UART_RX);
    cJSON_AddNumberToObject(o, "power_enable_gpio", CONFIG_U2_CELLULAR_POWER_ENABLE_GPIO);
    cJSON_AddNumberToObject(o, "usb_vbus_enable_gpio", CONFIG_U2_CELLULAR_USB_VBUS_ENABLE_GPIO);
    cJSON_AddStringToObject(o, "apn_configuration", "uart_ppp_only");
}
