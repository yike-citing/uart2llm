#include "u2.h"
#include <stdatomic.h>
#include <string.h>
#include <stdlib.h>
#include <stdio.h>
#include "esp_timer.h"
#include "esp_log.h"
#include "esp_system.h"
#include "esp_heap_caps.h"
#include "esp_chip_info.h"
#include "esp_app_desc.h"
#include "esp_ota_ops.h"
#include "esp_mac.h"
#include "driver/gpio.h"
#include "esp_core_dump.h"
#include "esp_psram.h"
#include "esp_flash.h"
#include "nvs_flash.h"
#include "nvs.h"
#include "protocomm.h"
#include "protocomm_security2.h"
#include "mbedtls/base64.h"
#include "psa/crypto.h"
#include "freertos/semphr.h"
#include "lwip/inet.h"
#include "lwip/sockets.h"
#include "cellular.h"
#include "telemetry.h"

typedef struct {
    const char *key, *type, *default_string;
    int min, max, default_int;
    bool secret;
    const char *apply;
    const char *choices;
} field;
static const field fields[] = {
    {"wifi.ssid", "string", "", 0, 32, 0, false, "confirm", NULL},
    {"wifi.password", "string", "", 0, 64, 0, true, "confirm", NULL},
    {"wifi.hostname", "string", "uart2llm", 1, 32, 0, false, "confirm", NULL},
    {"ip.dhcp", "boolean", NULL, 0, 1, 1, false, "confirm", NULL},
    {"ip.address", "string", "192.168.1.50", 7, 15, 0, false, "confirm", NULL},
    {"ip.gateway", "string", "192.168.1.1", 7, 15, 0, false, "confirm", NULL},
    {"ip.netmask", "string", "255.255.255.0", 7, 15, 0, false, "confirm", NULL},
    {"ip.dns", "string", "1.1.1.1", 7, 15, 0, false, "confirm", NULL},
    {"uart.baud", "integer", NULL, 9600, 3000000, 115200, false, "confirm", NULL},
    {"uart.flow_control", "boolean", NULL, 0, 1, 0, false, "confirm", NULL},
    {"tcp.connect_timeout_ms", "integer", NULL, 1000, 120000, 30000, false, "runtime", NULL},
    {"tcp.idle_timeout_ms", "integer", NULL, 1000, 86400000, 300000, false, "runtime", NULL},
    {"telemetry.interval_ms", "integer", NULL, 250, 60000, 1000, false, "runtime", NULL},
    {"logs.level", "integer", NULL, 0, 5, 3, false, "runtime", NULL},
    {"uplink.preference", "string", "wifi_first", 0, 14, 0, false, "confirm",
     "wifi_only,wifi_first,cellular_first,cellular_only"},
    {"cellular.enabled", "boolean", NULL, 0, 1, 0, false, "confirm", NULL},
    {"cellular.transport", "string", "auto", 0, 9, 0, false, "confirm",
     "auto,uart_ppp,usb_rndis"},
    {"cellular.apn", "string", "", 0, 100, 0, false, "confirm", NULL}};
#define FIELD_COUNT (sizeof(fields) / sizeof(fields[0]))
#define LEGACY_FIELD_COUNT 14
static cJSON *desired, *effective, *persisted;
static nvs_handle_t storage;
static SemaphoreHandle_t lock;
static uint32_t revision = 1;
static int64_t confirm_deadline, switch_at, restart_at, rollback_at;
static bool applied;
static protocomm_t *pc;
static protocomm_security2_params_t sec_params;
static uint8_t salt[16], verifier[384];
static bool provisioned;
static bool auto_claimed;
static bool enterprise_locked;
#define U2_MAX_TOFU_SLOTS 4
#define U2_BOOT_BUTTON_GPIO GPIO_NUM_0
#define U2_BOOT_DEBOUNCE_US 80000LL
#define U2_BOOT_WINDOW_US 30000000LL
typedef struct {
    bool used;
    char username[49];
    uint8_t salt[16];
    uint8_t verifier[384];
} tofu_slot_t;
static tofu_slot_t tofu_slots[U2_MAX_TOFU_SLOTS];
static uint8_t tofu_count;
static uint8_t tofu_next;
static int64_t boot_low_since_us;
static int64_t boot_arm_until_us;
static bool boot_press_latched;
static uint32_t security_session;
typedef struct {
    uint64_t id, time;
    char event[40], detail[100];
} log_item;
static log_item logs[32];
static uint64_t log_next = 1;
static int64_t last_log_response = -500000;
static portMUX_TYPE log_guard = portMUX_INITIALIZER_UNLOCKED;
static esp_ota_handle_t ota_handle;
static const esp_partition_t *ota_partition;
static size_t ota_size, ota_offset;
static uint8_t ota_expected[32];
static psa_hash_operation_t ota_hash = PSA_HASH_OPERATION_INIT;
static bool ota_has_hash;
static uint32_t ota_session;
static cJSON *cached_state;
static int64_t sample_at;
static const char *state_keys[] = {"device_id",
                                   "transport",
                                   "sample_time_ms",
                                   "uptime_ms",
                                   "reset_reason",
                                   "revision",
                                   "session",
                                   "authenticated",
                                   "memory.internal_free",
                                   "memory.internal_min_free",
                                   "memory.psram_free",
                                   "memory.largest_internal_block",
                                   "memory.tasks",
                                   "link.rx_bytes",
                                   "link.tx_bytes",
                                   "link.rx_frames",
                                   "link.tx_frames",
                                   "link.crc_errors",
                                   "link.framing_errors",
                                   "link.retries",
                                   "link.duplicates",
                                   "link.queue_full",
                                   "link.resets",
                                   "link.rx_queue_depth",
                                   "network.connected",
                                   "network.network_epoch",
                                   "network.active_uplink",
                                   "network.preference",
                                   "network.wifi_connected",
                                   "network.wifi_ip_ready",
                                   "network.disconnect_reason",
                                   "network.reconnects",
                                   "network.rssi_dbm",
                                   "network.channel",
                                   "network.ssid",
                                   "network.address",
                                   "network.gateway",
                                   "network.netmask",
                                   "network.dns",
                                   "network.cellular.enabled",
                                   "network.cellular.build_supported",
                                   "network.cellular.phase",
                                   "network.cellular.desired_transport",
                                   "network.cellular.effective_transport",
                                   "network.cellular.downgrade_reason",
                                   "network.cellular.error_category",
                                   "network.cellular.reconnects",
                                   "network.cellular.registration",
                                   "network.cellular.registration_unavailable_reason",
                                   "network.cellular.signal_dbm",
                                   "network.cellular.signal_unavailable_reason",
                                   "network.connections",
                                   "ota.active",
                                   "ota.size",
                                   "ota.offset",
                                   "ota.running_partition",
                                   "ota.image_state",
                                   "storage.used_entries",
                                   "storage.free_entries",
                                   "crash.available",
                                   "crash.size_bytes",
                                   "memory.minimum_task_stack_free",
                                   "network.max_tx_power_dbm",
                                   "network.power_save",
                                   "network.power_save_error",
                                   "network.connections[].channel",
                                   "network.connections[].open",
                                   "network.connections[].phase",
                                   "network.connections[].target",
                                   "network.connections[].rx_bytes",
                                   "network.connections[].tx_bytes",
                                   "network.connections[].last_error",
                                   "network.connections[].tcp_nodelay",
                                   "uart.baud",
                                   "uart.active",
                                   "uart.flow_control",
                                   "uart.controller",
                                   "uart.tx_gpio",
                                   "uart.rx_gpio",
                                   "uart.rts_gpio",
                                   "uart.cts_gpio",
                                   "temperature_celsius",
                                   "telemetry.sampled_at_ms",
                                   "telemetry.source",
                                   "telemetry.cpu.average_percent",
                                   "telemetry.cpu.per_core_percent",
                                   "telemetry.cpu.source",
                                   "telemetry.cpu.valid",
                                   "telemetry.cpu.reason",
                                   "telemetry.memory.internal_total_bytes",
                                   "telemetry.memory.internal_free_bytes",
                                   "telemetry.memory.psram_total_bytes",
                                   "telemetry.memory.psram_free_bytes",
                                   "telemetry.memory.internal_valid",
                                   "telemetry.memory.psram_valid",
                                   "telemetry.memory.source",
                                   "telemetry.memory.valid",
                                   "telemetry.memory.reason",
                                   "telemetry.temperature.celsius",
                                   "telemetry.temperature.source",
                                   "telemetry.temperature.valid",
                                   "telemetry.temperature.reason",
                                   "validity.wifi.rssi_dbm",
                                   "validity.temperature",
                                   "logs.retained_events"};
static bool ota_active;
static int64_t ota_activity;
static int64_t boot_at;
static atomic_int cfg_tcp_connect_timeout_ms = ATOMIC_VAR_INIT(30000);
static atomic_int cfg_tcp_idle_timeout_ms = ATOMIC_VAR_INIT(300000);
static u2_wifi_profile_t wifi_profiles[U2_MAX_WIFI_PROFILES];
static size_t wifi_profile_count;

static void sync_atomic_timeouts(cJSON *src) {
    if (!src)
        return;
    cJSON *ct = cJSON_GetObjectItemCaseSensitive(src, "tcp.connect_timeout_ms");
    cJSON *it = cJSON_GetObjectItemCaseSensitive(src, "tcp.idle_timeout_ms");
    if (cJSON_IsNumber(ct))
        atomic_store(&cfg_tcp_connect_timeout_ms, ct->valueint);
    if (cJSON_IsNumber(it))
        atomic_store(&cfg_tcp_idle_timeout_ms, it->valueint);
}

void u2_log(const char *event, const char *detail) {
    char safe_ev[40], safe_dt[100];
    u2_sanitize_utf8((const uint8_t *)(event ? event : ""), event ? strlen(event) : 0, safe_ev,
                     sizeof(safe_ev));
    u2_sanitize_utf8((const uint8_t *)(detail ? detail : ""), detail ? strlen(detail) : 0, safe_dt,
                     sizeof(safe_dt));
    int64_t now = esp_timer_get_time();
    taskENTER_CRITICAL(&log_guard);
    unsigned idx = (log_next - 1) % 32;
    logs[idx].id = log_next++;
    logs[idx].time = now / 1000;
    strlcpy(logs[idx].event, safe_ev, sizeof(logs[idx].event));
    strlcpy(logs[idx].detail, safe_dt, sizeof(logs[idx].detail));
    taskEXIT_CRITICAL(&log_guard);
}
static cJSON *defaults(void) {
    cJSON *o = cJSON_CreateObject();
    for (size_t i = 0; i < FIELD_COUNT; i++) {
        const field *f = &fields[i];
        if (!strcmp(f->type, "string"))
            cJSON_AddStringToObject(o, f->key, f->default_string);
        else if (!strcmp(f->type, "boolean"))
            cJSON_AddBoolToObject(o, f->key, f->default_int);
        else
            cJSON_AddNumberToObject(o, f->key, f->default_int);
    }
    return o;
}
static bool enum_contains(const char *choices, const char *value) {
    if (!choices || !value)
        return false;
    size_t length = strlen(value);
    for (const char *p = choices; *p;) {
        const char *end = strchr(p, ',');
        size_t item_length = end ? (size_t)(end - p) : strlen(p);
        if (length == item_length && !memcmp(p, value, length))
            return true;
        p = end ? end + 1 : p + item_length;
    }
    return false;
}
static bool valid_printable_utf8(const char *s) {
    if (!s)
        return false;
    const unsigned char *p = (const unsigned char *)s;
    while (*p) {
        if (*p >= 0x20 && *p < 0x7F) {
            p++;
        } else if ((*p & 0xE0) == 0xC0 && *p >= 0xC2 && (p[1] & 0xC0) == 0x80) {
            p += 2;
        } else if ((*p & 0xF0) == 0xE0 && (p[1] & 0xC0) == 0x80 && (p[2] & 0xC0) == 0x80 &&
                   !(*p == 0xE0 && p[1] < 0xA0) && !(*p == 0xED && p[1] >= 0xA0)) {
            p += 3;
        } else if ((*p & 0xF8) == 0xF0 && *p <= 0xF4 && (p[1] & 0xC0) == 0x80 &&
                   (p[2] & 0xC0) == 0x80 && (p[3] & 0xC0) == 0x80 &&
                   !(*p == 0xF0 && p[1] < 0x90) && !(*p == 0xF4 && p[1] >= 0x90)) {
            p += 4;
        } else {
            return false;
        }
    }
    return true;
}
int u2_config_int(const char *key) {
    if (!strcmp(key, "tcp.connect_timeout_ms"))
        return atomic_load(&cfg_tcp_connect_timeout_ms);
    if (!strcmp(key, "tcp.idle_timeout_ms"))
        return atomic_load(&cfg_tcp_idle_timeout_ms);
    if (!lock)
        return 30000;
    xSemaphoreTakeRecursive(lock, portMAX_DELAY);
    cJSON *v = effective ? cJSON_GetObjectItemCaseSensitive(effective, key) : NULL;
    int n = cJSON_IsNumber(v) ? v->valueint : 0;
    xSemaphoreGiveRecursive(lock);
    return n;
}
static cJSON *redacted(cJSON *source) {
    cJSON *o = cJSON_Duplicate(source, true);
    for (size_t i = 0; i < FIELD_COUNT; i++)
        if (fields[i].secret) {
            cJSON *v = cJSON_GetObjectItemCaseSensitive(source, fields[i].key);
            cJSON_ReplaceItemInObjectCaseSensitive(
                o, fields[i].key, cJSON_CreateBool(cJSON_IsString(v) && v->valuestring[0]));
        }
    return o;
}
static const char *validate(cJSON *o) {
    cJSON *v;
    cJSON_ArrayForEach(v, o) {
        bool known = false;
        for (size_t i = 0; i < FIELD_COUNT; i++)
            if (!strcmp(v->string, fields[i].key))
                known = true;
        if (!known)
            return "Unknown configuration key";
    }
    for (size_t i = 0; i < FIELD_COUNT; i++) {
        const field *f = &fields[i];
        v = cJSON_GetObjectItemCaseSensitive(o, f->key);
        if (!strcmp(f->type, "string")) {
            if (!cJSON_IsString(v) || strlen(v->valuestring) < f->min ||
                strlen(v->valuestring) > f->max)
                return f->key;
            if (f->choices && !enum_contains(f->choices, v->valuestring))
                return f->key;
        } else if (!strcmp(f->type, "boolean")) {
            if (!cJSON_IsBool(v))
                return f->key;
        } else if (!cJSON_IsNumber(v) || v->valuedouble != v->valueint || v->valueint < f->min ||
                   v->valueint > f->max)
            return f->key;
    }
    const char *ssid = cJSON_GetObjectItemCaseSensitive(o, "wifi.ssid")->valuestring;
    if (!valid_printable_utf8(ssid))
        return "wifi.ssid";
    const char *password = cJSON_GetObjectItemCaseSensitive(o, "wifi.password")->valuestring;
    if (!valid_printable_utf8(password))
        return "Wi-Fi password must not contain control characters";
    size_t plen = strlen(password);
    if (plen && plen < 8)
        return "Wi-Fi password must be empty or 8-64 bytes";
    if (plen == 64) {
        for (size_t i = 0; i < 64; i++)
            if (!((password[i] >= '0' && password[i] <= '9') ||
                  (password[i] >= 'a' && password[i] <= 'f') ||
                  (password[i] >= 'A' && password[i] <= 'F')))
                return "64-byte Wi-Fi key must be hex";
    }
    const char *host = cJSON_GetObjectItemCaseSensitive(o, "wifi.hostname")->valuestring;
    for (size_t i = 0; host[i]; i++)
        if (!((host[i] >= 'a' && host[i] <= 'z') || (host[i] >= 'A' && host[i] <= 'Z') ||
              (host[i] >= '0' && host[i] <= '9') || host[i] == '-'))
            return "Invalid hostname";
    const char *apn = cJSON_GetObjectItemCaseSensitive(o, "cellular.apn")->valuestring;
    for (size_t i = 0; apn[i]; i++)
        if (!((apn[i] >= 'a' && apn[i] <= 'z') || (apn[i] >= 'A' && apn[i] <= 'Z') ||
              (apn[i] >= '0' && apn[i] <= '9') || apn[i] == '.' || apn[i] == '_' ||
              apn[i] == '-'))
            return "Cellular APN must use only ASCII letters, digits, dot, underscore, or hyphen";
    const char *cell_transport =
        cJSON_GetObjectItemCaseSensitive(o, "cellular.transport")->valuestring;
    if (apn[0] && !strcmp(cell_transport, "usb_rndis"))
        return "Cellular APN is UART PPP-only; configure a RNDIS modem profile externally";
#if CONFIG_U2_CELLULAR_RNDIS_DRIVER && CONFIG_U2_CELLULAR_USB_HOST_WIRED && \
    !U2_INTERNAL_USB_PHY_RESERVED
    if (apn[0] && !strcmp(cell_transport, "auto"))
        return "Cellular auto selects RNDIS in this build; configure its modem profile externally";
#endif
    if (cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(o, "uart.flow_control")) &&
        (CONFIG_U2_UART_RTS < 0 || CONFIG_U2_UART_CTS < 0))
        return "RTS/CTS GPIOs absent in this build";
    if (!cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(o, "ip.dhcp"))) {
        const char *keys[] = {"ip.address", "ip.gateway", "ip.netmask", "ip.dns"};
        struct in_addr ip;
        for (int i = 0; i < 4; i++)
            if (inet_pton(AF_INET, cJSON_GetObjectItemCaseSensitive(o, keys[i])->valuestring,
                          &ip) != 1)
                return keys[i];
    }
    return NULL;
}
static cJSON *config_get(void) {
    cJSON *o = cJSON_CreateObject();
    cJSON_AddNumberToObject(o, "revision", revision);
    cJSON_AddItemToObject(o, "desired", redacted(desired));
    cJSON_AddItemToObject(o, "effective", redacted(effective));
    cJSON_AddItemToObject(o, "persisted", redacted(persisted));
    cJSON_AddBoolToObject(o, "pending", applied);
    cJSON_AddNumberToObject(o, "confirm_deadline_ms", confirm_deadline / 1000);
    // This clock is captured for every config reply, independently of the
    // telemetry interval. The UI anchors the remaining confirmation duration
    // to receipt time, rather than comparing ESP uptime with the PC clock.
    cJSON_AddNumberToObject(o, "current_time_ms", esp_timer_get_time() / 1000);
    cJSON_AddNumberToObject(o, "session", u2_session);
    return o;
}
static cJSON *schema(int start, int count, bool paged) {
    cJSON *a = cJSON_CreateArray();
    cJSON *d = defaults();
    int end = start + count;
    if (!paged)
        end = LEGACY_FIELD_COUNT;
    if (end > (int)FIELD_COUNT)
        end = FIELD_COUNT;
    for (int i = start; i < end; i++) {
        const field *f = &fields[i];
        cJSON *v = cJSON_CreateObject();
        cJSON_AddStringToObject(v, "key", f->key);
        cJSON_AddStringToObject(v, "type", f->type);
        cJSON_AddNumberToObject(v, "min", f->min);
        cJSON_AddNumberToObject(v, "max", f->max);
        cJSON_AddBoolToObject(v, "secret", f->secret);
        cJSON_AddStringToObject(v, "apply", f->apply);
        cJSON_AddStringToObject(v, "persistence", "nvs-confirmed");
        cJSON_AddStringToObject(v, "scope", "runtime");
        cJSON_AddItemToObject(v, "default",
                              cJSON_Duplicate(cJSON_GetObjectItemCaseSensitive(d, f->key), true));
        if (f->choices) {
            cJSON *options = cJSON_AddArrayToObject(v, "enum");
            const char *p = f->choices;
            while (*p) {
                const char *comma = strchr(p, ',');
                size_t length = comma ? (size_t)(comma - p) : strlen(p);
                char option[32];
                memcpy(option, p, length);
                option[length] = 0;
                cJSON_AddItemToArray(options, cJSON_CreateString(option));
                p = comma ? comma + 1 : p + length;
            }
        }
        if (!strncmp(f->key, "cellular.", 9)) {
            bool supported = CONFIG_U2_CELLULAR_UART_PPP_DRIVER || CONFIG_U2_CELLULAR_RNDIS_DRIVER;
            cJSON_AddBoolToObject(v, "supported", supported);
            cJSON_AddBoolToObject(v, "readOnly", !supported);
            if (!supported)
                cJSON_AddStringToObject(v, "unavailable_reason",
                                        "Cellular drivers are not compiled in this firmware");
        }
        if (!strncmp(f->key, "ip.", 3) && strcmp(f->key, "ip.dhcp"))
            cJSON_AddStringToObject(v, "depends_on", "ip.dhcp=false");
        if (!strcmp(f->key, "uart.flow_control"))
            cJSON_AddStringToObject(v, "depends_on", "build.uart.rts>=0 && build.uart.cts>=0");
        if (!U2_UART_ACTIVE && !strncmp(f->key, "uart.", 5)) {
            cJSON_AddBoolToObject(v, "readOnly", true);
            cJSON_AddBoolToObject(v, "supported", false);
            cJSON_AddStringToObject(
                v, "unavailable_reason",
                "Native USB transport has no UART baud/flow control");
        }
        if (!strcmp(f->key, "cellular.apn"))
            cJSON_AddStringToObject(v, "depends_on",
                                    "UART PPP only; RNDIS modem profiles must be preconfigured");
        cJSON_AddItemToArray(a, v);
    }
    cJSON_Delete(d);
    if (!paged)
        return a;
    cJSON *o = cJSON_CreateObject();
    cJSON_AddItemToObject(o, "items", a);
    cJSON_AddNumberToObject(o, "total", FIELD_COUNT);
    if (end < (int)FIELD_COUNT)
        cJSON_AddNumberToObject(o, "next_offset", end);
    else
        cJSON_AddNullToObject(o, "next_offset");
    return o;
}
static cJSON *merge_with_defaults(cJSON *source) {
    cJSON *merged = defaults();
    for (size_t i = 0; i < FIELD_COUNT; i++) {
        cJSON *value = cJSON_GetObjectItemCaseSensitive(source, fields[i].key);
        if (value)
            cJSON_ReplaceItemInObjectCaseSensitive(merged, fields[i].key,
                                                    cJSON_Duplicate(value, true));
    }
    return merged;
}
static void rollback(void) {
    applied = false;
    confirm_deadline = 0;
    switch_at = 0;
    cJSON_Delete(desired);
    cJSON_Delete(effective);
    desired = cJSON_Duplicate(persisted, true);
    effective = cJSON_Duplicate(persisted, true);
    u2_network_config(effective);
    u2_uart_config(115200, false);
    cJSON_ReplaceItemInObject(effective, "uart.baud", cJSON_CreateNumber(115200));
    cJSON_ReplaceItemInObject(effective, "uart.flow_control", cJSON_CreateBool(false));
    sync_atomic_timeouts(effective);
    nvs_erase_key(storage, "candidate");
    nvs_commit(storage);
    u2_log("config.rollback", "Recovered confirmed configuration");
}
static bool save_active(cJSON *o) {
    cJSON *document = cJSON_CreateObject();
    cJSON_AddNumberToObject(document, "revision", revision + 1);
    cJSON_AddItemToObject(document, "values", cJSON_Duplicate(o, true));
    char *json = cJSON_PrintUnformatted(document);
    cJSON_Delete(document);
    if (!json)
        return false;
    esp_err_t err = nvs_set_str(storage, "active", json);
    free(json);
    if (err == ESP_OK)
        err = nvs_commit(storage);
    return err == ESP_OK;
}
static void wifi_profiles_sync(void) {
    cJSON *ssid_item = persisted ? cJSON_GetObjectItemCaseSensitive(persisted, "wifi.ssid") : NULL;
    const char *pref = cJSON_IsString(ssid_item) ? ssid_item->valuestring : "";
    u2_network_sync_wifi_profiles(wifi_profiles, wifi_profile_count, pref);
}
static bool wifi_profiles_commit_nvs(const u2_wifi_profile_t *items, size_t count) {
    cJSON *arr = cJSON_CreateArray();
    if (!arr)
        return false;
    for (size_t i = 0; i < count && i < U2_MAX_WIFI_PROFILES; i++) {
        cJSON *item = cJSON_CreateObject();
        cJSON_AddStringToObject(item, "s", items[i].ssid);
        cJSON_AddStringToObject(item, "p", items[i].password);
        cJSON_AddBoolToObject(item, "a", items[i].auto_connect);
        cJSON_AddItemToArray(arr, item);
    }
    char *json = cJSON_PrintUnformatted(arr);
    cJSON_Delete(arr);
    if (!json)
        return false;
    esp_err_t err = nvs_set_str(storage, "wifi_list", json);
    free(json);
    if (err == ESP_OK)
        err = nvs_commit(storage);
    if (err != ESP_OK)
        return false;
    if (items != wifi_profiles) {
        memset(wifi_profiles, 0, sizeof(wifi_profiles));
        for (size_t i = 0; i < count && i < U2_MAX_WIFI_PROFILES; i++)
            wifi_profiles[i] = items[i];
        wifi_profile_count = count;
    }
    wifi_profiles_sync();
    return true;
}
static bool wifi_profiles_save_nvs(void) {
    return wifi_profiles_commit_nvs(wifi_profiles, wifi_profile_count);
}
static void wifi_profiles_load_nvs(void) {
    wifi_profile_count = 0;
    memset(wifi_profiles, 0, sizeof(wifi_profiles));
    size_t len = 0;
    bool loaded_nvs = false;
    if (nvs_get_str(storage, "wifi_list", NULL, &len) == ESP_OK && len > 0 && len < 4096) {
        char *buf = malloc(len);
        if (buf && nvs_get_str(storage, "wifi_list", buf, &len) == ESP_OK) {
            cJSON *arr = cJSON_Parse(buf);
            if (cJSON_IsArray(arr)) {
                loaded_nvs = true;
                cJSON *item = NULL;
                cJSON_ArrayForEach(item, arr) {
                    if (wifi_profile_count >= U2_MAX_WIFI_PROFILES)
                        break;
                    cJSON *s = cJSON_GetObjectItemCaseSensitive(item, "s");
                    cJSON *p = cJSON_GetObjectItemCaseSensitive(item, "p");
                    cJSON *a = cJSON_GetObjectItemCaseSensitive(item, "a");
                    if (cJSON_IsString(s) && s->valuestring[0] && strlen(s->valuestring) <= 32) {
                        u2_wifi_profile_t *dst = &wifi_profiles[wifi_profile_count++];
                        strlcpy(dst->ssid, s->valuestring, sizeof(dst->ssid));
                        strlcpy(dst->password, cJSON_IsString(p) ? p->valuestring : "",
                                sizeof(dst->password));
                        dst->auto_connect = cJSON_IsBool(a) ? cJSON_IsTrue(a) : true;
                    }
                }
            }
            cJSON_Delete(arr);
        }
        free(buf);
    }
    cJSON *cur_ssid = persisted ? cJSON_GetObjectItemCaseSensitive(persisted, "wifi.ssid") : NULL;
    cJSON *cur_pass = persisted ? cJSON_GetObjectItemCaseSensitive(persisted, "wifi.password") : NULL;
    if (!loaded_nvs && cJSON_IsString(cur_ssid) && cur_ssid->valuestring[0]) {
        strlcpy(wifi_profiles[0].ssid, cur_ssid->valuestring, sizeof(wifi_profiles[0].ssid));
        strlcpy(wifi_profiles[0].password, cJSON_IsString(cur_pass) ? cur_pass->valuestring : "",
                sizeof(wifi_profiles[0].password));
        wifi_profiles[0].auto_connect = true;
        wifi_profile_count = 1;
        wifi_profiles_save_nvs();
    } else {
        wifi_profiles_sync();
    }
}
static int wifi_profile_find(const char *ssid) {
    if (!ssid || !ssid[0])
        return -1;
    for (size_t i = 0; i < wifi_profile_count; i++)
        if (!strcmp(wifi_profiles[i].ssid, ssid))
            return (int)i;
    return -1;
}
static cJSON *probe_to_json(const u2_net_probe_t *probe) {
    cJSON *o = cJSON_CreateObject();
    const char *st = probe->state == 2 ? "online"
                     : probe->state == 3 ? "offline"
                     : probe->state == 1 ? "checking"
                                         : "idle";
    cJSON_AddStringToObject(o, "state", st);
    cJSON_AddBoolToObject(o, "ok", probe->ok);
    if (probe->baidu_ms >= -1)
        cJSON_AddNumberToObject(o, "baidu_ms", probe->baidu_ms);
    else
        cJSON_AddNullToObject(o, "baidu_ms");
    if (probe->ustc_ms >= -1)
        cJSON_AddNumberToObject(o, "ustc_ms", probe->ustc_ms);
    else
        cJSON_AddNullToObject(o, "ustc_ms");
    cJSON_AddNumberToObject(o, "checked_at_ms", (double)probe->checked_at_ms);
    return o;
}
static cJSON *wifi_profiles_json(void) {
    cJSON *net = u2_network_state();
    cJSON *o = cJSON_CreateObject();
    cJSON *ssid_item = cJSON_GetObjectItemCaseSensitive(net, "ssid");
    cJSON *wifi_conn = cJSON_GetObjectItemCaseSensitive(net, "wifi_connected");
    cJSON *wifi_ip = cJSON_GetObjectItemCaseSensitive(net, "wifi_ip_ready");
    cJSON *conn = cJSON_GetObjectItemCaseSensitive(net, "connected");
    if (cJSON_IsString(ssid_item))
        cJSON_AddStringToObject(o, "active_ssid", ssid_item->valuestring);
    else
        cJSON_AddNullToObject(o, "active_ssid");
    char target_ssid[33] = {0};
    u2_network_active_ssid(target_ssid, sizeof(target_ssid));
    cJSON_AddStringToObject(o, "target_ssid", target_ssid);
    cJSON_AddBoolToObject(o, "wifi_connected", cJSON_IsTrue(wifi_conn));
    cJSON_AddBoolToObject(o, "wifi_ip_ready", cJSON_IsTrue(wifi_ip));
    cJSON_AddBoolToObject(o, "connected", cJSON_IsTrue(conn));
    u2_net_probe_t probe;
    u2_network_probe_snapshot(&probe);
    cJSON_AddItemToObject(o, "probe", probe_to_json(&probe));
    cJSON *list = cJSON_AddArrayToObject(o, "profiles");
    for (size_t i = 0; i < wifi_profile_count; i++) {
        cJSON *item = cJSON_CreateObject();
        cJSON_AddStringToObject(item, "ssid", wifi_profiles[i].ssid);
        cJSON_AddBoolToObject(item, "auto_connect", wifi_profiles[i].auto_connect);
        cJSON_AddBoolToObject(item, "has_password", wifi_profiles[i].password[0] != 0);
        cJSON_AddItemToArray(list, item);
    }
    cJSON_Delete(net);
    return o;
}
static const char *validate_wifi_creds(const char *ssid, const char *password) {
    if (!ssid || !ssid[0] || strlen(ssid) > 32 || !valid_printable_utf8(ssid))
        return "Wi-Fi SSID must be 1-32 printable UTF-8 bytes";
    if (password && !valid_printable_utf8(password))
        return "Wi-Fi password must not contain control characters";
    size_t plen = password ? strlen(password) : 0;
    if (plen > 64 || (plen > 0 && plen < 8))
        return "Wi-Fi password must be empty or 8-64 bytes";
    if (plen == 64) {
        for (size_t i = 0; i < 64; i++)
            if (!((password[i] >= '0' && password[i] <= '9') ||
                  (password[i] >= 'a' && password[i] <= 'f') ||
                  (password[i] >= 'A' && password[i] <= 'F')))
                return "64-byte Wi-Fi key must be hex";
    }
    return NULL;
}
static cJSON *capabilities(void) {
    cJSON *o = cJSON_CreateObject();
    cJSON_AddStringToObject(o, "model", "ESP32-S3");
    cJSON_AddStringToObject(o, "firmware", esp_app_get_description()->version);
    cJSON_AddNumberToObject(o, "protocol_version", 1);
    cJSON_AddNumberToObject(o, "security_version", 2);
    cJSON_AddNumberToObject(o, "max_connections", U2_DATA_CHANNELS);
    cJSON_AddNumberToObject(o, "logical_channels", U2_CHANNELS);
    cJSON_AddNumberToObject(o, "log_read_rate_max_per_second", 2);
    cJSON_AddNumberToObject(o, "max_rpc_payload", 3800);
    cJSON_AddNumberToObject(o, "ota_chunk_bytes", 1024);
    const esp_partition_t *next_ota = esp_ota_get_next_update_partition(NULL);
    cJSON_AddNumberToObject(o, "ota_max_bytes", next_ota ? next_ota->size : 0x380000);
    cJSON_AddBoolToObject(o, "config_schema_paged", true);
    cJSON *detail = cJSON_AddArrayToObject(o, "state_detail_sections");
    cJSON_AddItemToArray(detail, cJSON_CreateString("cellular"));
    cJSON_AddItemToArray(detail, cJSON_CreateString("connections"));
    cJSON_AddStringToObject(o, "transport", U2_TRANSPORT_NAME);
    cJSON_AddBoolToObject(o, "uart_configuration_supported", U2_UART_ACTIVE);
    cJSON_AddBoolToObject(o, "spi", false);
    cJSON_AddBoolToObject(o, "multi_target", true);
    cJSON_AddBoolToObject(o, "provisioned", provisioned);
    uint32_t flash_size = 0;
    if (esp_flash_get_size(NULL, &flash_size) == ESP_OK)
        cJSON_AddNumberToObject(o, "flash_bytes", flash_size);
    else
        cJSON_AddNullToObject(o, "flash_bytes");
    cJSON_AddNumberToObject(o, "psram_bytes", esp_psram_get_size());
    cJSON *pins = cJSON_AddObjectToObject(o, "build");
    cJSON_AddNumberToObject(pins, "uart.number", CONFIG_U2_UART_NUM);
    cJSON_AddNumberToObject(pins, "uart.tx", CONFIG_U2_UART_TX);
    cJSON_AddNumberToObject(pins, "uart.rx", CONFIG_U2_UART_RX);
    cJSON_AddNumberToObject(pins, "uart.rts", CONFIG_U2_UART_RTS);
    cJSON_AddNumberToObject(pins, "uart.cts", CONFIG_U2_UART_CTS);
    cJSON_AddNumberToObject(pins, "spi.mosi", CONFIG_U2_SPI_MOSI);
    cJSON_AddNumberToObject(pins, "spi.miso", CONFIG_U2_SPI_MISO);
    cJSON_AddNumberToObject(pins, "spi.clk", CONFIG_U2_SPI_CLK);
    cJSON_AddNumberToObject(pins, "spi.cs", CONFIG_U2_SPI_CS);
    u2_cellular_add_capabilities(o);
    return o;
}
static cJSON *state(void) {
    cJSON *o = cJSON_CreateObject();
    u2_telemetry_sample telemetry;
    u2_telemetry_snapshot(&telemetry);
    uint8_t mac[6];
    esp_read_mac(mac, ESP_MAC_WIFI_STA);
    char id[18];
    snprintf(id, sizeof(id), "%02x:%02x:%02x:%02x:%02x:%02x", mac[0], mac[1], mac[2], mac[3],
             mac[4], mac[5]);
    cJSON_AddStringToObject(o, "device_id", id);
    cJSON_AddStringToObject(o, "transport", U2_TRANSPORT_NAME);
    cJSON_AddNumberToObject(o, "sample_time_ms", esp_timer_get_time() / 1000);
    cJSON_AddNumberToObject(o, "uptime_ms", esp_timer_get_time() / 1000);
    cJSON_AddNumberToObject(o, "reset_reason", esp_reset_reason());
    cJSON_AddNumberToObject(o, "revision", revision);
    cJSON_AddNumberToObject(o, "session", u2_session);
    cJSON_AddBoolToObject(o, "authenticated", u2_authenticated);
    cJSON *uart = cJSON_AddObjectToObject(o, "uart");
    cJSON_AddBoolToObject(uart, "active", U2_UART_ACTIVE);
    cJSON_AddNumberToObject(
        uart, "baud",
        U2_UART_ACTIVE ? u2_uart_active_baud()
                       : cJSON_GetObjectItemCaseSensitive(effective, "uart.baud")->valueint);
    cJSON_AddBoolToObject(
        uart, "flow_control",
        U2_UART_ACTIVE
            ? u2_uart_active_flow()
            : cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(effective, "uart.flow_control")));
    cJSON_AddNumberToObject(uart, "controller", CONFIG_U2_UART_NUM);
    cJSON_AddNumberToObject(uart, "tx_gpio", CONFIG_U2_UART_TX);
    cJSON_AddNumberToObject(uart, "rx_gpio", CONFIG_U2_UART_RX);
    cJSON_AddNumberToObject(uart, "rts_gpio", CONFIG_U2_UART_RTS);
    cJSON_AddNumberToObject(uart, "cts_gpio", CONFIG_U2_UART_CTS);
    if (telemetry.temperature_valid)
        cJSON_AddNumberToObject(o, "temperature_celsius", telemetry.temperature_celsius);
    else
        cJSON_AddNullToObject(o, "temperature_celsius");
    cJSON *mem = cJSON_AddObjectToObject(o, "memory");
    if (telemetry.internal_valid)
        cJSON_AddNumberToObject(mem, "internal_free", telemetry.internal_free_bytes);
    else
        cJSON_AddNullToObject(mem, "internal_free");
    cJSON_AddNumberToObject(mem, "internal_min_free",
                            heap_caps_get_minimum_free_size(MALLOC_CAP_INTERNAL));
    if (telemetry.psram_valid)
        cJSON_AddNumberToObject(mem, "psram_free", telemetry.psram_free_bytes);
    else
        cJSON_AddNullToObject(mem, "psram_free");
    cJSON_AddNumberToObject(mem, "largest_internal_block",
                            heap_caps_get_largest_free_block(MALLOC_CAP_INTERNAL));
    cJSON_AddNumberToObject(mem, "tasks", uxTaskGetNumberOfTasks());

    cJSON *hardware = cJSON_AddObjectToObject(o, "telemetry");
    cJSON_AddNumberToObject(hardware, "sampled_at_ms", telemetry.sampled_at_ms);
    cJSON_AddStringToObject(hardware, "source", "esp-idf");
    cJSON *cpu = cJSON_AddObjectToObject(hardware, "cpu");
    if (telemetry.cpu_valid)
        cJSON_AddNumberToObject(cpu, "average_percent", telemetry.cpu_average_percent);
    else
        cJSON_AddNullToObject(cpu, "average_percent");
    cJSON *cores = cJSON_AddArrayToObject(cpu, "per_core_percent");
    for (int core = 0; core < telemetry.cpu_core_count; core++) {
        if (telemetry.cpu_valid)
            cJSON_AddItemToArray(cores, cJSON_CreateNumber(telemetry.cpu_percent[core]));
        else
            cJSON_AddItemToArray(cores, cJSON_CreateNull());
    }
    cJSON_AddStringToObject(cpu, "source", "freertos_idle_runtime");
    cJSON_AddBoolToObject(cpu, "valid", telemetry.cpu_valid);
    if (telemetry.cpu_valid)
        cJSON_AddNullToObject(cpu, "reason");
    else
        cJSON_AddStringToObject(cpu, "reason", telemetry.cpu_reason);

    cJSON *memory = cJSON_AddObjectToObject(hardware, "memory");
    if (telemetry.internal_valid)
        cJSON_AddNumberToObject(memory, "internal_total_bytes", telemetry.internal_total_bytes);
    else
        cJSON_AddNullToObject(memory, "internal_total_bytes");
    if (telemetry.internal_valid)
        cJSON_AddNumberToObject(memory, "internal_free_bytes", telemetry.internal_free_bytes);
    else
        cJSON_AddNullToObject(memory, "internal_free_bytes");
    if (telemetry.psram_valid)
        cJSON_AddNumberToObject(memory, "psram_total_bytes", telemetry.psram_total_bytes);
    else
        cJSON_AddNullToObject(memory, "psram_total_bytes");
    if (telemetry.psram_valid)
        cJSON_AddNumberToObject(memory, "psram_free_bytes", telemetry.psram_free_bytes);
    else
        cJSON_AddNullToObject(memory, "psram_free_bytes");
    cJSON_AddStringToObject(memory, "source", "esp_heap_caps");
    cJSON_AddBoolToObject(memory, "internal_valid", telemetry.internal_valid);
    cJSON_AddBoolToObject(memory, "psram_valid", telemetry.psram_valid);
    cJSON_AddBoolToObject(memory, "valid", telemetry.memory_valid);
    if (telemetry.memory_valid)
        cJSON_AddNullToObject(memory, "reason");
    else
        cJSON_AddStringToObject(memory, "reason", telemetry.memory_reason);

    cJSON *temperature = cJSON_AddObjectToObject(hardware, "temperature");
    if (telemetry.temperature_valid)
        cJSON_AddNumberToObject(temperature, "celsius", telemetry.temperature_celsius);
    else
        cJSON_AddNullToObject(temperature, "celsius");
    cJSON_AddStringToObject(temperature, "source", "esp_driver_tsens");
    cJSON_AddBoolToObject(temperature, "valid", telemetry.temperature_valid);
    if (telemetry.temperature_valid)
        cJSON_AddNullToObject(temperature, "reason");
    else
        cJSON_AddStringToObject(temperature, "reason", telemetry.temperature_reason);
#if CONFIG_FREERTOS_USE_TRACE_FACILITY
    UBaseType_t task_capacity = uxTaskGetNumberOfTasks() + 4;
    TaskStatus_t *task_status = u2_buffer_alloc(task_capacity * sizeof(*task_status));
    if (task_status) {
        UBaseType_t task_count = uxTaskGetSystemState(task_status, task_capacity, NULL);
        uint32_t minimum = UINT32_MAX;
        for (unsigned i = 0; i < task_count; i++)
            if (task_status[i].usStackHighWaterMark < minimum)
                minimum = task_status[i].usStackHighWaterMark;
        if (task_count)
            cJSON_AddNumberToObject(mem, "minimum_task_stack_free", minimum);
        free(task_status);
    }
#endif
    cJSON *link = cJSON_AddObjectToObject(o, "link");
    u2_link_stats link_stats = u2_stats_snapshot();
#define STAT(k) cJSON_AddNumberToObject(link, #k, link_stats.k)
    STAT(rx_bytes);
    STAT(tx_bytes);
    STAT(rx_frames);
    STAT(tx_frames);
    STAT(crc_errors);
    STAT(framing_errors);
    STAT(retries);
    STAT(duplicates);
    STAT(queue_full);
    STAT(resets);
#undef STAT
    cJSON *q = cJSON_AddArrayToObject(link, "rx_queue_depth");
    for (int i = 0; i < U2_CHANNELS; i++)
        cJSON_AddItemToArray(q,
                             cJSON_CreateNumber(u2_rx[i] ? uxQueueMessagesWaiting(u2_rx[i]) : 0));
    cJSON *log_state = cJSON_AddObjectToObject(o, "logs");
    taskENTER_CRITICAL(&log_guard);
    uint64_t retained_logs = log_next > 32 ? 32 : log_next - 1;
    taskEXIT_CRITICAL(&log_guard);
    cJSON_AddNumberToObject(log_state, "retained_events", retained_logs);
    cJSON_AddItemToObject(o, "network", u2_network_state());
    cJSON *update = cJSON_AddObjectToObject(o, "ota");
    cJSON_AddBoolToObject(update, "active", ota_active);
    cJSON_AddNumberToObject(update, "size", ota_size);
    cJSON_AddNumberToObject(update, "offset", ota_offset);
    const esp_partition_t *p = esp_ota_get_running_partition();
    if (p)
        cJSON_AddStringToObject(update, "running_partition", p->label);
    esp_ota_img_states_t img;
    if (p && esp_ota_get_state_partition(p, &img) == ESP_OK)
        cJSON_AddNumberToObject(update, "image_state", img);
    nvs_stats_t ns;
    if (nvs_get_stats(NULL, &ns) == ESP_OK) {
        cJSON *s = cJSON_AddObjectToObject(o, "storage");
        cJSON_AddNumberToObject(s, "used_entries", ns.used_entries);
        cJSON_AddNumberToObject(s, "free_entries", ns.free_entries);
    }
    cJSON *crash = cJSON_AddObjectToObject(o, "crash");
    size_t addr = 0, sz = 0;
    bool has_crash = esp_core_dump_image_get(&addr, &sz) == ESP_OK;
    cJSON_AddBoolToObject(crash, "available", has_crash);
    cJSON_AddNumberToObject(crash, "size_bytes", has_crash ? sz : 0);
    cJSON *valid = cJSON_AddObjectToObject(o, "validity");
    cJSON_AddStringToObject(valid, "wifi.rssi_dbm", "null while disconnected");
    cJSON_AddStringToObject(valid, "temperature", telemetry.temperature_valid
                                                       ? "sampled by esp_driver_tsens"
                                                       : telemetry.temperature_reason);
    cJSON_AddStringToObject(valid, "cpu", telemetry.cpu_valid ? "sampled by FreeRTOS idle runtime"
                                                                  : telemetry.cpu_reason);
    cJSON_AddStringToObject(valid, "memory", telemetry.memory_valid ? "sampled by esp_heap_caps"
                                                                        : telemetry.memory_reason);
    return o;
}
static void abort_ota(void) {
    if (ota_active) {
        esp_ota_abort(ota_handle);
        psa_hash_abort(&ota_hash);
    }
    ota_active = false;
    ota_size = ota_offset = 0;
}
#if CONFIG_FREERTOS_USE_TRACE_FACILITY
static int compare_task_number(const void *left, const void *right) {
    const TaskStatus_t *a = left, *b = right;
    return (a->xTaskNumber > b->xTaskNumber) - (a->xTaskNumber < b->xTaskNumber);
}
#endif
static cJSON *task_diagnostics(cJSON *params, const char **error) {
#if CONFIG_FREERTOS_USE_TRACE_FACILITY
    cJSON *off = cJSON_GetObjectItemCaseSensitive(params, "offset");
    cJSON *after = cJSON_GetObjectItemCaseSensitive(params, "after_id");
    bool cursor = after != NULL;
    uint32_t after_id = 0;
    if (cursor) {
        if (!cJSON_IsNumber(after) || after->valuedouble < 0 ||
            after->valuedouble > UINT32_MAX ||
            after->valuedouble != (double)(uint32_t)after->valuedouble) {
            *error = "Invalid task ID cursor";
            return NULL;
        }
        after_id = (uint32_t)after->valuedouble;
    }
    int start = cJSON_IsNumber(off) ? off->valueint : 0;
    UBaseType_t capacity = uxTaskGetNumberOfTasks() + 4;
    TaskStatus_t *s = u2_buffer_alloc(capacity * sizeof(*s));
    if (!s) {
        *error = "Task snapshot allocation failed";
        return NULL;
    }
    UBaseType_t count = uxTaskGetSystemState(s, capacity, NULL);
    if (!count || (!cursor && (start < 0 || start > count))) {
        free(s);
        *error = "Task list changed or invalid offset; retry snapshot";
        return NULL;
    }
    // FreeRTOS groups tasks by current scheduling state, so its iteration order
    // changes while callers page through the list. IDs provide stable ordering.
    qsort(s, count, sizeof(*s), compare_task_number);
    // An offset into a fresh snapshot skips survivors when earlier tasks vanish.
    // IDs are monotonic within this boot; resume after the last returned ID.
    if (cursor) {
        start = 0;
        while (start < count && s[start].xTaskNumber <= after_id)
            start++;
    }
    cJSON *o = cJSON_CreateObject(), *a = cJSON_AddArrayToObject(o, "items");
    int end = start + 12;
    if (end > count)
        end = count;
    for (int i = start; i < end; i++) {
        cJSON *v = cJSON_CreateObject();
        cJSON_AddStringToObject(v, "name", s[i].pcTaskName);
        cJSON_AddNumberToObject(v, "id", s[i].xTaskNumber);
        cJSON_AddNumberToObject(v, "state", s[i].eCurrentState);
        cJSON_AddNumberToObject(v, "priority", s[i].uxCurrentPriority);
        cJSON_AddNumberToObject(v, "stack_free_bytes", s[i].usStackHighWaterMark);
        cJSON_AddItemToArray(a, v);
    }
    if (end < count) {
        cJSON_AddNumberToObject(o, "next_offset", end);
        cJSON_AddNumberToObject(o, "next_after_id", s[end - 1].xTaskNumber);
    } else {
        cJSON_AddNullToObject(o, "next_offset");
        cJSON_AddNullToObject(o, "next_after_id");
    }
    free(s);
    return o;
#else
    *error = "Task tracing disabled at build time";
    return NULL;
#endif
}
static cJSON *rpc_execute(uint32_t session, const char *method, cJSON *params, const char **error) {
    if (!strcmp(method, "config.reset")) {
        if (applied) {
            *error = "Rollback or confirm current transaction first";
            return NULL;
        }
        wifi_profile_count = 0;
        memset(wifi_profiles, 0, sizeof(wifi_profiles));
        nvs_erase_key(storage, "wifi_list");
        nvs_commit(storage);
        wifi_profiles_sync();
        cJSON_Delete(desired);
        desired = defaults();
        method = "config.apply";
    }
    if (!strcmp(method, "target.set")) {
        cJSON *h = cJSON_GetObjectItemCaseSensitive(params, "host"),
              *p = cJSON_GetObjectItemCaseSensitive(params, "port");
        if (!cJSON_IsString(h) || !cJSON_IsNumber(p) || p->valuedouble != p->valueint ||
            u2_target_set(session, h->valuestring, p->valueint) != ESP_OK) {
            *error = "Invalid target hostname/port";
            return NULL;
        }
        return cJSON_CreateTrue();
    }
    if (!strcmp(method, "targets.set")) {
        cJSON *targets = cJSON_GetObjectItemCaseSensitive(params, "targets");
        esp_err_t err = u2_targets_set(session, targets);
        if (err != ESP_OK) {
            *error = err == ESP_ERR_NO_MEM ? "Out of memory storing targets" : "Invalid targets list";
            return NULL;
        }
        return cJSON_CreateTrue();
    }
    if (!strcmp(method, "capabilities"))
        return capabilities();
    if (!strcmp(method, "config.schema")) {
        cJSON *offset = cJSON_GetObjectItemCaseSensitive(params, "offset"),
              *limit = cJSON_GetObjectItemCaseSensitive(params, "limit");
        bool paged = offset || limit;
        int start = cJSON_IsNumber(offset) ? offset->valueint : 0;
        int count = cJSON_IsNumber(limit) ? limit->valueint : FIELD_COUNT;
        if (start < 0 || start > (int)FIELD_COUNT || count < 1 || count > (paged ? 12 : (int)FIELD_COUNT)) {
            *error = "Invalid config schema offset or limit (1-12)";
            return NULL;
        }
        return schema(start, count, paged);
    }
    if (!strcmp(method, "state.schema")) {
        cJSON *offset = cJSON_GetObjectItemCaseSensitive(params, "offset"),
              *limit = cJSON_GetObjectItemCaseSensitive(params, "limit");
        int start = cJSON_IsNumber(offset) ? offset->valueint : 0,
            count = cJSON_IsNumber(limit) ? limit->valueint : 12,
            total = sizeof(state_keys) / sizeof(state_keys[0]);
        if (start < 0 || start > total || count < 1 || count > 12) {
            *error = "Invalid schema offset or limit (1-12)";
            return NULL;
        }
        cJSON *o = cJSON_CreateObject(), *a = cJSON_AddArrayToObject(o, "items");
        int end = start + count;
        if (end > total)
            end = total;
        for (int i = start; i < end; i++) {
            const char *k = state_keys[i];
            cJSON *v = cJSON_CreateObject();
            cJSON_AddStringToObject(v, "key", k);
            cJSON_AddStringToObject(v, "source", "esp-idf");
            cJSON_AddStringToObject(v, "unit",
                                    strstr(k, "bytes") || strstr(k, "free") || strstr(k, "block")
                                        ? "bytes"
                                    : strstr(k, "_ms") ? "milliseconds"
                                    : strstr(k, "dbm") ? "dBm"
                                                       : "value");
            cJSON_AddStringToObject(v, "sample_timestamp", "sample_time_ms");
            cJSON_AddStringToObject(v, "validity",
                                    !strncmp(k, "network.", 8)
                                        ? "Requires Wi-Fi association for radio measurements; "
                                          "address may be 0.0.0.0 while disconnected"
                                        : "valid when device snapshot exists");
            cJSON_AddItemToArray(a, v);
        }
        if (end < total)
            cJSON_AddNumberToObject(o, "next_offset", end);
        else
            cJSON_AddNullToObject(o, "next_offset");
        return o;
    }
    if (!strcmp(method, "config.get"))
        return config_get();
    if (!strcmp(method, "config.defaults")) {
        if (applied) {
            *error = "Transaction already applied";
            return NULL;
        }
        cJSON_Delete(desired);
        desired = defaults();
        return config_get();
    }
    if (!strcmp(method, "config.stage")) {
        if (applied) {
            *error = "Confirm or rollback active transaction first";
            return NULL;
        }
        cJSON *values = cJSON_GetObjectItemCaseSensitive(params, "values");
        if (!cJSON_IsObject(values)) {
            *error = "values must be an object";
            return NULL;
        }
#if !CONFIG_U2_CELLULAR_UART_PPP_DRIVER && !CONFIG_U2_CELLULAR_RNDIS_DRIVER
        cJSON *staged_value;
        cJSON_ArrayForEach(staged_value, values)
            if (!strncmp(staged_value->string, "cellular.", 9)) {
                *error = "Cellular configuration is unsupported by this firmware build";
                return NULL;
            }
#endif
        if (!U2_UART_ACTIVE && (cJSON_GetObjectItemCaseSensitive(values, "uart.baud") ||
                                cJSON_GetObjectItemCaseSensitive(values, "uart.flow_control"))) {
            *error = "UART configuration is unsupported on native USB transport";
            return NULL;
        }
        cJSON *candidate = cJSON_Duplicate(desired, true), *v;
        const char *uartkeys[] = {"uart.baud", "uart.flow_control"};
        for (int i = 0; i < 2; i++)
            if (!cJSON_GetObjectItemCaseSensitive(values, uartkeys[i]))
                cJSON_ReplaceItemInObject(
                    candidate, uartkeys[i],
                    cJSON_Duplicate(cJSON_GetObjectItemCaseSensitive(effective, uartkeys[i]),
                                    true));
        cJSON_ArrayForEach(v, values) {
            cJSON_DeleteItemFromObjectCaseSensitive(candidate, v->string);
            cJSON_AddItemToObject(candidate, v->string, cJSON_Duplicate(v, true));
        }
        *error = validate(candidate);
        if (*error) {
            cJSON_Delete(candidate);
            return NULL;
        }
        cJSON_Delete(desired);
        desired = candidate;
        return config_get();
    }
    if (!strcmp(method, "config.apply")) {
        if (applied) {
            *error = "Already awaiting confirmation";
            return NULL;
        }
        if (!U2_UART_ACTIVE &&
            (cJSON_GetObjectItemCaseSensitive(desired, "uart.baud")->valueint != 115200 ||
             cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(desired, "uart.flow_control")))) {
            *error = "UART configuration is unsupported on native USB transport";
            return NULL;
        }
        char *json = cJSON_PrintUnformatted(desired);
        if (!json) {
            *error = "No memory";
            return NULL;
        }
        esp_err_t e = nvs_set_str(storage, "candidate", json);
        free(json);
        if (e == ESP_OK)
            e = nvs_commit(storage);
        if (e != ESP_OK) {
            *error = "NVS staging failed";
            return NULL;
        }
        bool network_changed = false;
        for (size_t i = 0; i < FIELD_COUNT; i++)
            if ((!strncmp(fields[i].key, "wifi.", 5) || !strncmp(fields[i].key, "ip.", 3) ||
                 !strncmp(fields[i].key, "cellular.", 9) ||
                 !strcmp(fields[i].key, "uplink.preference")) &&
                !cJSON_Compare(cJSON_GetObjectItemCaseSensitive(effective, fields[i].key),
                               cJSON_GetObjectItemCaseSensitive(desired, fields[i].key), true))
                network_changed = true;
        cJSON *old_baud =
                  cJSON_Duplicate(cJSON_GetObjectItemCaseSensitive(effective, "uart.baud"), true),
              *old_flow = cJSON_Duplicate(
                  cJSON_GetObjectItemCaseSensitive(effective, "uart.flow_control"), true);
        bool uart_changed =
            !cJSON_Compare(old_baud, cJSON_GetObjectItemCaseSensitive(desired, "uart.baud"),
                           true) ||
            !cJSON_Compare(old_flow, cJSON_GetObjectItemCaseSensitive(desired, "uart.flow_control"),
                           true);
        applied = true;
        confirm_deadline = esp_timer_get_time() + 30000000;
        switch_at = uart_changed ? esp_timer_get_time() + 1000000 : 0;
        cJSON_Delete(effective);
        effective = cJSON_Duplicate(desired, true);
        cJSON_ReplaceItemInObject(effective, "uart.baud", old_baud);
        cJSON_ReplaceItemInObject(effective, "uart.flow_control", old_flow);
        sync_atomic_timeouts(effective);
        if (network_changed && u2_network_config(desired) != ESP_OK) {
            switch_at = 0;
            rollback_at = esp_timer_get_time() + 1000000;
            *error = "Network configuration failed; rollback scheduled";
            return NULL;
        }
        esp_log_level_set("*", cJSON_GetObjectItemCaseSensitive(desired, "logs.level")->valueint);
        esp_log_level_set("protocomm", ESP_LOG_WARN);
        esp_log_level_set("security2", ESP_LOG_WARN);
        esp_log_level_set("srp6a", ESP_LOG_WARN);
        u2_log("config.applied", "Awaiting confirmation for 30 seconds");
        return config_get();
    }
    if (!strcmp(method, "wifi.profiles.list"))
        return wifi_profiles_json();
    if (!strcmp(method, "wifi.profiles.save")) {
        cJSON *s = cJSON_GetObjectItemCaseSensitive(params, "ssid"),
              *pm = cJSON_GetObjectItemCaseSensitive(params, "password_mode"),
              *p = cJSON_GetObjectItemCaseSensitive(params, "password"),
              *ac = cJSON_GetObjectItemCaseSensitive(params, "auto_connect"),
              *cn = cJSON_GetObjectItemCaseSensitive(params, "connect_now");
        if (!cJSON_IsString(s) || !s->valuestring[0] || strlen(s->valuestring) > 32) {
            *error = "Wi-Fi SSID must be 1-32 bytes";
            return NULL;
        }
        const char *ssid = s->valuestring;
        const char *mode = cJSON_IsString(pm) ? pm->valuestring : "replace";
        int idx = wifi_profile_find(ssid);
        char next_pass[65] = {0};
        if (!strcmp(mode, "keep")) {
            if (idx < 0) {
                *error = "Saved Wi-Fi profile not found for keep password mode";
                return NULL;
            }
            strlcpy(next_pass, wifi_profiles[idx].password, sizeof(next_pass));
        } else if (!strcmp(mode, "open")) {
            next_pass[0] = 0;
        } else if (!strcmp(mode, "replace")) {
            const char *pw = cJSON_IsString(p) ? p->valuestring : "";
            strlcpy(next_pass, pw, sizeof(next_pass));
        } else {
            *error = "Invalid password_mode";
            return NULL;
        }
        *error = validate_wifi_creds(ssid, next_pass);
        if (*error)
            return NULL;
        bool auto_conn = cJSON_IsBool(ac) ? cJSON_IsTrue(ac) : true;
        bool connect_now = cJSON_IsBool(cn) ? cJSON_IsTrue(cn) : true;
        if (applied && connect_now) {
            *error = "Confirm or rollback active transaction first";
            return NULL;
        }
        u2_wifi_profile_t staged[U2_MAX_WIFI_PROFILES];
        memset(staged, 0, sizeof(staged));
        for (size_t i = 0; i < wifi_profile_count; i++)
            staged[i] = wifi_profiles[i];
        size_t staged_count = wifi_profile_count;
        if (idx < 0) {
            if (staged_count >= U2_MAX_WIFI_PROFILES) {
                *error = "Maximum 8 saved Wi-Fi profiles reached; delete one first";
                return NULL;
            }
            idx = (int)staged_count++;
            strlcpy(staged[idx].ssid, ssid, sizeof(staged[idx].ssid));
        }
        strlcpy(staged[idx].password, next_pass, sizeof(staged[idx].password));
        staged[idx].auto_connect = auto_conn;
        if (!wifi_profiles_commit_nvs(staged, staged_count)) {
            *error = "Failed to save Wi-Fi profile to NVS";
            return NULL;
        }
        if (connect_now) {
            if (u2_network_switch_wifi(ssid, next_pass, true) != ESP_OK) {
                *error = "Failed to initiate Wi-Fi connection";
                return NULL;
            }
            cJSON_ReplaceItemInObjectCaseSensitive(persisted, "wifi.ssid", cJSON_CreateString(ssid));
            cJSON_ReplaceItemInObjectCaseSensitive(persisted, "wifi.password",
                                                   cJSON_CreateString(next_pass));
            cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.ssid", cJSON_CreateString(ssid));
            cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.password",
                                                   cJSON_CreateString(next_pass));
            cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.ssid", cJSON_CreateString(ssid));
            cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.password",
                                                   cJSON_CreateString(next_pass));
            if (save_active(persisted))
                revision++;
            wifi_profiles_sync();
        } else {
            const char *p_ssid =
                cJSON_GetObjectItemCaseSensitive(persisted, "wifi.ssid")->valuestring;
            if (!strcmp(p_ssid, ssid)) {
                cJSON_ReplaceItemInObjectCaseSensitive(persisted, "wifi.password",
                                                       cJSON_CreateString(next_pass));
                if (!applied) {
                    cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.password",
                                                           cJSON_CreateString(next_pass));
                    cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.password",
                                                           cJSON_CreateString(next_pass));
                }
                if (save_active(persisted))
                    revision++;
            }
        }
        sample_at = 0;
        return wifi_profiles_json();
    }
    if (!strcmp(method, "wifi.profiles.switch")) {
        if (applied) {
            *error = "Confirm or rollback active transaction first";
            return NULL;
        }
        cJSON *s = cJSON_GetObjectItemCaseSensitive(params, "ssid");
        if (!cJSON_IsString(s) || !s->valuestring[0]) {
            *error = "Wi-Fi SSID is required";
            return NULL;
        }
        int idx = wifi_profile_find(s->valuestring);
        if (idx < 0) {
            *error = "Saved Wi-Fi profile not found";
            return NULL;
        }
        const char *ssid = wifi_profiles[idx].ssid;
        const char *pass = wifi_profiles[idx].password;
        if (u2_network_switch_wifi(ssid, pass, true) != ESP_OK) {
            *error = "Failed to switch Wi-Fi profile";
            return NULL;
        }
        cJSON_ReplaceItemInObjectCaseSensitive(persisted, "wifi.ssid", cJSON_CreateString(ssid));
        cJSON_ReplaceItemInObjectCaseSensitive(persisted, "wifi.password", cJSON_CreateString(pass));
        cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.ssid", cJSON_CreateString(ssid));
        cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.password", cJSON_CreateString(pass));
        cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.ssid", cJSON_CreateString(ssid));
        cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.password", cJSON_CreateString(pass));
        if (save_active(persisted))
            revision++;
        wifi_profiles_sync();
        sample_at = 0;
        return wifi_profiles_json();
    }
    if (!strcmp(method, "wifi.profiles.delete")) {
        if (applied) {
            *error = "Confirm or rollback active transaction first";
            return NULL;
        }
        cJSON *s = cJSON_GetObjectItemCaseSensitive(params, "ssid");
        if (!cJSON_IsString(s) || !s->valuestring[0]) {
            *error = "Wi-Fi SSID is required";
            return NULL;
        }
        int idx = wifi_profile_find(s->valuestring);
        if (idx < 0) {
            *error = "Saved Wi-Fi profile not found";
            return NULL;
        }
        char deleted_ssid[33];
        strlcpy(deleted_ssid, wifi_profiles[idx].ssid, sizeof(deleted_ssid));
        u2_wifi_profile_t staged[U2_MAX_WIFI_PROFILES];
        memset(staged, 0, sizeof(staged));
        size_t staged_count = 0;
        for (size_t i = 0; i < wifi_profile_count; i++) {
            if ((int)i != idx)
                staged[staged_count++] = wifi_profiles[i];
        }
        if (!wifi_profiles_commit_nvs(staged, staged_count)) {
            *error = "Failed to delete Wi-Fi profile from NVS";
            return NULL;
        }
        char active_target[33] = {0};
        u2_network_active_ssid(active_target, sizeof(active_target));
        const char *cur_ssid = cJSON_GetObjectItemCaseSensitive(effective, "wifi.ssid")->valuestring;
        if (!strcmp(deleted_ssid, active_target) || !strcmp(deleted_ssid, cur_ssid)) {
            int fallback = -1;
            for (size_t i = 0; i < wifi_profile_count; i++) {
                if (wifi_profiles[i].auto_connect) {
                    fallback = (int)i;
                    break;
                }
            }
            const char *next_s = fallback >= 0 ? wifi_profiles[fallback].ssid : "";
            const char *next_p = fallback >= 0 ? wifi_profiles[fallback].password : "";
            cJSON_ReplaceItemInObjectCaseSensitive(persisted, "wifi.ssid", cJSON_CreateString(next_s));
            cJSON_ReplaceItemInObjectCaseSensitive(persisted, "wifi.password", cJSON_CreateString(next_p));
            cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.ssid", cJSON_CreateString(next_s));
            cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.password", cJSON_CreateString(next_p));
            cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.ssid", cJSON_CreateString(next_s));
            cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.password", cJSON_CreateString(next_p));
            if (save_active(persisted))
                revision++;
            wifi_profiles_sync();
            if (fallback >= 0)
                u2_network_switch_wifi(next_s, next_p, false);
            else
                u2_network_disconnect_wifi();
        }
        sample_at = 0;
        return wifi_profiles_json();
    }
    if (!strcmp(method, "network.probe")) {
        u2_net_probe_t probe;
        xSemaphoreGiveRecursive(lock);
        u2_network_probe_now(true, &probe);
        xSemaphoreTakeRecursive(lock, portMAX_DELAY);
        sample_at = 0;
        return probe_to_json(&probe);
    }
    if (!strcmp(method, "config.confirm")) {
        if (!applied || switch_at) {
            *error = "No applied transaction or UART switch not complete";
            return NULL;
        }
        if (!save_active(desired)) {
            *error = "Atomic NVS commit failed";
            return NULL;
        }
        revision++;
        cJSON_Delete(persisted);
        persisted = cJSON_Duplicate(desired, true);
        applied = false;
        confirm_deadline = 0;
        nvs_erase_key(storage, "candidate");
        nvs_commit(storage);
        const char *confirmed_ssid =
            cJSON_GetObjectItemCaseSensitive(persisted, "wifi.ssid")->valuestring;
        const char *confirmed_pass =
            cJSON_GetObjectItemCaseSensitive(persisted, "wifi.password")->valuestring;
        if (confirmed_ssid[0]) {
            int p_idx = wifi_profile_find(confirmed_ssid);
            if (p_idx >= 0) {
                strlcpy(wifi_profiles[p_idx].password, confirmed_pass,
                        sizeof(wifi_profiles[p_idx].password));
                wifi_profiles_save_nvs();
            } else if (wifi_profile_count < U2_MAX_WIFI_PROFILES) {
                size_t ni = wifi_profile_count++;
                strlcpy(wifi_profiles[ni].ssid, confirmed_ssid, sizeof(wifi_profiles[ni].ssid));
                strlcpy(wifi_profiles[ni].password, confirmed_pass,
                        sizeof(wifi_profiles[ni].password));
                wifi_profiles[ni].auto_connect = true;
                wifi_profiles_save_nvs();
            }
        }
        wifi_profiles_sync();
        u2_log("config.confirmed", "Configuration persisted");
        return config_get();
    }
    if (!strcmp(method, "config.rollback")) {
        rollback_at = esp_timer_get_time() + 1000000;
        return cJSON_CreateTrue();
    }
    if (!strcmp(method, "state.get")) {
        // A 60-second telemetry interval must not expose pre-change Wi-Fi
        // status during the 30-second confirmation window. Also never serve a
        // snapshot captured before the current serial HELLO session.
        cJSON *cached_session = cJSON_GetObjectItemCaseSensitive(cached_state, "session");
        cJSON *cached_network = cJSON_GetObjectItemCaseSensitive(cached_state, "network");
        cJSON *cached_epoch = cJSON_GetObjectItemCaseSensitive(cached_network, "network_epoch");
        if (applied || !cJSON_IsNumber(cached_session) ||
            (uint32_t)cached_session->valuedouble != u2_session ||
            !cJSON_IsNumber(cached_epoch) ||
            (uint32_t)cached_epoch->valuedouble != u2_network_epoch())
            return state();
        return cJSON_Duplicate(cached_state, true);
    }
    if (!strcmp(method, "state.detail")) {
        cJSON *section = cJSON_GetObjectItemCaseSensitive(params, "section"),
              *offset = cJSON_GetObjectItemCaseSensitive(params, "offset"),
              *limit = cJSON_GetObjectItemCaseSensitive(params, "limit");
        if (!cJSON_IsString(section)) {
            *error = "State detail section is required";
            return NULL;
        }
        int start = cJSON_IsNumber(offset) ? offset->valueint : 0;
        int count = cJSON_IsNumber(limit) ? limit->valueint : 2;
        uint32_t session = u2_session, epoch = u2_network_epoch();
        cJSON *data = u2_network_detail(section->valuestring, start, count, error);
        if (!data)
            return NULL;
        if (session != u2_session || epoch != u2_network_epoch()) {
            cJSON_Delete(data);
            *error = "State changed while detail was sampled; retry";
            return NULL;
        }
        cJSON *reply = cJSON_CreateObject();
        cJSON_AddNumberToObject(reply, "session", session);
        cJSON_AddNumberToObject(reply, "revision", revision);
        cJSON_AddNumberToObject(reply, "network_epoch", epoch);
        cJSON_AddStringToObject(reply, "section", section->valuestring);
        cJSON_AddItemToObject(reply, "data", data);
        return reply;
    }
    if (!strcmp(method, "tasks.get"))
        return task_diagnostics(params, error);
    if (!strcmp(method, "diagnostics")) {
        cJSON *a = cJSON_GetObjectItemCaseSensitive(params, "action");
        if (cJSON_IsString(a) && !strcmp(a->valuestring, "wifi_reconnect")) {
            esp_err_t err = u2_network_reconnect();
            if (err != ESP_OK) {
                *error = esp_err_to_name(err);
                return NULL;
            }
            u2_log("wifi.reconnect_requested", "Authenticated network recovery requested");
            cJSON *result = cJSON_CreateObject();
            cJSON_AddBoolToObject(result, "accepted", true);
            return result;
        }
        if (cJSON_IsString(a) && !strcmp(a->valuestring, "wifi_scan")) {
            xSemaphoreGiveRecursive(lock);
            cJSON *scan = u2_wifi_scan();
            xSemaphoreTakeRecursive(lock, portMAX_DELAY);
            return scan;
        }
        if (cJSON_IsString(a) && !strcmp(a->valuestring, "network_probe")) {
            u2_net_probe_t probe;
            xSemaphoreGiveRecursive(lock);
            u2_network_probe_now(true, &probe);
            xSemaphoreTakeRecursive(lock, portMAX_DELAY);
            sample_at = 0;
            return probe_to_json(&probe);
        }
        if (!a || (cJSON_IsString(a) &&
                   (!strcmp(a->valuestring, "network") || !strcmp(a->valuestring, "health") ||
                    !strcmp(a->valuestring, "snapshot"))))
            return state();
        *error = "Unknown diagnostics action";
        return NULL;
    }
    if (!strcmp(method, "logs.get")) {
        int64_t now = esp_timer_get_time();
        if (now - last_log_response < 500000) {
            *error = "Log polling is limited to 2 responses per second";
            return NULL;
        }
        last_log_response = now;
        uint64_t after = 0;
        cJSON *v = cJSON_GetObjectItemCaseSensitive(params, "after");
        if (v) {
            if (!cJSON_IsNumber(v) || v->valuedouble < 0 ||
                v->valuedouble > 9007199254740991.0) {
                *error = "Invalid log cursor";
                return NULL;
            }
            after = (uint64_t)v->valuedouble;
        }
        log_item *snapshot = u2_buffer_alloc(sizeof(logs));
        if (!snapshot) {
            *error = "No memory for log snapshot";
            return NULL;
        }
        taskENTER_CRITICAL(&log_guard);
        memcpy(snapshot, logs, sizeof(logs));
        uint64_t end = log_next;
        taskEXIT_CRITICAL(&log_guard);
        cJSON *a = cJSON_CreateArray();
        uint64_t start = end > 32 ? end - 32 : 1;
        size_t est_bytes = 32;
        for (uint64_t id = start; id < end; id++) {
            if (id <= after)
                continue;
            unsigned idx = (id - 1) % 32;
            char safe_ev[40], safe_dt[100];
            u2_sanitize_utf8((const uint8_t *)snapshot[idx].event, sizeof(snapshot[idx].event),
                             safe_ev, sizeof(safe_ev));
            u2_sanitize_utf8((const uint8_t *)snapshot[idx].detail, sizeof(snapshot[idx].detail),
                             safe_dt, sizeof(safe_dt));
            size_t item_est = 64 + strlen(safe_ev) * 2 + strlen(safe_dt) * 2;
            if (cJSON_GetArraySize(a) > 0 && est_bytes + item_est > 3200)
                break;
            est_bytes += item_est;
            cJSON *l = cJSON_CreateObject();
            cJSON_AddNumberToObject(l, "id", snapshot[idx].id);
            cJSON_AddNumberToObject(l, "time_ms", snapshot[idx].time);
            cJSON_AddStringToObject(l, "event", safe_ev);
            cJSON_AddStringToObject(l, "detail", safe_dt);
            cJSON_AddItemToArray(a, l);
            if (cJSON_GetArraySize(a) == 16)
                break;
        }
        free(snapshot);
        return a;
    }
    if (!strcmp(method, "device.restart")) {
        restart_at = esp_timer_get_time() + 1000000;
        return cJSON_CreateTrue();
    }
    if (!strcmp(method, "device.self_test")) {
        if (!heap_caps_check_integrity_all(true)) {
            *error = "Heap integrity failed";
            return NULL;
        }
        if (esp_ota_mark_app_valid_cancel_rollback() != ESP_OK) {
            *error = "OTA mark-valid failed";
            return NULL;
        }
        return cJSON_CreateTrue();
    }
    if (!strcmp(method, "crash.read")) {
        size_t addr = 0, size = 0;
        cJSON *o = cJSON_GetObjectItemCaseSensitive(params, "offset");
        int offset = cJSON_IsNumber(o) ? o->valueint : 0;
        if (esp_core_dump_image_get(&addr, &size) != ESP_OK || offset < 0 || offset > size) {
            *error = "No coredump or invalid offset";
            return NULL;
        }
        const esp_partition_t *part = esp_partition_find_first(
            ESP_PARTITION_TYPE_DATA, ESP_PARTITION_SUBTYPE_DATA_COREDUMP, NULL);
        if (!part) {
            *error = "Coredump partition missing";
            return NULL;
        }
        uint8_t bytes[1024], encoded[1370];
        size_t length = size - offset;
        if (length > sizeof(bytes))
            length = sizeof(bytes);
        if (esp_partition_read(part, addr - part->address + offset, bytes, length) != ESP_OK) {
            *error = "Coredump read failed";
            return NULL;
        }
        size_t n = 0;
        if (mbedtls_base64_encode(encoded, sizeof(encoded), &n, bytes, length) != 0) {
            *error = "Coredump encoding failed";
            return NULL;
        }
        encoded[n] = 0;
        cJSON *r = cJSON_CreateObject();
        cJSON_AddNumberToObject(r, "offset", offset);
        cJSON_AddNumberToObject(r, "size", size);
        cJSON_AddStringToObject(r, "data", (char *)encoded);
        cJSON_AddBoolToObject(r, "eof", offset + length == size);
        return r;
    }
    if (!strcmp(method, "crash.clear")) {
        if (esp_core_dump_image_erase() != ESP_OK) {
            *error = "Coredump erase failed";
            return NULL;
        }
        return cJSON_CreateTrue();
    }
    if (!strcmp(method, "ota.begin")) {
        if (ota_active || applied) {
            *error = "Update or configuration transaction active";
            return NULL;
        }
        cJSON *s = cJSON_GetObjectItemCaseSensitive(params, "size"),
              *h = cJSON_GetObjectItemCaseSensitive(params, "sha256");
        ota_partition = esp_ota_get_next_update_partition(NULL);
        if (!cJSON_IsNumber(s) || s->valuedouble != s->valueint || s->valueint < 256 ||
            !ota_partition || s->valueint > ota_partition->size ||
            (h && (!cJSON_IsString(h) || strlen(h->valuestring) != 64))) {
            *error = "Invalid image size or SHA-256";
            return NULL;
        }
        ota_has_hash = h != NULL;
        if (h)
            for (int i = 0; i < 32; i++) {
                char a = h->valuestring[i * 2], b = h->valuestring[i * 2 + 1];
                int x = (a >= '0' && a <= '9')   ? a - '0'
                        : (a >= 'a' && a <= 'f') ? a - 'a' + 10
                                                 : -1;
                int y = (b >= '0' && b <= '9')   ? b - '0'
                        : (b >= 'a' && b <= 'f') ? b - 'a' + 10
                                                 : -1;
                if (x < 0 || y < 0) {
                    *error = "SHA-256 must be lowercase hexadecimal";
                    return NULL;
                }
                ota_expected[i] = (x << 4) | y;
            }
        if (esp_ota_begin(ota_partition, s->valueint, &ota_handle) != ESP_OK) {
            *error = "OTA partition preparation failed";
            return NULL;
        }
        ota_active = true;
        ota_size = s->valueint;
        ota_offset = 0;
        ota_activity = esp_timer_get_time();
        ota_session = session;
        if (psa_hash_setup(&ota_hash, PSA_ALG_SHA_256) != PSA_SUCCESS) {
            abort_ota();
            *error = "Hash initialization failed";
            return NULL;
        }
        return cJSON_CreateTrue();
    }
    if (!strcmp(method, "ota.write")) {
        cJSON *o = cJSON_GetObjectItemCaseSensitive(params, "offset"),
              *d = cJSON_GetObjectItemCaseSensitive(params, "data");
        if (!ota_active || !cJSON_IsNumber(o) || o->valuedouble != ota_offset ||
            !cJSON_IsString(d)) {
            *error = "No OTA or invalid chunk offset/data";
            return NULL;
        }
        uint8_t bytes[1024];
        size_t len = 0;
        if (mbedtls_base64_decode(bytes, sizeof(bytes), &len, (uint8_t *)d->valuestring,
                                  strlen(d->valuestring)) ||
            !len || ota_offset + len > ota_size) {
            *error = "Invalid base64 or oversized chunk";
            return NULL;
        }
        if (esp_ota_write(ota_handle, bytes, len) != ESP_OK ||
            psa_hash_update(&ota_hash, bytes, len) != PSA_SUCCESS) {
            abort_ota();
            *error = "Flash write or hashing failed";
            return NULL;
        }
        ota_offset += len;
        ota_activity = esp_timer_get_time();
        return cJSON_CreateNumber(ota_offset);
    }
    if (!strcmp(method, "ota.end")) {
        if (!ota_active || ota_offset != ota_size) {
            *error = "Image incomplete";
            return NULL;
        }
        cJSON *h = cJSON_GetObjectItemCaseSensitive(params, "sha256");
        if (!ota_has_hash && !h) {
            *error = "Final SHA-256 required";
            return NULL;
        }
        uint8_t supplied[32];
        if (h) {
            if (!cJSON_IsString(h) || strlen(h->valuestring) != 64) {
                *error = "Invalid final SHA-256";
                return NULL;
            }
            for (int i = 0; i < 32; i++) {
                char pair[3] = {h->valuestring[i * 2], h->valuestring[i * 2 + 1], 0};
                char *end;
                unsigned long n = strtoul(pair, &end, 16);
                if (*end || n > 255) {
                    *error = "Invalid final SHA-256";
                    return NULL;
                }
                supplied[i] = n;
            }
            if (ota_has_hash && memcmp(supplied, ota_expected, 32)) {
                abort_ota();
                *error = "Conflicting SHA-256 values";
                return NULL;
            }
            memcpy(ota_expected, supplied, 32);
        }
        uint8_t hash[32];
        size_t hashlen = 0;
        if (psa_hash_finish(&ota_hash, hash, sizeof(hash), &hashlen) != PSA_SUCCESS ||
            hashlen != 32 || memcmp(hash, ota_expected, 32)) {
            abort_ota();
            *error = "Image SHA-256 mismatch";
            return NULL;
        }
        esp_err_t e = esp_ota_end(ota_handle);
        ota_active = false;
        if (e != ESP_OK) {
            *error = "ESP-IDF image verification failed";
            return NULL;
        }
        if (esp_ota_set_boot_partition(ota_partition) != ESP_OK) {
            *error = "Boot partition selection failed";
            return NULL;
        }
        restart_at = esp_timer_get_time() + 2000000;
        return cJSON_CreateTrue();
    }
    if (!strcmp(method, "ota.abort")) {
        abort_ota();
        return cJSON_CreateTrue();
    }
    *error = "Unknown method";
    return NULL;
}
static esp_err_t rpc_reply_error_json(const cJSON *id_item, const char *code, const char *msg,
                                      uint8_t **output, ssize_t *outlen) {
    cJSON *resp = cJSON_CreateObject();
    if (resp) {
        if (id_item && (cJSON_IsNumber(id_item) ||
                        (cJSON_IsString(id_item) && strlen(id_item->valuestring) <= 32) ||
                        cJSON_IsNull(id_item))) {
            cJSON_AddItemToObject(resp, "id", cJSON_Duplicate(id_item, true));
        } else {
            cJSON_AddNullToObject(resp, "id");
        }
        cJSON *e = cJSON_AddObjectToObject(resp, "error");
        cJSON_AddStringToObject(e, "code", code);
        cJSON_AddStringToObject(e, "message", msg);
        char *json = cJSON_PrintUnformatted(resp);
        cJSON_Delete(resp);
        if (json) {
            *output = (uint8_t *)json;
            *outlen = strlen(json);
            return ESP_OK;
        }
    }
    char *fallback = strdup("{\"id\":null,\"error\":{\"code\":\"device_error\",\"message\":\"RPC failed\"}}");
    if (!fallback)
        return ESP_ERR_NO_MEM;
    *output = (uint8_t *)fallback;
    *outlen = strlen(fallback);
    return ESP_OK;
}
static esp_err_t rpc_handler(uint32_t session, const uint8_t *input, ssize_t length,
                             uint8_t **output, ssize_t *outlen, void *arg) {
    (void)arg;
    cJSON *request = cJSON_ParseWithLength((const char *)input, length);
    if (!cJSON_IsObject(request)) {
        cJSON_Delete(request);
        return rpc_reply_error_json(NULL, "invalid_request", "Malformed JSON-RPC object", output,
                                    outlen);
    }
    cJSON *method = cJSON_GetObjectItemCaseSensitive(request, "method"),
          *params = cJSON_GetObjectItemCaseSensitive(request, "params"),
          *id = cJSON_GetObjectItemCaseSensitive(request, "id");
    if (id && (!cJSON_IsNumber(id) && !cJSON_IsString(id) && !cJSON_IsNull(id))) {
        cJSON_Delete(request);
        return rpc_reply_error_json(NULL, "invalid_request", "Invalid RPC id type", output, outlen);
    }
    if (cJSON_IsString(id) && strlen(id->valuestring) > 32) {
        cJSON_Delete(request);
        return rpc_reply_error_json(NULL, "invalid_request", "RPC id exceeds 32 bytes", output,
                                    outlen);
    }
    if (!cJSON_IsString(method)) {
        esp_err_t ret =
            rpc_reply_error_json(id, "invalid_request", "RPC method must be a string", output, outlen);
        cJSON_Delete(request);
        return ret;
    }
    if (!u2_authenticate_session(session)) {
        esp_err_t ret =
            rpc_reply_error_json(id, "session_expired", "Serial session changed during RPC", output,
                                 outlen);
        cJSON_Delete(request);
        return ret;
    }
    const char *error = NULL;
    xSemaphoreTakeRecursive(lock, portMAX_DELAY);
    cJSON *result = rpc_execute(session, method->valuestring, params, &error);
    xSemaphoreGiveRecursive(lock);
    cJSON *response = cJSON_CreateObject();
    if (id)
        cJSON_AddItemToObject(response, "id", cJSON_Duplicate(id, true));
    if (error) {
        cJSON *e = cJSON_AddObjectToObject(response, "error");
        cJSON_AddStringToObject(e, "code", "device_error");
        cJSON_AddStringToObject(e, "message", error);
    } else
        cJSON_AddItemToObject(response, "result", result ? result : cJSON_CreateNull());
    char *json = cJSON_PrintUnformatted(response);
    cJSON_Delete(response);
    if (!json || strlen(json) > 3800) {
        free(json);
        esp_err_t ret = rpc_reply_error_json(
            id, "payload_too_large", "RPC response exceeded 3800-byte serial limit", output, outlen);
        cJSON_Delete(request);
        return ret;
    }
    cJSON_Delete(request);
    *output = (uint8_t *)json;
    *outlen = strlen(json);
    return ESP_OK;
}
static void send_rpc_status(uint8_t channel, uint32_t session, const uint8_t *hdr4, uint8_t err_flag,
                            const char *msg) {
    uint8_t reply[512];
    size_t len = msg ? strlen(msg) : 0;
    if (len > sizeof(reply) - 5)
        len = sizeof(reply) - 5;
    memcpy(reply, hdr4, 4);
    reply[4] = err_flag;
    if (len > 0)
        memcpy(reply + 5, msg, len);
    u2_send(channel, U2_RPC_REPLY, reply, (uint16_t)(5 + len), session);
}

static void activate_sec_credentials(const uint8_t *new_salt, const uint8_t *new_verifier) {
    memcpy(salt, new_salt, sizeof(salt));
    memcpy(verifier, new_verifier, sizeof(verifier));
    sec_params = (protocomm_security2_params_t){.salt = (const char *)salt,
                                                .salt_len = sizeof(salt),
                                                .verifier = (const char *)verifier,
                                                .verifier_len = sizeof(verifier)};
    if (pc) {
        if (security_session) {
            protocomm_close_session(pc, security_session);
            security_session = 0;
        }
        protocomm_delete(pc);
        pc = NULL;
    }
    pc = protocomm_new();
    configASSERT(pc);
    ESP_ERROR_CHECK(protocomm_set_security(pc, "sec-session", &protocomm_security2, &sec_params));
    ESP_ERROR_CHECK(protocomm_add_endpoint(pc, "rpc", rpc_handler, NULL));
    provisioned = true;
    u2_authenticated = false;
}

static void poll_boot_button(void) {
    int64_t now = esp_timer_get_time();
    if (gpio_get_level(U2_BOOT_BUTTON_GPIO) == 0) {
        if (boot_low_since_us == 0) {
            boot_low_since_us = now;
        } else if (!boot_press_latched && (now - boot_low_since_us >= U2_BOOT_DEBOUNCE_US)) {
            boot_press_latched = true;
            boot_arm_until_us = now + U2_BOOT_WINDOW_US;
            u2_log("device.boot_button", "Physical pairing window armed for 30s");
        }
    } else {
        boot_low_since_us = 0;
        boot_press_latched = false;
    }
}

static esp_err_t claim_pairing_credentials(const uint8_t *new_salt, const uint8_t *new_verifier,
                                             const char *username) {
    esp_err_t err = nvs_flash_init_partition("pairing");
    if (err == ESP_ERR_NVS_NO_FREE_PAGES || err == ESP_ERR_NVS_NEW_VERSION_FOUND) {
        ESP_ERROR_CHECK_WITHOUT_ABORT(nvs_flash_erase_partition("pairing"));
        err = nvs_flash_init_partition("pairing");
    }
    if (err != ESP_OK)
        return err;

    xSemaphoreTakeRecursive(lock, portMAX_DELAY);
    int slot_idx = -1;
    if (username && username[0]) {
        for (int i = 0; i < U2_MAX_TOFU_SLOTS; i++) {
            if (tofu_slots[i].used && strcmp(tofu_slots[i].username, username) == 0) {
                slot_idx = i;
                break;
            }
        }
    }
    if (slot_idx < 0) {
        for (int i = 0; i < U2_MAX_TOFU_SLOTS; i++) {
            if (!tofu_slots[i].used) {
                slot_idx = i;
                break;
            }
        }
    }
    if (slot_idx < 0) {
        slot_idx = tofu_next % U2_MAX_TOFU_SLOTS;
    }
    uint8_t next_slot = (uint8_t)((slot_idx + 1) % U2_MAX_TOFU_SLOTS);
    xSemaphoreGiveRecursive(lock);

    nvs_handle_t pair;
    err = nvs_open_from_partition("pairing", "security", NVS_READWRITE, &pair);
    if (err != ESP_OK)
        return err;

    char ks[4], kv[4], ku[4];
    snprintf(ks, sizeof(ks), "s%d", slot_idx);
    snprintf(kv, sizeof(kv), "v%d", slot_idx);
    snprintf(ku, sizeof(ku), "u%d", slot_idx);
    err = nvs_set_blob(pair, ks, new_salt, sizeof(salt));
    if (err == ESP_OK)
        err = nvs_set_blob(pair, kv, new_verifier, sizeof(verifier));
    if (err == ESP_OK)
        err = nvs_set_str(pair, ku, username ? username : "");
    if (err == ESP_OK)
        err = nvs_set_blob(pair, "salt", new_salt, sizeof(salt));
    if (err == ESP_OK)
        err = nvs_set_blob(pair, "verifier", new_verifier, sizeof(verifier));
    if (err == ESP_OK)
        err = nvs_set_u8(pair, "auto", 1);
    if (err == ESP_OK)
        err = nvs_set_u8(pair, "next_slot", next_slot);
    if (err == ESP_OK) {
        uint8_t new_count = tofu_count;
        if (!tofu_slots[slot_idx].used && new_count < U2_MAX_TOFU_SLOTS)
            new_count++;
        err = nvs_set_u8(pair, "auto_count", new_count);
    }
    if (err == ESP_OK)
        err = nvs_commit(pair);
    nvs_close(pair);
    if (err != ESP_OK)
        return err;

    xSemaphoreTakeRecursive(lock, portMAX_DELAY);
    tofu_slots[slot_idx].used = true;
    memset(tofu_slots[slot_idx].username, 0, sizeof(tofu_slots[slot_idx].username));
    if (username && username[0]) {
        strncpy(tofu_slots[slot_idx].username, username, sizeof(tofu_slots[slot_idx].username) - 1);
    }
    memcpy(tofu_slots[slot_idx].salt, new_salt, sizeof(salt));
    memcpy(tofu_slots[slot_idx].verifier, new_verifier, sizeof(verifier));
    uint8_t cnt = 0;
    for (int i = 0; i < U2_MAX_TOFU_SLOTS; i++) {
        if (tofu_slots[i].used)
            cnt++;
    }
    tofu_count = cnt;
    tofu_next = next_slot;
    boot_arm_until_us = 0;
    activate_sec_credentials(new_salt, new_verifier);
    auto_claimed = true;
    xSemaphoreGiveRecursive(lock);
    u2_log("device.claimed", "Stored encrypted device pairing slot");
    return ESP_OK;
}
void u2_management_task(void *unused) {
    u2_message *m = u2_buffer_alloc(sizeof(*m));
    configASSERT(m);
    uint8_t *reply = u2_buffer_alloc(U2_MAX_PAYLOAD);
    configASSERT(reply);
    const uint8_t lanes[] = {0, U2_TELEMETRY_CHANNEL, U2_LOG_CHANNEL, U2_OTA_CHANNEL};
    unsigned next_lane = 0;
    for (;;) {
        poll_boot_button();
        bool received = false;
        for (unsigned i = 0; i < sizeof(lanes); i++) {
            unsigned lane = (next_lane + i) % sizeof(lanes);
            if (xQueueReceive(u2_rx[lanes[lane]], m, 0) == pdTRUE) {
                next_lane = (lane + 1) % sizeof(lanes);
                received = true;
                break;
            }
        }
        if (!received) {
            vTaskDelay(pdMS_TO_TICKS(5));
            continue;
        }
        if (m->session != u2_session || m->kind != U2_RPC || m->len < 5)
            continue;
        uint8_t namelen = m->data[4];
        if (!namelen || namelen > 40 || 5 + namelen > m->len)
            continue;
        char endpoint[41];
        memcpy(endpoint, m->data + 5, namelen);
        endpoint[namelen] = 0;
        if (!strcmp(endpoint, "device.identity")) {
            if (m->channel != 0) {
                send_rpc_status(m->channel, m->session, m->data, 1, "channel 0 required");
                continue;
            }
            uint8_t mac[6] = {0};
            esp_efuse_mac_get_default(mac);
            char board_id[13];
            snprintf(board_id, sizeof(board_id), "%02x%02x%02x%02x%02x%02x", mac[0], mac[1], mac[2],
                     mac[3], mac[4], mac[5]);
            xSemaphoreTakeRecursive(lock, portMAX_DELAY);
            int64_t now = esp_timer_get_time();
            int64_t rem_ms = boot_arm_until_us > now ? (boot_arm_until_us - now) / 1000 : 0;
            const char *mode = enterprise_locked ? "enterprise" : (tofu_count > 0 ? "tofu" : "unclaimed");
            cJSON *id_doc = cJSON_CreateObject();
            cJSON_AddStringToObject(id_doc, "board_id", board_id);
            cJSON_AddStringToObject(id_doc, "mode", mode);
            cJSON_AddNumberToObject(id_doc, "slots_used", tofu_count);
            cJSON_AddNumberToObject(id_doc, "max_slots", U2_MAX_TOFU_SLOTS);
            cJSON_AddBoolToObject(id_doc, "boot_armed", rem_ms > 0);
            cJSON_AddNumberToObject(id_doc, "boot_remaining_ms", (double)rem_ms);
            xSemaphoreGiveRecursive(lock);
            char *id_json = cJSON_PrintUnformatted(id_doc);
            cJSON_Delete(id_doc);
            send_rpc_status(m->channel, m->session, m->data, id_json ? 0 : 1, id_json ? id_json : "oom");
            free(id_json);
            continue;
        }
        if (!strcmp(endpoint, "sec-select")) {
            size_t plen = m->len - 5 - namelen;
            if (m->channel != 0 || plen == 0 || plen > 48) {
                send_rpc_status(m->channel, m->session, m->data, 1, "invalid select payload");
                continue;
            }
            char uname[49];
            memcpy(uname, m->data + 5 + namelen, plen);
            uname[plen] = 0;
            xSemaphoreTakeRecursive(lock, portMAX_DELAY);
            if (enterprise_locked) {
                xSemaphoreGiveRecursive(lock);
                send_rpc_status(m->channel, m->session, m->data, 0, "enterprise");
                continue;
            }
            int found = -1;
            for (int i = 0; i < U2_MAX_TOFU_SLOTS; i++) {
                if (tofu_slots[i].used && strcmp(tofu_slots[i].username, uname) == 0) {
                    found = i;
                    break;
                }
            }
            if (found >= 0) {
                activate_sec_credentials(tofu_slots[found].salt, tofu_slots[found].verifier);
                xSemaphoreGiveRecursive(lock);
                send_rpc_status(m->channel, m->session, m->data, 0, "selected");
            } else {
                xSemaphoreGiveRecursive(lock);
                send_rpc_status(m->channel, m->session, m->data, 1, "slot_not_found");
            }
            continue;
        }
        if (!strcmp(endpoint, "sec-claim")) {
            size_t plen = m->len - 5 - namelen;
            const uint8_t *pdata = m->data + 5 + namelen;
            char uname[49] = {0};
            bool valid_len = false;
            if (m->channel == 0 && plen == (sizeof(salt) + sizeof(verifier))) {
                valid_len = true;
            } else if (m->channel == 0 && plen > (sizeof(salt) + sizeof(verifier) + 1)) {
                uint8_t ulen = pdata[sizeof(salt) + sizeof(verifier)];
                if (ulen >= 1 && ulen <= 48 && plen == (sizeof(salt) + sizeof(verifier) + 1 + ulen)) {
                    memcpy(uname, pdata + sizeof(salt) + sizeof(verifier) + 1, ulen);
                    uname[ulen] = 0;
                    valid_len = true;
                }
            }
            if (!valid_len) {
                send_rpc_status(m->channel, m->session, m->data, 1, "invalid claim payload");
                continue;
            }
            xSemaphoreTakeRecursive(lock, portMAX_DELAY);
            bool locked_err = enterprise_locked;
            bool need_boot = (!enterprise_locked && tofu_count > 0 && esp_timer_get_time() > boot_arm_until_us);
            xSemaphoreGiveRecursive(lock);
            if (locked_err) {
                send_rpc_status(m->channel, m->session, m->data, 1,
                                "Device pairing is locked to pre-provisioned credentials");
                continue;
            }
            if (need_boot) {
                send_rpc_status(m->channel, m->session, m->data, 1, "claim_requires_boot_button");
                continue;
            }
            esp_err_t ce = claim_pairing_credentials(pdata, pdata + sizeof(salt), uname);
            if (ce == ESP_OK) {
                send_rpc_status(m->channel, m->session, m->data, 0, "claimed");
            } else {
                send_rpc_status(m->channel, m->session, m->data, 1, esp_err_to_name(ce));
            }
            continue;
        }
        if (!provisioned) {
            send_rpc_status(m->channel, m->session, m->data, 1,
                            "Device has no pairing credentials; provision pairing NVS");
            continue;
        }
        if (security_session != m->session) {
            if (security_session)
                protocomm_close_session(pc, security_session);
            security_session = m->session;
            protocomm_open_session(pc, security_session);
            u2_authenticated = false;
        }
        uint8_t *out = NULL;
        ssize_t n = 0;
        esp_err_t err = !strcmp(endpoint, "sec-session") && m->channel != 0
                            ? ESP_ERR_INVALID_ARG
                            : protocomm_req_handle(pc, endpoint, m->session, m->data + 5 + namelen,
                                                   m->len - 5 - namelen, &out, &n);
        if (err != ESP_OK)
            u2_authenticated = false;
        memcpy(reply, m->data, 4);
        reply[4] = err == ESP_OK ? 0 : 1;
        if (err == ESP_OK && n <= U2_MAX_PAYLOAD - 5) {
            memcpy(reply + 5, out, n);
        } else {
            const char *msg = err != ESP_OK ? esp_err_to_name(err) : "RPC reply exceeded frame limit";
            n = strlen(msg);
            memcpy(reply + 5, msg, n);
            reply[4] = 1;
        }
        free(out);
        if (m->session == u2_session)
            u2_send(m->channel, U2_RPC_REPLY, reply, n + 5, m->session);
    }
}
void u2_maintenance_tick(void) {
    int64_t now = esp_timer_get_time();
    xSemaphoreTakeRecursive(lock, portMAX_DELAY);
    if (applied && switch_at && now >= switch_at && u2_control_idle()) {
        int baud = cJSON_GetObjectItemCaseSensitive(desired, "uart.baud")->valueint;
        bool flow = cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(desired, "uart.flow_control"));
        if (u2_uart_config(baud, flow) != ESP_OK)
            rollback();
        else {
            cJSON_Delete(effective);
            effective = cJSON_Duplicate(desired, true);
            switch_at = 0;
        }
    }
    if (applied && now >= confirm_deadline) {
        rollback();
    }
    if (rollback_at && now >= rollback_at && u2_control_idle()) {
        rollback_at = 0;
        rollback();
    }
    if (ota_active && (now - ota_activity > 60000000 || ota_session != u2_session)) {
        abort_ota();
        u2_log("ota.aborted", "Session lost or upload timed out");
    }
    if (now >= sample_at) {
        cJSON *next = state();
        cJSON_Delete(cached_state);
        cached_state = next;
        sample_at =
            now + (int64_t)cJSON_GetObjectItemCaseSensitive(effective, "telemetry.interval_ms")
                          ->valueint *
                      1000;
    }
    if (restart_at && now >= restart_at)
        esp_restart();
    const esp_partition_t *p = esp_ota_get_running_partition();
    esp_ota_img_states_t img;
    if (p && esp_ota_get_state_partition(p, &img) == ESP_OK && img == ESP_OTA_IMG_PENDING_VERIFY &&
        now - boot_at > 120000000) {
        u2_log("ota.rollback", "Candidate not confirmed within 120 seconds");
        esp_ota_mark_app_invalid_rollback_and_reboot();
    }
    xSemaphoreGiveRecursive(lock);
}
void u2_management_init(void) {
    lock = xSemaphoreCreateRecursiveMutex();
    configASSERT(lock);
    xSemaphoreTakeRecursive(lock, portMAX_DELAY);
    ESP_ERROR_CHECK(nvs_open("uart2llm", NVS_READWRITE, &storage));
    persisted = defaults();
    bool active_loaded = false;
    size_t length = 0;
    if (nvs_get_str(storage, "active", NULL, &length) == ESP_OK && length < 8192) {
        char *buf = malloc(length);
        if (buf && nvs_get_str(storage, "active", buf, &length) == ESP_OK) {
            cJSON *doc = cJSON_Parse(buf);
            cJSON *v = cJSON_GetObjectItemCaseSensitive(doc, "values"),
                  *r = cJSON_GetObjectItemCaseSensitive(doc, "revision");
            cJSON *merged = cJSON_IsObject(v) ? merge_with_defaults(v) : NULL;
            if (merged && !validate(merged)) {
                cJSON_Delete(persisted);
                persisted = merged;
                if (cJSON_IsNumber(r))
                    revision = r->valueint;
            } else
                cJSON_Delete(merged);
            cJSON_Delete(doc);
            active_loaded = true;
        }
        free(buf);
    }
    nvs_erase_key(storage, "candidate");
    nvs_commit(storage);
    desired = cJSON_Duplicate(persisted, true);
    effective = cJSON_Duplicate(persisted, true);
    wifi_profiles_load_nvs();
    {
        const char *boot_ssid = cJSON_GetObjectItemCaseSensitive(effective, "wifi.ssid")->valuestring;
        const char *boot_pref =
            cJSON_GetObjectItemCaseSensitive(effective, "uplink.preference")->valuestring;
        bool cellular_only = !strcmp(boot_pref, "cellular_only");
        int boot_idx = wifi_profile_find(boot_ssid);
        if (boot_idx >= 0 && wifi_profiles[boot_idx].auto_connect) {
            cJSON_ReplaceItemInObjectCaseSensitive(
                effective, "wifi.password", cJSON_CreateString(wifi_profiles[boot_idx].password));
            cJSON_ReplaceItemInObjectCaseSensitive(
                desired, "wifi.password", cJSON_CreateString(wifi_profiles[boot_idx].password));
        }
        bool need_auto_pick = !cellular_only &&
                              ((boot_idx >= 0 && !wifi_profiles[boot_idx].auto_connect) ||
                               (!boot_ssid[0] && !active_loaded));
        if (need_auto_pick) {
            int auto_idx = -1;
            for (size_t i = 0; i < wifi_profile_count; i++) {
                if (wifi_profiles[i].auto_connect) {
                    auto_idx = (int)i;
                    break;
                }
            }
            const char *pick_s = auto_idx >= 0 ? wifi_profiles[auto_idx].ssid : "";
            const char *pick_p = auto_idx >= 0 ? wifi_profiles[auto_idx].password : "";
            cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.ssid", cJSON_CreateString(pick_s));
            cJSON_ReplaceItemInObjectCaseSensitive(effective, "wifi.password", cJSON_CreateString(pick_p));
            cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.ssid", cJSON_CreateString(pick_s));
            cJSON_ReplaceItemInObjectCaseSensitive(desired, "wifi.password", cJSON_CreateString(pick_p));
        }
    }
    cJSON_ReplaceItemInObject(effective, "uart.baud", cJSON_CreateNumber(115200));
    cJSON_ReplaceItemInObject(effective, "uart.flow_control", cJSON_CreateBool(false));
    sync_atomic_timeouts(effective);
    u2_network_config(effective);
    gpio_config_t boot_cfg = {
        .pin_bit_mask = 1ULL << U2_BOOT_BUTTON_GPIO,
        .mode = GPIO_MODE_INPUT,
        .pull_up_en = GPIO_PULLUP_ENABLE,
        .pull_down_en = GPIO_PULLDOWN_DISABLE,
        .intr_type = GPIO_INTR_DISABLE,
    };
    gpio_config(&boot_cfg);

    nvs_handle_t pair;
    if (nvs_flash_init_partition("pairing") == ESP_OK &&
        nvs_open_from_partition("pairing", "security", NVS_READONLY, &pair) == ESP_OK) {
        size_t sn = sizeof(salt), vn = sizeof(verifier);
        uint8_t auto_flag = 0;
        bool has_legacy = nvs_get_blob(pair, "salt", salt, &sn) == ESP_OK && sn == sizeof(salt) &&
                          nvs_get_blob(pair, "verifier", verifier, &vn) == ESP_OK &&
                          vn == sizeof(verifier);
        bool has_auto_u8 = (nvs_get_u8(pair, "auto", &auto_flag) == ESP_OK && auto_flag == 1);
        for (int i = 0; i < U2_MAX_TOFU_SLOTS; i++) {
            char ks[4], kv[4], ku[4];
            snprintf(ks, sizeof(ks), "s%d", i);
            snprintf(kv, sizeof(kv), "v%d", i);
            snprintf(ku, sizeof(ku), "u%d", i);
            size_t s_sz = sizeof(tofu_slots[i].salt), v_sz = sizeof(tofu_slots[i].verifier),
                   u_sz = sizeof(tofu_slots[i].username);
            if (nvs_get_blob(pair, ks, tofu_slots[i].salt, &s_sz) == ESP_OK &&
                s_sz == sizeof(tofu_slots[i].salt) &&
                nvs_get_blob(pair, kv, tofu_slots[i].verifier, &v_sz) == ESP_OK &&
                v_sz == sizeof(tofu_slots[i].verifier)) {
                tofu_slots[i].used = true;
                if (nvs_get_str(pair, ku, tofu_slots[i].username, &u_sz) != ESP_OK) {
                    tofu_slots[i].username[0] = '\0';
                }
                tofu_count++;
            }
        }
        uint8_t ns = 0;
        if (nvs_get_u8(pair, "next_slot", &ns) == ESP_OK)
            tofu_next = ns % U2_MAX_TOFU_SLOTS;
        nvs_close(pair);

        if (has_legacy && !has_auto_u8 && tofu_count == 0) {
            enterprise_locked = true;
            provisioned = true;
            auto_claimed = false;
        } else if (tofu_count > 0) {
            auto_claimed = true;
            provisioned = true;
            int latest = (tofu_next + U2_MAX_TOFU_SLOTS - 1) % U2_MAX_TOFU_SLOTS;
            if (!tofu_slots[latest].used) {
                for (int i = 0; i < U2_MAX_TOFU_SLOTS; i++) {
                    if (tofu_slots[i].used) {
                        latest = i;
                        break;
                    }
                }
            }
            memcpy(salt, tofu_slots[latest].salt, sizeof(salt));
            memcpy(verifier, tofu_slots[latest].verifier, sizeof(verifier));
        } else if (has_legacy && has_auto_u8) {
            tofu_slots[0].used = true;
            tofu_slots[0].username[0] = '\0';
            memcpy(tofu_slots[0].salt, salt, sizeof(salt));
            memcpy(tofu_slots[0].verifier, verifier, sizeof(verifier));
            tofu_count = 1;
            tofu_next = 1;
            auto_claimed = true;
            provisioned = true;
        }
    }
    if (provisioned) {
        activate_sec_credentials(salt, verifier);
    }
    boot_at = esp_timer_get_time();
    u2_log("device.boot",
           provisioned ? "Awaiting authenticated serial session" : "Pairing NVS missing");
    xSemaphoreGiveRecursive(lock);
}
