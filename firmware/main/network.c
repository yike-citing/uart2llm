#include "u2.h"
#include <errno.h>
#include <fcntl.h>
#include <string.h>
#include <unistd.h>
#include <stdio.h>
#include <stdatomic.h>
#include "lwip/sockets.h"
#include "lwip/netdb.h"
#include "esp_wifi.h"
#include "esp_event.h"
#include "esp_netif.h"
#include "esp_mac.h"
#include "esp_timer.h"
#include "esp_check.h"
#include "freertos/semphr.h"
#include "freertos/idf_additions.h"
#include "esp_heap_caps.h"
#include "cellular.h"
#include "lwip/dns.h"
#include "lwip/icmp.h"
#include "lwip/inet.h"
#include "lwip/inet_chksum.h"
#include "lwip/ip.h"

typedef struct {
    uint32_t session, generation, network_epoch;
    char target[260];
} dial_job;
typedef struct {
    int fd;
    uint32_t generation;
    atomic_uint session, open_seq, cancel_session, cancel_seq;
    atomic_uint network_epoch;
    atomic_int last_error;
    bool closing;
    uint64_t read_bytes, written_bytes;
    int64_t activity;
    char target[260];
    SemaphoreHandle_t guard, tx_guard;
    QueueHandle_t dial_queue;
} connection;
static connection slots[U2_DATA_CHANNELS];
static esp_netif_t *sta;
static atomic_bool connected;
static atomic_bool wifi_associated;
static atomic_bool wifi_ip_ready;
static atomic_int disconnect_reason;
static atomic_uint reconnects;
static atomic_uint network_epoch;
static esp_err_t power_save_error;
static atomic_bool wifi_enabled;
static QueueHandle_t uplink_events;
static atomic_int active_uplink;
static atomic_int uplink_preference = U2_UPLINK_WIFI_FIRST;
static u2_uplink_policy_state_t uplink_policy = {.active = U2_UPLINK_NONE,
                                                 .preferred_ready_since_ms = -1};
enum {
    U2_PROBE_IDLE = 0,
    U2_PROBE_CHECKING = 1,
    U2_PROBE_ONLINE = 2,
    U2_PROBE_OFFLINE = 3
};
static TaskHandle_t net_probe_task_handle;
static portMUX_TYPE probe_guard = portMUX_INITIALIZER_UNLOCKED;
static u2_net_probe_t probe_status = {
    .state = U2_PROBE_IDLE, .ok = false, .baidu_ms = -2, .ustc_ms = -2, .checked_at_ms = 0};
static atomic_uint probe_epoch;
static atomic_uint probe_fail_streak;
static atomic_bool probe_trigger_immediate;
static atomic_bool wifi_probe_failed;
static atomic_bool cell_probe_failed;
static SemaphoreHandle_t probe_done_sem;
static SemaphoreHandle_t profile_guard;
static SemaphoreHandle_t wifi_op_lock;
static u2_wifi_profile_t saved_profiles[U2_MAX_WIFI_PROFILES];
static size_t saved_profile_count;
static char preferred_profile_ssid[33];
static char current_target_ssid[33];
static char manual_override_ssid[33];
static int64_t wifi_connect_grace_until_us;
static int64_t wifi_probe_retry_after_us;
static int64_t cell_probe_retry_after_us;
static bool sta_use_dhcp = true;
static esp_netif_ip_info_t sta_static_ip;
static esp_netif_dns_info_t sta_static_dns;
static atomic_int current_routed_uplink = ATOMIC_VAR_INIT(U2_UPLINK_NONE);
static atomic_bool wifi_connecting;
static atomic_bool wifi_scanning;
static atomic_uint wifi_disconnect_streak;
static atomic_bool roam_requested;
typedef struct {
    esp_netif_ip_info_t ip;
    esp_netif_dns_info_t dns;
    bool valid;
} route_fingerprint_t;
typedef struct {
    bool connected;
    uint32_t epoch;
    u2_uplink_t active;
    route_fingerprint_t route;
} network_state_snapshot_t;
static route_fingerprint_t active_route;
static portMUX_TYPE route_guard = portMUX_INITIALIZER_UNLOCKED;

enum {
    UPLINK_EVENT_SOURCE,
    UPLINK_EVENT_CONFIG_BEGIN,
    UPLINK_EVENT_CONFIG_DONE,
    UPLINK_EVENT_CELLULAR_DETACH
};
typedef struct {
    int kind;
    TaskHandle_t notify;
} uplink_event_t;

bool u2_network_ready(void) {
    return atomic_load(&connected);
}
uint32_t u2_network_epoch(void) {
    return atomic_load(&network_epoch);
}
esp_err_t u2_network_reconnect(void) {
    if (!atomic_load(&wifi_enabled))
        return ESP_ERR_INVALID_STATE;
    if (wifi_op_lock)
        xSemaphoreTake(wifi_op_lock, portMAX_DELAY);
    esp_err_t err = esp_wifi_disconnect();
    if (err == ESP_ERR_WIFI_NOT_CONNECT) {
        atomic_store(&wifi_connecting, true);
        err = esp_wifi_connect();
    }
    if (wifi_op_lock)
        xSemaphoreGive(wifi_op_lock);
    return err;
}
void u2_network_cancel(uint8_t channel, uint32_t session, uint32_t sequence) {
    if (U2_IS_DATA_CHANNEL(channel)) {
        atomic_store(&slots[channel - 1].cancel_seq, sequence);
        atomic_store(&slots[channel - 1].cancel_session, session);
    }
}
void u2_network_abort(uint8_t channel, uint32_t session, uint32_t open_sequence) {
    if (U2_IS_DATA_CHANNEL(channel)) {
        connection *s = &slots[channel - 1];
        if (s->session == session && s->open_seq == open_sequence)
            u2_network_cancel(channel, session, open_sequence + 1);
    }
}
static bool is_cancelled(connection *s, uint32_t session) {
    return atomic_load(&s->cancel_session) == session && atomic_load(&s->cancel_seq) > s->open_seq;
}
bool u2_network_stream_valid(uint8_t channel, uint32_t session) {
    if (!U2_IS_DATA_CHANNEL(channel))
        return false;
    connection *s = &slots[channel - 1];
    return atomic_load(&connected) && atomic_load(&active_uplink) != U2_UPLINK_NONE &&
           s->session == session && !is_cancelled(s, session) &&
           atomic_load(&s->network_epoch) == atomic_load(&network_epoch);
}
#define U2_MAX_TARGETS 32
static char allowed_targets[U2_MAX_TARGETS][260];
static size_t allowed_target_count;
static size_t allowed_target_next;
static uint32_t allowed_session;
static portMUX_TYPE policy_guard = portMUX_INITIALIZER_UNLOCKED;

static bool format_target(const char *host, int port, char out[260]) {
    if (!host || !*host || strlen(host) > 250 || port < 1 || port > 65535)
        return false;
    for (const unsigned char *p = (const unsigned char *)host; *p; p++) {
        if (*p <= 0x20 || *p >= 0x7F || *p == '/' || *p == '\\')
            return false;
    }
    if (strchr(host, ':') && host[0] != '[')
        snprintf(out, 260, "[%s]:%d", host, port);
    else
        snprintf(out, 260, "%s:%d", host, port);
    return true;
}

esp_err_t u2_target_set(uint32_t session, const char *host, int port) {
    char target[260];
    if (!session || session == UINT32_MAX || !format_target(host, port, target))
        return ESP_ERR_INVALID_ARG;
    taskENTER_CRITICAL(&policy_guard);
    if (session != u2_session) {
        taskEXIT_CRITICAL(&policy_guard);
        return ESP_ERR_INVALID_STATE;
    }
    if (allowed_session != session) {
        allowed_target_count = 0;
        allowed_target_next = 0;
        allowed_session = session;
    }
    bool present = false;
    for (size_t k = 0; k < allowed_target_count; k++) {
        if (!strcmp(allowed_targets[k], target)) {
            present = true;
            break;
        }
    }
    if (!present) {
        strlcpy(allowed_targets[allowed_target_next], target, sizeof(allowed_targets[0]));
        allowed_target_next = (allowed_target_next + 1) % U2_MAX_TARGETS;
        if (allowed_target_count < U2_MAX_TARGETS)
            allowed_target_count++;
    }
    taskEXIT_CRITICAL(&policy_guard);
    return ESP_OK;
}

esp_err_t u2_targets_set(uint32_t session, cJSON *targets) {
    if (!session || session == UINT32_MAX || !cJSON_IsArray(targets))
        return ESP_ERR_INVALID_ARG;
    int total = cJSON_GetArraySize(targets);
    if (total < 0 || total > U2_MAX_TARGETS)
        return ESP_ERR_INVALID_ARG;
    char (*staged)[260] = total > 0 ? u2_buffer_alloc((size_t)total * sizeof(*staged)) : NULL;
    if (total > 0 && !staged)
        return ESP_ERR_NO_MEM;
    int count = 0;
    cJSON *item = NULL;
    cJSON_ArrayForEach(item, targets) {
        if (!cJSON_IsObject(item) || count >= total) {
            free(staged);
            return ESP_ERR_INVALID_ARG;
        }
        cJSON *h = cJSON_GetObjectItemCaseSensitive(item, "host");
        cJSON *p = cJSON_GetObjectItemCaseSensitive(item, "port");
        if (!cJSON_IsString(h) || !cJSON_IsNumber(p) || p->valuedouble != p->valueint ||
            !format_target(h->valuestring, p->valueint, staged[count])) {
            free(staged);
            return ESP_ERR_INVALID_ARG;
        }
        count++;
    }
    taskENTER_CRITICAL(&policy_guard);
    if (session != u2_session) {
        taskEXIT_CRITICAL(&policy_guard);
        free(staged);
        return ESP_ERR_INVALID_STATE;
    }
    allowed_target_count = (size_t)count;
    allowed_target_next = (size_t)count % U2_MAX_TARGETS;
    allowed_session = session;
    for (int k = 0; k < count; k++)
        strlcpy(allowed_targets[k], staged[k], sizeof(allowed_targets[0]));
    taskEXIT_CRITICAL(&policy_guard);
    free(staged);
    return ESP_OK;
}

static void close_generation(int i, bool notify, uint32_t generation) {
    connection *s = &slots[i];
    xSemaphoreTake(s->tx_guard, portMAX_DELAY);
    xSemaphoreTake(s->guard, portMAX_DELAY);
    uint32_t session = s->session;
    if (generation != UINT32_MAX && s->generation != generation) {
        xSemaphoreGive(s->guard);
        xSemaphoreGive(s->tx_guard);
        return;
    }
    if (notify && s->closing) {
        xSemaphoreGive(s->guard);
        xSemaphoreGive(s->tx_guard);
        return;
    }
    if (s->fd >= 0) {
        shutdown(s->fd, SHUT_RDWR);
        close(s->fd);
        s->fd = -1;
    }
    s->generation++;
    bool send_close = notify && session && session == u2_session;
    if (send_close) {
        s->closing = true;
    } else {
        s->closing = false;
        s->session = 0;
    }
    xSemaphoreGive(s->guard);
    // Preserve DATA/CLOSE order with the per-channel TX guard, but never hold
    // the socket/state guard while waiting for a slow host to grant credit.
    if (send_close)
        u2_send(i + 1, U2_CLOSE, NULL, 0, session);
    xSemaphoreGive(s->tx_guard);
}
static void close_slot(int i, bool notify) {
    close_generation(i, notify, UINT32_MAX);
}
void u2_network_reset(void) {
    for (int i = 0; i < U2_DATA_CHANNELS; i++)
        if (slots[i].guard)
            close_slot(i, false);
}
static void notify_route_lost_sockets(void) {
    for (int i = 0; i < U2_DATA_CHANNELS; i++) {
        connection *s = &slots[i];
        if (!s->guard)
            continue;
        xSemaphoreTake(s->guard, portMAX_DELAY);
        if (s->fd >= 0)
            shutdown(s->fd, SHUT_RDWR);
        xSemaphoreGive(s->guard);
    }
}
static bool any_slot_recently_active(int64_t window_us) {
    int64_t now = esp_timer_get_time();
    for (int i = 0; i < U2_DATA_CHANNELS; i++) {
        connection *s = &slots[i];
        if (!s->guard)
            continue;
        xSemaphoreTake(s->guard, portMAX_DELAY);
        bool active = s->fd >= 0 && s->activity > 0 && (now - s->activity) <= window_us;
        xSemaphoreGive(s->guard);
        if (active)
            return true;
    }
    return false;
}
static void set_wifi_connect_grace(int64_t duration_us) {
    if (!profile_guard)
        return;
    xSemaphoreTake(profile_guard, portMAX_DELAY);
    wifi_connect_grace_until_us = esp_timer_get_time() + duration_us;
    xSemaphoreGive(profile_guard);
}
static void profile_get_flags(const char *ssid, bool *is_auto, bool *is_manual, bool *is_known) {
    *is_auto = true;
    *is_manual = false;
    *is_known = false;
    if (!ssid || !ssid[0] || !profile_guard)
        return;
    xSemaphoreTake(profile_guard, portMAX_DELAY);
    *is_manual = manual_override_ssid[0] && !strcmp(manual_override_ssid, ssid);
    for (size_t i = 0; i < saved_profile_count; i++) {
        if (!strcmp(saved_profiles[i].ssid, ssid)) {
            *is_auto = saved_profiles[i].auto_connect;
            *is_known = true;
            break;
        }
    }
    xSemaphoreGive(profile_guard);
}
static void probe_reset_and_wake(bool reset_history) {
    taskENTER_CRITICAL(&probe_guard);
    probe_status.state = U2_PROBE_CHECKING;
    if (reset_history) {
        probe_status.ok = false;
        probe_status.baidu_ms = -2;
        probe_status.ustc_ms = -2;
        probe_status.checked_at_ms = 0;
    }
    taskEXIT_CRITICAL(&probe_guard);
    atomic_fetch_add(&probe_epoch, 1);
    if (reset_history)
        atomic_store(&probe_fail_streak, 0);
    atomic_store(&probe_trigger_immediate, true);
    if (net_probe_task_handle)
        xTaskNotifyGive(net_probe_task_handle);
}
static bool probe_is_online(void) {
    taskENTER_CRITICAL(&probe_guard);
    bool ok = probe_status.ok;
    taskEXIT_CRITICAL(&probe_guard);
    return ok;
}
static void wifi_event(void *arg, esp_event_base_t base, int32_t id, void *data) {
    if (base == WIFI_EVENT && id == WIFI_EVENT_STA_START) {
        if (atomic_load(&wifi_enabled) && !atomic_load(&wifi_scanning)) {
            atomic_store(&wifi_connecting, true);
            set_wifi_connect_grace(15000000LL);
            esp_wifi_connect();
        }
    } else if (base == WIFI_EVENT && id == WIFI_EVENT_STA_CONNECTED) {
        atomic_store(&wifi_connecting, false);
        atomic_store(&wifi_associated, true);
        atomic_store(&wifi_disconnect_streak, 0);
    } else if (base == WIFI_EVENT && id == WIFI_EVENT_STA_DISCONNECTED) {
        atomic_store(&wifi_connecting, false);
        atomic_store(&wifi_associated, false);
        atomic_store(&wifi_ip_ready, false);
        atomic_store(&disconnect_reason, ((wifi_event_sta_disconnected_t *)data)->reason);
        u2_log("wifi.disconnected", "Connection lost");
        if (atomic_load(&wifi_enabled) && !atomic_load(&wifi_scanning)) {
            uint32_t streak = atomic_fetch_add(&wifi_disconnect_streak, 1) + 1;
            char target[33] = {0};
            if (profile_guard) {
                xSemaphoreTake(profile_guard, portMAX_DELAY);
                strlcpy(target, current_target_ssid, sizeof(target));
                xSemaphoreGive(profile_guard);
            }
            bool is_auto = true, is_manual = false, is_known = false;
            profile_get_flags(target, &is_auto, &is_manual, &is_known);
            if (((!is_known || is_auto) && streak <= 3) || (is_manual && streak <= 3)) {
                atomic_fetch_add(&reconnects, 1);
                atomic_store(&wifi_connecting, true);
                set_wifi_connect_grace(12000000LL);
                esp_wifi_connect();
            } else {
                atomic_store(&roam_requested, true);
                if (net_probe_task_handle)
                    xTaskNotifyGive(net_probe_task_handle);
            }
        }
    } else if (base == IP_EVENT && id == IP_EVENT_STA_GOT_IP) {
        atomic_store(&wifi_connecting, false);
        atomic_store(&wifi_associated, true);
        atomic_store(&wifi_ip_ready, true);
        atomic_store(&disconnect_reason, 0);
        atomic_store(&wifi_disconnect_streak, 0);
        atomic_store(&wifi_probe_failed, false);
        u2_log("wifi.connected", "IPv4 address acquired; pinging gateway/internet");
        probe_reset_and_wake(true);
    } else if (base == IP_EVENT && id == IP_EVENT_STA_LOST_IP) {
        atomic_store(&wifi_ip_ready, false);
        probe_reset_and_wake(true);
    }
    uplink_event_t event = {.kind = UPLINK_EVENT_SOURCE};
    if (uplink_events)
        xQueueSend(uplink_events, &event, 0);
}
void u2_network_cellular_changed(void) {
    uplink_event_t event = {.kind = UPLINK_EVENT_SOURCE};
    if (uplink_events)
        xQueueSend(uplink_events, &event, 0);
}
void u2_network_cellular_detaching(void) {
    if (!uplink_events)
        return;
    uplink_event_t event = {.kind = UPLINK_EVENT_CELLULAR_DETACH,
                            .notify = xTaskGetCurrentTaskHandle()};
    if (xQueueSend(uplink_events, &event, portMAX_DELAY) == pdTRUE)
        ulTaskNotifyTake(pdTRUE, portMAX_DELAY);
}
static const char *strval(cJSON *cfg, const char *key) {
    cJSON *v = cJSON_GetObjectItemCaseSensitive(cfg, key);
    return cJSON_IsString(v) ? v->valuestring : "";
}
static bool netif_snapshot(esp_netif_t *netif, route_fingerprint_t *snapshot) {
    *snapshot = (route_fingerprint_t){0};
    if (!netif)
        return false;
    if (esp_netif_get_ip_info(netif, &snapshot->ip) != ESP_OK || snapshot->ip.ip.addr == 0)
        return false;
    bool has_main = esp_netif_get_dns_info(netif, ESP_NETIF_DNS_MAIN, &snapshot->dns) == ESP_OK &&
                    snapshot->dns.ip.type == ESP_IPADDR_TYPE_V4 &&
                    snapshot->dns.ip.u_addr.ip4.addr != 0;
    if (!has_main) {
        esp_netif_dns_info_t backup = {0};
        if (esp_netif_get_dns_info(netif, ESP_NETIF_DNS_BACKUP, &backup) == ESP_OK &&
            backup.ip.type == ESP_IPADDR_TYPE_V4 && backup.ip.u_addr.ip4.addr != 0) {
            snapshot->dns = backup;
            esp_netif_set_dns_info(netif, ESP_NETIF_DNS_MAIN, &backup);
        } else {
            esp_netif_dns_info_t fallback = {.ip.type = ESP_IPADDR_TYPE_V4};
            fallback.ip.u_addr.ip4.addr = esp_ip4addr_aton("223.5.5.5");
            esp_netif_set_dns_info(netif, ESP_NETIF_DNS_MAIN, &fallback);
            snapshot->dns = fallback;
            esp_netif_dns_info_t fallback2 = {.ip.type = ESP_IPADDR_TYPE_V4};
            fallback2.ip.u_addr.ip4.addr = esp_ip4addr_aton("119.29.29.29");
            esp_netif_set_dns_info(netif, ESP_NETIF_DNS_BACKUP, &fallback2);
        }
    } else {
        esp_netif_dns_info_t backup = {0};
        if (esp_netif_get_dns_info(netif, ESP_NETIF_DNS_BACKUP, &backup) != ESP_OK ||
            backup.ip.type != ESP_IPADDR_TYPE_V4 || backup.ip.u_addr.ip4.addr == 0) {
            esp_netif_dns_info_t fallback = {.ip.type = ESP_IPADDR_TYPE_V4};
            fallback.ip.u_addr.ip4.addr = esp_ip4addr_aton("223.5.5.5");
            esp_netif_set_dns_info(netif, ESP_NETIF_DNS_BACKUP, &fallback);
        }
    }
    snapshot->valid = true;
    return true;
}
static bool netif_read_only_snapshot(esp_netif_t *netif, route_fingerprint_t *snapshot) {
    *snapshot = (route_fingerprint_t){0};
    if (!netif)
        return false;
    if (esp_netif_get_ip_info(netif, &snapshot->ip) != ESP_OK || snapshot->ip.ip.addr == 0)
        return false;
    if (esp_netif_get_dns_info(netif, ESP_NETIF_DNS_MAIN, &snapshot->dns) != ESP_OK ||
        snapshot->dns.ip.type != ESP_IPADDR_TYPE_V4 || snapshot->dns.ip.u_addr.ip4.addr == 0) {
        esp_netif_dns_info_t backup = {0};
        if (esp_netif_get_dns_info(netif, ESP_NETIF_DNS_BACKUP, &backup) == ESP_OK &&
            backup.ip.type == ESP_IPADDR_TYPE_V4 && backup.ip.u_addr.ip4.addr != 0) {
            snapshot->dns = backup;
        } else {
            snapshot->dns.ip.type = ESP_IPADDR_TYPE_V4;
            snapshot->dns.ip.u_addr.ip4.addr = esp_ip4addr_aton("223.5.5.5");
        }
    }
    snapshot->valid = true;
    return true;
}
static bool netif_usable(esp_netif_t *netif) {
    route_fingerprint_t snapshot;
    return netif_snapshot(netif, &snapshot);
}
static bool route_equal(const route_fingerprint_t *a, const route_fingerprint_t *b) {
    return a->valid == b->valid && !memcmp(&a->ip, &b->ip, sizeof(a->ip)) &&
           !memcmp(&a->dns, &b->dns, sizeof(a->dns));
}
static network_state_snapshot_t network_state_snapshot(void) {
    taskENTER_CRITICAL(&route_guard);
    network_state_snapshot_t snapshot = {
        .connected = atomic_load(&connected),
        .epoch = atomic_load(&network_epoch),
        .active = atomic_load(&active_uplink),
        .route = active_route,
    };
    taskEXIT_CRITICAL(&route_guard);
    return snapshot;
}
static void publish_network_state(bool ready, u2_uplink_t uplink,
                                  const route_fingerprint_t *route, bool bump_epoch) {
    taskENTER_CRITICAL(&route_guard);
    if (!ready)
        atomic_store(&connected, false);
    if (bump_epoch)
        atomic_fetch_add(&network_epoch, 1);
    active_route = route ? *route : (route_fingerprint_t){0};
    atomic_store(&active_uplink, ready ? uplink : U2_UPLINK_NONE);
    if (ready)
        atomic_store(&connected, true);
    taskEXIT_CRITICAL(&route_guard);
}
static void publish_connected(bool ready) {
    taskENTER_CRITICAL(&route_guard);
    atomic_store(&connected, ready);
    taskEXIT_CRITICAL(&route_guard);
}
static esp_err_t clear_dns_cache(void *unused) {
    dns_clear_cache();
    return ESP_OK;
}
static esp_netif_t *uplink_netif(u2_uplink_t uplink) {
    return uplink == U2_UPLINK_WIFI      ? sta
           : uplink == U2_UPLINK_CELLULAR ? u2_cellular_netif()
                                          : NULL;
}
static void uplink_task(void *unused) {
    uplink_event_t event;
    bool configuration_pending = false;
    u2_uplink_t routed_uplink = U2_UPLINK_NONE;
    route_fingerprint_t routed_route = {0};
    for (;;) {
        event = (uplink_event_t){0};
        xQueueReceive(uplink_events, &event, pdMS_TO_TICKS(500));
        bool force_reset = event.kind == UPLINK_EVENT_CONFIG_BEGIN;
        if (force_reset) {
            configuration_pending = true;
            uplink_policy.active = U2_UPLINK_NONE;
            uplink_policy.preferred_ready_since_ms = -1;
        } else if (event.kind == UPLINK_EVENT_CONFIG_DONE) {
            configuration_pending = false;
        }
        int64_t now_us = esp_timer_get_time();
        if (atomic_load(&wifi_probe_failed)) {
            taskENTER_CRITICAL(&probe_guard);
            bool expired = wifi_probe_retry_after_us > 0 && now_us >= wifi_probe_retry_after_us;
            if (expired)
                wifi_probe_retry_after_us = 0;
            taskEXIT_CRITICAL(&probe_guard);
            if (expired)
                atomic_store(&wifi_probe_failed, false);
        }
        if (atomic_load(&cell_probe_failed)) {
            taskENTER_CRITICAL(&probe_guard);
            bool expired = cell_probe_retry_after_us > 0 && now_us >= cell_probe_retry_after_us;
            if (expired)
                cell_probe_retry_after_us = 0;
            taskEXIT_CRITICAL(&probe_guard);
            if (expired)
                atomic_store(&cell_probe_failed, false);
        }
        bool wifi_has_ip = atomic_load(&wifi_ip_ready) && netif_usable(sta);
        esp_netif_t *cell_netif = u2_cellular_netif();
        bool cell_has_ip = u2_cellular_ip_ready() && netif_usable(cell_netif);
        bool wifi_ready = wifi_has_ip && !(cell_has_ip && atomic_load(&wifi_probe_failed));
        bool cellular_ready = cell_has_ip && !(wifi_has_ip && atomic_load(&cell_probe_failed));
        u2_uplink_t selected = configuration_pending
                                   ? U2_UPLINK_NONE
                                   : u2_uplink_select(&uplink_policy,
                                                      atomic_load(&uplink_preference), wifi_ready,
                                                      cellular_ready, now_us / 1000,
                                                      15000);
        route_fingerprint_t selected_route = {0};
        bool selected_usable = selected != U2_UPLINK_NONE &&
                               netif_snapshot(uplink_netif(selected), &selected_route);
        bool address_changed = selected == routed_uplink && selected_usable &&
                               !route_equal(&selected_route, &routed_route);
        if (!u2_uplink_requires_epoch(routed_uplink, selected, address_changed, force_reset)) {
            bool reachable = selected != U2_UPLINK_NONE && selected_usable && probe_is_online();
            if (reachable) {
                if (!atomic_load(&connected) || atomic_load(&active_uplink) != selected) {
                    publish_network_state(true, selected, &selected_route, false);
                    u2_log("network.uplink", selected == U2_UPLINK_WIFI
                                                  ? "Wi-Fi verified online via ping"
                                                  : "Cellular verified online via ping");
                }
            } else if (atomic_load(&connected)) {
                publish_network_state(false, U2_UPLINK_NONE, NULL, true);
                notify_route_lost_sockets();
                u2_log("network.uplink", "Uplink lost external reachability");
            } else {
                publish_connected(false);
            }
            if (event.notify)
                xTaskNotifyGive(event.notify);
            continue;
        }

        // Make every stream observe the route loss before selecting new DNS.
        publish_network_state(false, U2_UPLINK_NONE, NULL, true);
        notify_route_lost_sockets();
        routed_uplink = U2_UPLINK_NONE;
        atomic_store(&current_routed_uplink, U2_UPLINK_NONE);
        routed_route = (route_fingerprint_t){0};
        esp_netif_t *selected_netif = uplink_netif(selected);
        if (selected != U2_UPLINK_NONE && selected_netif &&
            esp_netif_set_default_netif(selected_netif) == ESP_OK &&
            esp_netif_tcpip_exec(clear_dns_cache, NULL) == ESP_OK &&
            netif_snapshot(selected_netif, &selected_route)) {
            routed_uplink = selected;
            atomic_store(&current_routed_uplink, selected);
            routed_route = selected_route;
            probe_reset_and_wake(true);
        } else if (selected == U2_UPLINK_NONE) {
            esp_netif_tcpip_exec(clear_dns_cache, NULL);
            probe_reset_and_wake(true);
            u2_log("network.uplink", "No usable uplink");
        }
        if (event.notify)
            xTaskNotifyGive(event.notify);
    }
}
static u2_uplink_preference_t parse_preference(const char *value) {
    if (!strcmp(value, "wifi_only"))
        return U2_UPLINK_WIFI_ONLY;
    if (!strcmp(value, "cellular_first"))
        return U2_UPLINK_CELLULAR_FIRST;
    if (!strcmp(value, "cellular_only"))
        return U2_UPLINK_CELLULAR_ONLY;
    return U2_UPLINK_WIFI_FIRST;
}
static u2_cell_transport_t parse_transport(const char *value) {
    if (!strcmp(value, "uart_ppp"))
        return U2_CELL_TRANSPORT_UART_PPP;
    if (!strcmp(value, "usb_rndis"))
        return U2_CELL_TRANSPORT_USB_RNDIS;
    return U2_CELL_TRANSPORT_AUTO;
}
static bool uplink_config_event(int kind, bool wait_for_ack) {
    if (!uplink_events)
        return false;
    uplink_event_t event = {
        .kind = kind,
        .notify = wait_for_ack ? xTaskGetCurrentTaskHandle() : NULL,
    };
    if (xQueueSend(uplink_events, &event, portMAX_DELAY) != pdTRUE)
        return false;
    if (wait_for_ack)
        ulTaskNotifyTake(pdTRUE, portMAX_DELAY);
    return true;
}
esp_err_t u2_network_config(cJSON *cfg) {
    if (!uplink_config_event(UPLINK_EVENT_CONFIG_BEGIN, true))
        return ESP_FAIL;
    if (wifi_op_lock)
        xSemaphoreTake(wifi_op_lock, portMAX_DELAY);
    esp_err_t result = ESP_OK;
    atomic_store(&wifi_enabled, false);
    atomic_store(&wifi_connecting, false);
    esp_wifi_scan_stop();
    esp_wifi_disconnect();
    atomic_store(&uplink_preference, parse_preference(strval(cfg, "uplink.preference")));
    u2_cellular_config_t cellular_config = {
        .enabled = cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(cfg, "cellular.enabled")),
        .desired_transport = parse_transport(strval(cfg, "cellular.transport")),
    };
    strlcpy(cellular_config.apn, strval(cfg, "cellular.apn"), sizeof(cellular_config.apn));
    result = u2_cellular_configure(&cellular_config);
    if (result != ESP_OK)
        goto done;
    wifi_config_t wifi = {0};
    const char *cfg_ssid = strval(cfg, "wifi.ssid");
    const char *cfg_pass = strval(cfg, "wifi.password");
    strlcpy((char *)wifi.sta.ssid, cfg_ssid, sizeof(wifi.sta.ssid));
    strlcpy((char *)wifi.sta.password, cfg_pass, sizeof(wifi.sta.password));
    wifi.sta.threshold.authmode = WIFI_AUTH_OPEN;
    wifi.sta.pmf_cfg.capable = true;
    result = esp_wifi_set_config(WIFI_IF_STA, &wifi);
    if (result != ESP_OK)
        goto done;
    if (profile_guard) {
        xSemaphoreTake(profile_guard, portMAX_DELAY);
        strlcpy(current_target_ssid, cfg_ssid, sizeof(current_target_ssid));
        manual_override_ssid[0] = 0;
        if (cfg_ssid[0])
            wifi_connect_grace_until_us = esp_timer_get_time() + 20000000LL;
        xSemaphoreGive(profile_guard);
    }
    atomic_store(&wifi_disconnect_streak, 0);
    atomic_store(&roam_requested, false);
    atomic_store(&wifi_probe_failed, false);
    atomic_store(&cell_probe_failed, false);
    const char *hostname = strval(cfg, "wifi.hostname");
    result = esp_netif_set_hostname(sta, hostname);
    if (result != ESP_OK)
        goto done;
    esp_netif_dhcpc_stop(sta);
    if (cJSON_IsTrue(cJSON_GetObjectItemCaseSensitive(cfg, "ip.dhcp"))) {
        sta_use_dhcp = true;
        esp_netif_dhcpc_start(sta);
    } else {
        esp_netif_ip_info_t ip = {0};
        if (!esp_netif_str_to_ip4(strval(cfg, "ip.address"), &ip.ip) &&
            !esp_netif_str_to_ip4(strval(cfg, "ip.gateway"), &ip.gw) &&
            !esp_netif_str_to_ip4(strval(cfg, "ip.netmask"), &ip.netmask))
            result = esp_netif_set_ip_info(sta, &ip);
        else
            result = ESP_ERR_INVALID_ARG;
        if (result != ESP_OK)
            goto done;
        esp_netif_dns_info_t dns = {.ip.type = ESP_IPADDR_TYPE_V4};
        if (esp_netif_str_to_ip4(strval(cfg, "ip.dns"), &dns.ip.u_addr.ip4) != ESP_OK) {
            result = ESP_ERR_INVALID_ARG;
            goto done;
        }
        result = esp_netif_set_dns_info(sta, ESP_NETIF_DNS_MAIN, &dns);
        if (result != ESP_OK)
            goto done;
        sta_use_dhcp = false;
        sta_static_ip = ip;
        sta_static_dns = dns;
    }
    bool want_wifi = wifi.sta.ssid[0] != 0;
    atomic_store(&wifi_enabled, want_wifi);
    if (want_wifi) {
        atomic_store(&wifi_connecting, true);
        result = esp_wifi_connect();
        if (result != ESP_OK)
            atomic_store(&wifi_connecting, false);
    } else {
        result = ESP_OK;
    }
done:
    if (wifi_op_lock)
        xSemaphoreGive(wifi_op_lock);
    uplink_config_event(UPLINK_EVENT_CONFIG_DONE, false);
    return result;
}
static int dial_target(char *target, int timeout_ms, int *last_error) {
    *last_error = EINVAL;
    int64_t deadline = esp_timer_get_time() + (int64_t)timeout_ms * 1000;
    char *colon = strrchr(target, ':');
    if (!colon)
        return -1;
    *colon = 0;
    char *host = target, *service = colon + 1;
    if (host[0] == '[') {
        host++;
        char *end = strrchr(host, ']');
        if (!end)
            return -1;
        *end = 0;
    }
    struct addrinfo hints = {.ai_family = AF_UNSPEC, .ai_socktype = SOCK_STREAM}, *list = NULL;
    if (getaddrinfo(host, service, &hints, &list) != 0) {
        *last_error = EHOSTUNREACH;
        return -1;
    }
    int fd = -1;
    if (esp_timer_get_time() >= deadline) {
        *last_error = ETIMEDOUT;
        freeaddrinfo(list);
        return -1;
    }
    for (struct addrinfo *p = list; p; p = p->ai_next) {
        fd = socket(p->ai_family, p->ai_socktype, p->ai_protocol);
        if (fd < 0) {
            *last_error = errno;
            continue;
        }
        int no_delay = 1;
        if (fcntl(fd, F_SETFL, O_NONBLOCK) < 0 ||
            setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &no_delay, sizeof(no_delay)) < 0) {
            *last_error = errno;
            close(fd);
            fd = -1;
            continue;
        }
        int rc = connect(fd, p->ai_addr, p->ai_addrlen);
        if (rc < 0)
            *last_error = errno;
        if (rc < 0 && errno == EINPROGRESS) {
            int64_t remain = deadline - esp_timer_get_time();
            if (remain < 0)
                remain = 0;
            struct timeval tv = {.tv_sec = remain / 1000000, .tv_usec = remain % 1000000};
            fd_set set;
            FD_ZERO(&set);
            FD_SET(fd, &set);
            rc = select(fd + 1, NULL, &set, NULL, &tv);
            int error = 1;
            socklen_t length = sizeof(error);
            if (rc > 0)
                getsockopt(fd, SOL_SOCKET, SO_ERROR, &error, &length);
            *last_error = rc == 0 ? ETIMEDOUT : rc < 0 ? errno : error;
            rc = (rc > 0 && !error) ? 0 : -1;
        }
        if (rc == 0) {
            *last_error = 0;
            break;
        }
        close(fd);
        fd = -1;
        if (esp_timer_get_time() >= deadline)
            break;
    }
    freeaddrinfo(list);
    return fd;
}
static void dial_task(void *arg) {
    int i = (intptr_t)arg;
    connection *s = &slots[i];
    dial_job job;
    for (;;) {
        xQueueReceive(s->dial_queue, &job, portMAX_DELAY);
        int dial_error;
        bool route_current = u2_network_snapshot_current(atomic_load(&connected),
                                                         job.network_epoch,
                                                         atomic_load(&network_epoch));
        int fd = route_current
                     ? dial_target(job.target, u2_config_int("tcp.connect_timeout_ms"), &dial_error)
                     : -1;
        if (!route_current)
            dial_error = ENETDOWN;
        xSemaphoreTake(s->tx_guard, portMAX_DELAY);
        xSemaphoreTake(s->guard, portMAX_DELAY);
        bool slot_matches = job.session == u2_session && s->session == job.session &&
                            s->generation == job.generation && !s->closing;
        bool current = slot_matches && u2_network_stream_valid(i + 1, job.session);
        if (slot_matches)
            s->last_error = current ? dial_error : ENETDOWN;
        if (current && fd >= 0) {
            s->fd = fd;
            s->activity = esp_timer_get_time();
        }
        xSemaphoreGive(s->guard);
        if (current && fd >= 0) {
            u2_send(i + 1, U2_OPENED, NULL, 0, job.session);
        } else {
            if (fd >= 0)
                close(fd);
            if (slot_matches) {
                const char *error = current ? "DNS lookup or TCP connect failed"
                                            : "Network changed while opening channel; retry";
                u2_send(i + 1, U2_ERROR, error, strlen(error), job.session);
            }
        }
        xSemaphoreGive(s->tx_guard);
    }
}
static void incoming_task(void *arg) {
    int i = (intptr_t)arg;
    connection *s = &slots[i];
    u2_message *m = u2_buffer_alloc(sizeof(*m));
    configASSERT(m);
    while (!u2_rx[i + 1])
        vTaskDelay(pdMS_TO_TICKS(20));
    for (;;) {
        xQueueReceive(u2_rx[i + 1], m, portMAX_DELAY);
        if (m->session != u2_session)
            continue;
        if (m->kind == U2_OPEN) {
            uint32_t open_epoch = atomic_load(&network_epoch);
            if (!u2_authenticated || !atomic_load(&connected) || !m->len || m->len > 255 ||
                memchr(m->data, 0, m->len)) {
                const char *error = "Device unpaired, Wi-Fi unavailable, or invalid target";
                u2_send(i + 1, U2_ERROR, error, strlen(error), m->session);
                continue;
            }
            if (s->session) {
                const char *error = "Channel already in use";
                u2_send(i + 1, U2_ERROR, error, strlen(error), m->session);
                continue;
            }
            char target[260];
            memcpy(target, m->data, m->len);
            target[m->len] = 0;
            taskENTER_CRITICAL(&policy_guard);
            bool allowed = false;
            if (allowed_session == m->session) {
                for (size_t k = 0; k < allowed_target_count; k++) {
                    if (!strcmp(target, allowed_targets[k])) {
                        allowed = true;
                        break;
                    }
                }
            }
            taskEXIT_CRITICAL(&policy_guard);
            if (!allowed) {
                const char *error = "Target not authorized by management";
                u2_send(i + 1, U2_ERROR, error, strlen(error), m->session);
                continue;
            }
            xSemaphoreTake(s->guard, portMAX_DELAY);
            if (m->session != u2_session ||
                !u2_network_snapshot_current(atomic_load(&connected), open_epoch,
                                             atomic_load(&network_epoch))) {
                xSemaphoreGive(s->guard);
                const char *error = "Network changed while opening channel; retry";
                u2_send(i + 1, U2_ERROR, error, strlen(error), m->session);
                continue;
            }
            strlcpy(s->target, target, sizeof(s->target));
            s->session = m->session;
            s->network_epoch = atomic_load(&network_epoch);
            s->open_seq = m->seq;
            s->closing = false;
            s->read_bytes = 0;
            s->written_bytes = 0;
            atomic_store(&s->last_error, 0);
            s->activity = esp_timer_get_time();
            s->generation++;
            dial_job job = {.session = m->session, .generation = s->generation,
                            .network_epoch = open_epoch};
            strlcpy(job.target, target, sizeof(job.target));
            bool queued = xQueueSend(s->dial_queue, &job, 0) == pdTRUE;
            xSemaphoreGive(s->guard);
            if (!queued) {
                const char *error = "DNS worker still cancelling a previous lookup";
                u2_send(i + 1, U2_ERROR, error, strlen(error), m->session);
            }
        } else if (m->kind == U2_DATA) {
            size_t offset = 0;
            int64_t deadline =
                esp_timer_get_time() + (int64_t)u2_config_int("tcp.idle_timeout_ms") * 1000;
            bool failed = false;
            while (offset < m->len && m->session == u2_session &&
                   u2_network_stream_valid(i + 1, m->session)) {
                xSemaphoreTake(s->guard, portMAX_DELAY);
                int fd = s->fd;
                int sent = fd >= 0 ? send(fd, m->data + offset, m->len - offset, MSG_DONTWAIT) : -1;
                int err = fd >= 0 ? errno : ENOTCONN;
                if (sent > 0) {
                    offset += sent;
                    s->written_bytes += sent;
                    s->activity = esp_timer_get_time();
                }
                xSemaphoreGive(s->guard);
                if (sent <= 0) {
                    if (fd < 0 || (err != EAGAIN && err != EWOULDBLOCK) ||
                        esp_timer_get_time() > deadline) {
                        xSemaphoreTake(s->guard, portMAX_DELAY);
                        s->last_error = esp_timer_get_time() > deadline ? ETIMEDOUT : err;
                        xSemaphoreGive(s->guard);
                        failed = true;
                        break;
                    }
                    vTaskDelay(pdMS_TO_TICKS(10));
                }
            }
            if (failed)
                close_slot(i, true);
        } else if (m->kind == U2_CLOSE) {
            if (!s->closing) {
                close_slot(i, true);
                if (!s->session)
                    u2_send(i + 1, U2_CLOSE, NULL, 0, m->session);
            }
            xSemaphoreTake(s->guard, portMAX_DELAY);
            s->closing = false;
            s->session = 0;
            xSemaphoreGive(s->guard);
        }
    }
}
static void outgoing_task(void *arg) {
    int i = (intptr_t)arg;
    connection *s = &slots[i];
    uint8_t buf[U2_DATA_CHUNK];
    for (;;) {
        int idle_timeout = u2_config_int("tcp.idle_timeout_ms");
        xSemaphoreTake(s->tx_guard, portMAX_DELAY);
        xSemaphoreTake(s->guard, portMAX_DELAY);
        int fd = s->fd;
        uint32_t session = s->session, generation = s->generation;
        bool invalidated = session && !s->closing &&
                           !u2_network_stream_valid(i + 1, session);
        int got = fd >= 0 && !invalidated ? recv(fd, buf, sizeof(buf), MSG_DONTWAIT) : -1;
        int err = errno;
        if (got > 0) {
            s->read_bytes += got;
            s->activity = esp_timer_get_time();
        }
        bool ended = invalidated ||
                     (fd >= 0 && (got == 0 || (got < 0 && err != EAGAIN && err != EWOULDBLOCK)));
        if (fd >= 0 && esp_timer_get_time() - s->activity > (int64_t)idle_timeout * 1000) {
            s->last_error = ETIMEDOUT;
            ended = true;
        } else if (invalidated)
            s->last_error = is_cancelled(s, session) ? ECANCELED : ENETDOWN;
        else if (ended && got < 0)
            s->last_error = err;
        xSemaphoreGive(s->guard);
        if (got > 0)
            u2_send(i + 1, U2_DATA, buf, got, session);
        xSemaphoreGive(s->tx_guard);
        if (ended)
            close_generation(i, true, generation);
        if (got <= 0)
            vTaskDelay(pdMS_TO_TICKS(10));
    }
}
static bool select_best_auto_profile(u2_wifi_profile_t *out) {
    u2_wifi_profile_t candidates[U2_MAX_WIFI_PROFILES];
    size_t candidate_count = 0;
    char preferred[33] = {0};
    char last_target[33] = {0};
    if (!profile_guard)
        return false;
    xSemaphoreTake(profile_guard, portMAX_DELAY);
    strlcpy(preferred, preferred_profile_ssid, sizeof(preferred));
    strlcpy(last_target, current_target_ssid, sizeof(last_target));
    for (size_t i = 0; i < saved_profile_count && candidate_count < U2_MAX_WIFI_PROFILES; i++) {
        if (saved_profiles[i].auto_connect && saved_profiles[i].ssid[0])
            candidates[candidate_count++] = saved_profiles[i];
    }
    xSemaphoreGive(profile_guard);
    if (!candidate_count)
        return false;
    if (candidate_count == 1) {
        *out = candidates[0];
        return true;
    }

    int best_idx = -1;
    int best_rssi = -1000;
    int pref_idx = -1;
    wifi_scan_config_t scan_cfg = {.show_hidden = false};
    if (wifi_op_lock)
        xSemaphoreTake(wifi_op_lock, portMAX_DELAY);
    if (!atomic_load(&wifi_associated)) {
        atomic_store(&wifi_scanning, true);
        esp_wifi_disconnect();
        if (esp_wifi_scan_start(&scan_cfg, true) == ESP_OK) {
            wifi_ap_record_t *recs = calloc(16, sizeof(*recs));
            if (recs) {
                uint16_t count = 16;
                if (esp_wifi_scan_get_ap_records(&count, recs) == ESP_OK) {
                    for (size_t i = 0; i < candidate_count; i++) {
                        for (uint16_t j = 0; j < count; j++) {
                            if (!strcmp(candidates[i].ssid, (const char *)recs[j].ssid)) {
                                if (preferred[0] && !strcmp(candidates[i].ssid, preferred) &&
                                    recs[j].rssi >= -85)
                                    pref_idx = (int)i;
                                if (recs[j].rssi > best_rssi) {
                                    best_rssi = recs[j].rssi;
                                    best_idx = (int)i;
                                }
                            }
                        }
                    }
                }
                free(recs);
            } else {
                esp_wifi_clear_ap_list();
            }
        }
        atomic_store(&wifi_scanning, false);
    }
    if (wifi_op_lock)
        xSemaphoreGive(wifi_op_lock);
    if (pref_idx >= 0) {
        *out = candidates[pref_idx];
        return true;
    }
    if (best_idx >= 0) {
        *out = candidates[best_idx];
        return true;
    }
    for (size_t i = 0; i < candidate_count; i++) {
        if (!strcmp(candidates[i].ssid, last_target)) {
            *out = candidates[(i + 1) % candidate_count];
            return true;
        }
    }
    *out = candidates[0];
    return true;
}

static int icmp_ping_once(const char *host, int timeout_ms) {
    struct addrinfo hints = {.ai_family = AF_INET, .ai_socktype = SOCK_STREAM};
    struct addrinfo *res = NULL;
    if (getaddrinfo(host, NULL, &hints, &res) != 0 || !res)
        return -1;
    struct sockaddr_in dst = {0};
    memcpy(&dst, res->ai_addr, sizeof(dst));
    freeaddrinfo(res);

    int sock = socket(AF_INET, SOCK_RAW, IP_PROTO_ICMP);
    if (sock < 0)
        return -1;

    static atomic_ushort icmp_seq_gen;
    uint16_t pid = htons(0x5532);
    int rtt_result = -1;
    for (int attempt = 0; attempt < 2 && rtt_result < 0; attempt++) {
        uint16_t seq = htons((uint16_t)(atomic_fetch_add(&icmp_seq_gen, 1) + 1));
        struct {
            struct icmp_echo_hdr hdr;
            uint8_t payload[24];
        } pkt = {0};
        ICMPH_TYPE_SET(&pkt.hdr, ICMP_ECHO);
        ICMPH_CODE_SET(&pkt.hdr, 0);
        pkt.hdr.id = pid;
        pkt.hdr.seqno = seq;
        for (size_t k = 0; k < sizeof(pkt.payload); k++)
            pkt.payload[k] = (uint8_t)('a' + k);
        pkt.hdr.chksum = inet_chksum(&pkt, sizeof(pkt));

        int64_t t0 = esp_timer_get_time();
        if (sendto(sock, &pkt, sizeof(pkt), 0, (struct sockaddr *)&dst, sizeof(dst)) !=
            (ssize_t)sizeof(pkt))
            continue;

        int64_t deadline = t0 + (int64_t)timeout_ms * 1000;
        for (;;) {
            int64_t rem_us = deadline - esp_timer_get_time();
            if (rem_us <= 0)
                break;
            if (rem_us < 1000)
                rem_us = 1000;
            struct timeval tv = {.tv_sec = rem_us / 1000000, .tv_usec = rem_us % 1000000};
            setsockopt(sock, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
            uint8_t rx[96];
            struct sockaddr_in from = {0};
            socklen_t from_len = sizeof(from);
            int n = recvfrom(sock, rx, sizeof(rx), 0, (struct sockaddr *)&from, &from_len);
            if (n < 0)
                break;
            if (n >= (int)(sizeof(struct ip_hdr) + sizeof(struct icmp_echo_hdr))) {
                struct ip_hdr *ip = (struct ip_hdr *)rx;
                size_t ip_len = IPH_HL_BYTES(ip);
                if (ip_len >= sizeof(struct ip_hdr) &&
                    n >= (int)(ip_len + sizeof(struct icmp_echo_hdr))) {
                    struct icmp_echo_hdr *echo = (struct icmp_echo_hdr *)(rx + ip_len);
                    if (ICMPH_TYPE(echo) == ICMP_ER && echo->id == pid && echo->seqno == seq &&
                        from.sin_addr.s_addr == dst.sin_addr.s_addr) {
                        int elapsed = (int)((esp_timer_get_time() - t0) / 1000);
                        rtt_result = elapsed < 1 ? 1 : elapsed;
                        break;
                    }
                }
            }
        }
    }
    close(sock);
    return rtt_result;
}

static bool probe_run_cycle(void) {
    uint32_t start_epoch = atomic_load(&probe_epoch);
    bool ip_ready = (atomic_load(&wifi_ip_ready) && netif_usable(sta)) || u2_cellular_ip_ready();
    if (!ip_ready) {
        taskENTER_CRITICAL(&probe_guard);
        probe_status.state = U2_PROBE_IDLE;
        probe_status.ok = false;
        probe_status.baidu_ms = -2;
        probe_status.ustc_ms = -2;
        taskEXIT_CRITICAL(&probe_guard);
        return true;
    }

    int baidu_ms = icmp_ping_once("www.baidu.com", 1500);
    if (atomic_load(&probe_epoch) != start_epoch)
        return false;
    if (baidu_ms >= 0) {
        u2_uplink_t routed = atomic_load(&current_routed_uplink);
        if (routed == U2_UPLINK_WIFI)
            atomic_store(&wifi_probe_failed, false);
        else if (routed == U2_UPLINK_CELLULAR)
            atomic_store(&cell_probe_failed, false);
        taskENTER_CRITICAL(&probe_guard);
        probe_status.state = U2_PROBE_ONLINE;
        probe_status.ok = true;
        probe_status.baidu_ms = baidu_ms;
        probe_status.checked_at_ms = esp_timer_get_time() / 1000;
        taskEXIT_CRITICAL(&probe_guard);
        atomic_store(&probe_fail_streak, 0);
        if (uplink_events) {
            uplink_event_t ev = {.kind = UPLINK_EVENT_SOURCE};
            xQueueSend(uplink_events, &ev, 0);
        }
    }

    int ustc_ms = icmp_ping_once("test.ustc.edu.cn", 1500);
    if (atomic_load(&probe_epoch) != start_epoch)
        return false;
    bool cycle_ok = (baidu_ms >= 0) || (ustc_ms >= 0);

    bool prev_ok = probe_is_online();
    bool next_ok = prev_ok;
    int next_state = prev_ok ? U2_PROBE_ONLINE : U2_PROBE_OFFLINE;
    u2_uplink_t routed = atomic_load(&current_routed_uplink);
    if (cycle_ok) {
        atomic_store(&probe_fail_streak, 0);
        next_ok = true;
        next_state = U2_PROBE_ONLINE;
        if (routed == U2_UPLINK_WIFI)
            atomic_store(&wifi_probe_failed, false);
        else if (routed == U2_UPLINK_CELLULAR)
            atomic_store(&cell_probe_failed, false);
    } else {
        uint32_t fails = atomic_fetch_add(&probe_fail_streak, 1) + 1;
        bool data_flowing = prev_ok && any_slot_recently_active(15000000LL);
        if ((!prev_ok || fails >= 3) && !data_flowing) {
            next_ok = false;
            next_state = U2_PROBE_OFFLINE;
            int64_t retry_at = esp_timer_get_time() + 120000000LL;
            if (routed == U2_UPLINK_WIFI) {
                taskENTER_CRITICAL(&probe_guard);
                wifi_probe_retry_after_us = retry_at;
                taskEXIT_CRITICAL(&probe_guard);
                atomic_store(&wifi_probe_failed, true);
            } else if (routed == U2_UPLINK_CELLULAR) {
                taskENTER_CRITICAL(&probe_guard);
                cell_probe_retry_after_us = retry_at;
                taskEXIT_CRITICAL(&probe_guard);
                atomic_store(&cell_probe_failed, true);
            }
        }
    }

    taskENTER_CRITICAL(&probe_guard);
    probe_status.state = next_state;
    probe_status.ok = next_ok;
    probe_status.baidu_ms = baidu_ms;
    probe_status.ustc_ms = ustc_ms;
    probe_status.checked_at_ms = esp_timer_get_time() / 1000;
    taskEXIT_CRITICAL(&probe_guard);

    if (uplink_events) {
        uplink_event_t ev = {.kind = UPLINK_EVENT_SOURCE};
        xQueueSend(uplink_events, &ev, 0);
    }
    return true;
}

static bool should_auto_roam_idle(int64_t next_roam_at_us) {
    if (!atomic_load(&wifi_enabled) || atomic_load(&wifi_associated) ||
        atomic_load(&wifi_connecting) || atomic_load(&wifi_scanning))
        return false;
    int64_t now = esp_timer_get_time();
    if (now < next_roam_at_us)
        return false;
    bool allow = false;
    if (profile_guard) {
        xSemaphoreTake(profile_guard, portMAX_DELAY);
        bool past_grace = now >= wifi_connect_grace_until_us;
        bool has_manual = manual_override_ssid[0] != 0;
        bool target_is_known = false;
        bool target_is_auto = false;
        for (size_t i = 0; i < saved_profile_count; i++) {
            if (!strcmp(saved_profiles[i].ssid, current_target_ssid)) {
                target_is_known = true;
                target_is_auto = saved_profiles[i].auto_connect;
                break;
            }
        }
        bool unmanaged_staged = current_target_ssid[0] != 0 && !target_is_known;
        allow = past_grace && !has_manual && !unmanaged_staged &&
                (!current_target_ssid[0] || target_is_auto);
        xSemaphoreGive(profile_guard);
    }
    return allow;
}

static void net_probe_task(void *unused) {
    int64_t next_roam_at_us = esp_timer_get_time() + 15000000LL;
    for (;;) {
        bool ip_ready = (atomic_load(&wifi_ip_ready) && netif_usable(sta)) || u2_cellular_ip_ready();
        uint32_t wait_ms = !ip_ready ? 2000 : probe_is_online() ? 20000 : 5000;
        ulTaskNotifyTake(pdTRUE, pdMS_TO_TICKS(wait_ms));

        bool explicit_roam = atomic_exchange(&roam_requested, false);
        if (explicit_roam || should_auto_roam_idle(next_roam_at_us)) {
            char cur[33] = {0};
            bool cur_known = false, cur_auto = false;
            if (profile_guard) {
                xSemaphoreTake(profile_guard, portMAX_DELAY);
                strlcpy(cur, current_target_ssid, sizeof(cur));
                for (size_t i = 0; i < saved_profile_count; i++) {
                    if (!strcmp(saved_profiles[i].ssid, cur)) {
                        cur_known = true;
                        cur_auto = saved_profiles[i].auto_connect;
                        break;
                    }
                }
                xSemaphoreGive(profile_guard);
            }
            if (cur[0] && !cur_known) {
                // Staged unsaved SSID (e.g. config.apply test): keep retrying it, never hijack.
                if (!atomic_load(&wifi_associated) && !atomic_load(&wifi_scanning)) {
                    if (wifi_op_lock)
                        xSemaphoreTake(wifi_op_lock, portMAX_DELAY);
                    atomic_store(&wifi_connecting, true);
                    set_wifi_connect_grace(12000000LL);
                    esp_wifi_connect();
                    if (wifi_op_lock)
                        xSemaphoreGive(wifi_op_lock);
                }
                next_roam_at_us = esp_timer_get_time() + 15000000LL;
            } else {
                u2_wifi_profile_t next_prof = {0};
                if (select_best_auto_profile(&next_prof)) {
                    if (strcmp(cur, next_prof.ssid) != 0) {
                        char safe_ssid[36];
                        u2_sanitize_utf8((const uint8_t *)next_prof.ssid, strlen(next_prof.ssid),
                                         safe_ssid, sizeof(safe_ssid));
                        u2_log("wifi.roam", safe_ssid);
                        u2_network_switch_wifi(next_prof.ssid, next_prof.password, false);
                    } else if (!atomic_load(&wifi_associated) && !atomic_load(&wifi_scanning)) {
                        if (wifi_op_lock)
                            xSemaphoreTake(wifi_op_lock, portMAX_DELAY);
                        atomic_store(&wifi_connecting, true);
                        set_wifi_connect_grace(12000000LL);
                        esp_wifi_connect();
                        if (wifi_op_lock)
                            xSemaphoreGive(wifi_op_lock);
                    }
                    next_roam_at_us = esp_timer_get_time() + 15000000LL;
                } else if (cur_known && !cur_auto) {
                    // Manual switch to an auto_connect=false profile exhausted retries and no auto profile exists.
                    u2_network_disconnect_wifi();
                }
            }
        }

        ip_ready = (atomic_load(&wifi_ip_ready) && netif_usable(sta)) || u2_cellular_ip_ready();
        bool force_now = atomic_exchange(&probe_trigger_immediate, false);
        if (ip_ready || force_now) {
            bool done = false;
            do {
                done = probe_run_cycle();
            } while (!done || atomic_exchange(&probe_trigger_immediate, false));
            if (probe_done_sem)
                xSemaphoreGive(probe_done_sem);
        }
    }
}

void u2_network_sync_wifi_profiles(const u2_wifi_profile_t *profiles, size_t count,
                                   const char *preferred_ssid) {
    if (!profile_guard)
        return;
    xSemaphoreTake(profile_guard, portMAX_DELAY);
    if (count > U2_MAX_WIFI_PROFILES)
        count = U2_MAX_WIFI_PROFILES;
    saved_profile_count = count;
    for (size_t i = 0; i < count; i++)
        saved_profiles[i] = profiles[i];
    strlcpy(preferred_profile_ssid, preferred_ssid ? preferred_ssid : "",
            sizeof(preferred_profile_ssid));
    xSemaphoreGive(profile_guard);
}

esp_err_t u2_network_switch_wifi(const char *ssid, const char *password, bool manual_override) {
    if (!ssid || !ssid[0])
        return ESP_ERR_INVALID_ARG;
    if (wifi_op_lock)
        xSemaphoreTake(wifi_op_lock, portMAX_DELAY);
    atomic_store(&wifi_enabled, false);
    atomic_store(&wifi_connecting, false);
    esp_wifi_scan_stop();
    esp_wifi_disconnect();
    wifi_config_t wifi = {0};
    strlcpy((char *)wifi.sta.ssid, ssid, sizeof(wifi.sta.ssid));
    if (password && password[0])
        strlcpy((char *)wifi.sta.password, password, sizeof(wifi.sta.password));
    wifi.sta.threshold.authmode = WIFI_AUTH_OPEN;
    wifi.sta.pmf_cfg.capable = true;
    esp_err_t err = esp_wifi_set_config(WIFI_IF_STA, &wifi);
    if (err != ESP_OK) {
        if (wifi_op_lock)
            xSemaphoreGive(wifi_op_lock);
        return err;
    }
    if (profile_guard) {
        xSemaphoreTake(profile_guard, portMAX_DELAY);
        strlcpy(current_target_ssid, ssid, sizeof(current_target_ssid));
        if (manual_override)
            strlcpy(manual_override_ssid, ssid, sizeof(manual_override_ssid));
        else
            manual_override_ssid[0] = 0;
        wifi_connect_grace_until_us = esp_timer_get_time() + 20000000LL;
        xSemaphoreGive(profile_guard);
    }
    atomic_store(&wifi_disconnect_streak, 0);
    atomic_store(&roam_requested, false);
    atomic_store(&wifi_probe_failed, false);
    atomic_store(&wifi_ip_ready, false);
    atomic_store(&wifi_associated, false);
    if (sta_use_dhcp) {
        esp_netif_dhcpc_start(sta);
    } else {
        esp_netif_dhcpc_stop(sta);
        esp_netif_set_ip_info(sta, &sta_static_ip);
        esp_netif_set_dns_info(sta, ESP_NETIF_DNS_MAIN, &sta_static_dns);
    }
    probe_reset_and_wake(true);
    atomic_store(&wifi_enabled, true);
    atomic_store(&wifi_connecting, true);
    char safe_ssid[36];
    u2_sanitize_utf8((const uint8_t *)ssid, strlen(ssid), safe_ssid, sizeof(safe_ssid));
    u2_log("wifi.switch", safe_ssid);
    err = esp_wifi_connect();
    if (err != ESP_OK)
        atomic_store(&wifi_connecting, false);
    if (wifi_op_lock)
        xSemaphoreGive(wifi_op_lock);
    return err;
}

esp_err_t u2_network_disconnect_wifi(void) {
    if (wifi_op_lock)
        xSemaphoreTake(wifi_op_lock, portMAX_DELAY);
    atomic_store(&wifi_enabled, false);
    atomic_store(&wifi_connecting, false);
    atomic_store(&roam_requested, false);
    if (profile_guard) {
        xSemaphoreTake(profile_guard, portMAX_DELAY);
        current_target_ssid[0] = 0;
        manual_override_ssid[0] = 0;
        xSemaphoreGive(profile_guard);
    }
    esp_wifi_scan_stop();
    esp_err_t err = esp_wifi_disconnect();
    if (wifi_op_lock)
        xSemaphoreGive(wifi_op_lock);
    return err == ESP_ERR_WIFI_NOT_STARTED ? ESP_OK : err;
}

void u2_network_probe_snapshot(u2_net_probe_t *out) {
    if (!out)
        return;
    taskENTER_CRITICAL(&probe_guard);
    *out = probe_status;
    taskEXIT_CRITICAL(&probe_guard);
}

void u2_network_probe_now(bool wait, u2_net_probe_t *out) {
    if (wait && probe_done_sem) {
        while (xSemaphoreTake(probe_done_sem, 0) == pdTRUE)
            ;
    }
    probe_reset_and_wake(false);
    if (wait && probe_done_sem)
        xSemaphoreTake(probe_done_sem, pdMS_TO_TICKS(7000));
    u2_network_probe_snapshot(out);
}

void u2_network_active_ssid(char *out, size_t out_len) {
    if (!out || !out_len)
        return;
    out[0] = 0;
    if (profile_guard) {
        xSemaphoreTake(profile_guard, portMAX_DELAY);
        strlcpy(out, current_target_ssid, out_len);
        xSemaphoreGive(profile_guard);
    }
}

cJSON *u2_network_state(void) {
    cJSON *o = cJSON_CreateObject();
    network_state_snapshot_t network = network_state_snapshot();
    cJSON_AddBoolToObject(o, "connected", network.connected);
    cJSON_AddNumberToObject(o, "network_epoch", network.epoch);
    cJSON_AddStringToObject(o, "active_uplink", u2_uplink_name(network.active));
    u2_uplink_preference_t preference_value = atomic_load(&uplink_preference);
    const char *preference = preference_value == U2_UPLINK_WIFI_ONLY      ? "wifi_only"
                             : preference_value == U2_UPLINK_CELLULAR_FIRST ? "cellular_first"
                             : preference_value == U2_UPLINK_CELLULAR_ONLY  ? "cellular_only"
                                                                            : "wifi_first";
    cJSON_AddStringToObject(o, "preference", preference);
    cJSON_AddBoolToObject(o, "wifi_connected", atomic_load(&wifi_associated));
    cJSON_AddBoolToObject(o, "wifi_ip_ready", atomic_load(&wifi_ip_ready));
    cJSON_AddNumberToObject(o, "disconnect_reason", atomic_load(&disconnect_reason));
    cJSON_AddNumberToObject(o, "reconnects", atomic_load(&reconnects));
    wifi_ap_record_t ap;
    if (atomic_load(&wifi_associated) && esp_wifi_sta_get_ap_info(&ap) == ESP_OK) {
        char safe_ssid[36];
        u2_sanitize_utf8(ap.ssid, sizeof(ap.ssid), safe_ssid, sizeof(safe_ssid));
        cJSON_AddNumberToObject(o, "rssi_dbm", ap.rssi);
        cJSON_AddNumberToObject(o, "channel", ap.primary);
        cJSON_AddStringToObject(o, "ssid", safe_ssid);
    } else {
        cJSON_AddNullToObject(o, "rssi_dbm");
        cJSON_AddNullToObject(o, "channel");
        cJSON_AddNullToObject(o, "ssid");
    }
    int8_t tx_power;
    if (esp_wifi_get_max_tx_power(&tx_power) == ESP_OK)
        cJSON_AddNumberToObject(o, "max_tx_power_dbm", tx_power * 0.25);
    wifi_ps_type_t ps;
    if (esp_wifi_get_ps(&ps) == ESP_OK)
        cJSON_AddNumberToObject(o, "power_save", ps);
    cJSON_AddNumberToObject(o, "power_save_error", power_save_error);
    char str[32];
    route_fingerprint_t route = network.route;
    bool cell_added = false;
    if (!route.valid) {
        if (atomic_load(&wifi_ip_ready)) {
            netif_read_only_snapshot(sta, &route);
        } else if (u2_cellular_ip_ready()) {
            cell_added = u2_cellular_add_address(o);
        }
    }
    if (route.valid && !cell_added) {
        snprintf(str, sizeof(str), IPSTR, IP2STR(&route.ip.ip));
        cJSON_AddStringToObject(o, "address", str);
        snprintf(str, sizeof(str), IPSTR, IP2STR(&route.ip.gw));
        cJSON_AddStringToObject(o, "gateway", str);
        snprintf(str, sizeof(str), IPSTR, IP2STR(&route.ip.netmask));
        cJSON_AddStringToObject(o, "netmask", str);
        snprintf(str, sizeof(str), IPSTR, IP2STR(&route.dns.ip.u_addr.ip4));
        cJSON_AddStringToObject(o, "dns", str);
    }
    u2_net_probe_t probe;
    u2_network_probe_snapshot(&probe);
    if (probe.baidu_ms >= -1)
        cJSON_AddNumberToObject(o, "baidu_ms", probe.baidu_ms);
    else
        cJSON_AddNullToObject(o, "baidu_ms");
    if (probe.ustc_ms >= -1)
        cJSON_AddNumberToObject(o, "ustc_ms", probe.ustc_ms);
    else
        cJSON_AddNullToObject(o, "ustc_ms");
    cJSON_AddItemToObject(o, "cellular", u2_cellular_state(true));
    cJSON *a = cJSON_AddArrayToObject(o, "connections");
    for (int i = 0; i < U2_DATA_CHANNELS; i++) {
        connection *s = &slots[i];
        cJSON *v = cJSON_CreateObject();
        xSemaphoreTake(s->guard, portMAX_DELAY);
        cJSON_AddNumberToObject(v, "channel", i + 1);
        cJSON_AddBoolToObject(v, "open", s->fd >= 0);
        cJSON_AddStringToObject(v, "phase",
                                s->closing   ? "closing"
                                : s->fd >= 0 ? "connected"
                                : s->session ? "connecting"
                                             : "closed");
        xSemaphoreGive(s->guard);
        cJSON_AddItemToArray(a, v);
    }
    return o;
}
cJSON *u2_network_detail(const char *section, int offset, int limit, const char **error) {
    if (!strcmp(section, "cellular"))
        return u2_cellular_state(false);
    if (strcmp(section, "connections")) {
        *error = "Unknown state detail section";
        return NULL;
    }
    if (offset < 0 || offset > U2_DATA_CHANNELS || limit < 1 || limit > 2) {
        *error = "Connections detail offset/limit must be 0-8 and 1-2";
        return NULL;
    }
    cJSON *o = cJSON_CreateObject(), *a = cJSON_AddArrayToObject(o, "items");
    cJSON_AddNumberToObject(o, "total", U2_DATA_CHANNELS);
    int end = offset + limit;
    if (end > U2_DATA_CHANNELS)
        end = U2_DATA_CHANNELS;
    for (int i = offset; i < end; i++) {
        connection *s = &slots[i];
        cJSON *v = cJSON_CreateObject();
        xSemaphoreTake(s->guard, portMAX_DELAY);
        cJSON_AddNumberToObject(v, "channel", i + 1);
        cJSON_AddBoolToObject(v, "open", s->fd >= 0);
        cJSON_AddStringToObject(v, "phase",
                                s->closing   ? "closing"
                                : s->fd >= 0 ? "connected"
                                : s->session ? "connecting"
                                             : "closed");
        cJSON_AddStringToObject(v, "target", s->target);
        cJSON_AddNumberToObject(v, "rx_bytes", s->read_bytes);
        cJSON_AddNumberToObject(v, "tx_bytes", s->written_bytes);
        cJSON_AddNumberToObject(v, "last_error", s->last_error);
        cJSON_AddBoolToObject(v, "tcp_nodelay", s->fd >= 0);
        xSemaphoreGive(s->guard);
        cJSON_AddItemToArray(a, v);
    }
    if (end < U2_DATA_CHANNELS)
        cJSON_AddNumberToObject(o, "next_offset", end);
    else
        cJSON_AddNullToObject(o, "next_offset");
    return o;
}
void u2_network_init(void) {
    for (int i = 0; i < U2_DATA_CHANNELS; i++) {
        slots[i].fd = -1;
        slots[i].guard = xSemaphoreCreateMutex();
        slots[i].tx_guard = xSemaphoreCreateMutex();
        slots[i].dial_queue = xQueueCreate(1, sizeof(dial_job));
        configASSERT(slots[i].guard && slots[i].tx_guard && slots[i].dial_queue);
        configASSERT(xTaskCreateWithCaps(incoming_task, "tcp-write", 6144, (void *)(intptr_t)i, 4,
                                         NULL, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) == pdPASS);
        configASSERT(xTaskCreateWithCaps(outgoing_task, "tcp-read", 6144, (void *)(intptr_t)i, 4,
                                         NULL, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) == pdPASS);
        configASSERT(xTaskCreateWithCaps(dial_task, "tcp-connect", 6144, (void *)(intptr_t)i, 4,
                                         NULL, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) == pdPASS);
    }
    uplink_events = xQueueCreate(8, sizeof(uplink_event_t));
    profile_guard = xSemaphoreCreateMutex();
    wifi_op_lock = xSemaphoreCreateMutex();
    probe_done_sem = xSemaphoreCreateBinary();
    configASSERT(uplink_events && profile_guard && wifi_op_lock && probe_done_sem);
    u2_cellular_init();
    sta = esp_netif_create_default_wifi_sta();
    configASSERT(sta);
    wifi_init_config_t cfg = WIFI_INIT_CONFIG_DEFAULT();
    ESP_ERROR_CHECK(esp_wifi_init(&cfg));
    ESP_ERROR_CHECK(esp_wifi_set_storage(WIFI_STORAGE_RAM));
    ESP_ERROR_CHECK(esp_event_handler_register(WIFI_EVENT, ESP_EVENT_ANY_ID, wifi_event, NULL));
    ESP_ERROR_CHECK(esp_event_handler_register(IP_EVENT, IP_EVENT_STA_GOT_IP, wifi_event, NULL));
    ESP_ERROR_CHECK(esp_event_handler_register(IP_EVENT, IP_EVENT_STA_LOST_IP, wifi_event, NULL));
    ESP_ERROR_CHECK(esp_wifi_set_mode(WIFI_MODE_STA));
    ESP_ERROR_CHECK(esp_wifi_start());
    // This USB-powered gateway favors interactive latency over modem sleep.
    power_save_error = esp_wifi_set_ps(WIFI_PS_NONE);
    if (power_save_error != ESP_OK)
        u2_log("wifi.power_save_error", "Unable to disable Wi-Fi modem sleep");
    configASSERT(xTaskCreate(uplink_task, "uplink-manager", 6144, NULL, 5, NULL) == pdPASS);
    configASSERT(xTaskCreateWithCaps(net_probe_task, "net-probe", 6144, NULL, 3,
                                     &net_probe_task_handle,
                                     MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) == pdPASS);
}
cJSON *u2_wifi_scan(void) {
    wifi_scan_config_t config = {.show_hidden = true};
    cJSON *result = cJSON_CreateObject();
    if (wifi_op_lock)
        xSemaphoreTake(wifi_op_lock, portMAX_DELAY);
    bool paused_connect = !atomic_load(&wifi_associated) &&
                          (atomic_load(&wifi_enabled) || atomic_load(&wifi_connecting));
    if (paused_connect) {
        atomic_store(&wifi_scanning, true);
        atomic_store(&wifi_connecting, false);
        esp_wifi_disconnect();
    }
    esp_err_t err = esp_wifi_scan_start(&config, true);
    if (err != ESP_OK) {
        if (paused_connect) {
            atomic_store(&wifi_scanning, false);
            if (atomic_load(&wifi_enabled) && !atomic_load(&wifi_associated)) {
                atomic_store(&wifi_connecting, true);
                set_wifi_connect_grace(12000000LL);
                esp_wifi_connect();
            }
        }
        if (wifi_op_lock)
            xSemaphoreGive(wifi_op_lock);
        cJSON_AddStringToObject(result, "error", esp_err_to_name(err));
        return result;
    }
    wifi_ap_record_t *records = calloc(16, sizeof(*records));
    if (!records) {
        esp_wifi_clear_ap_list();
        if (paused_connect) {
            atomic_store(&wifi_scanning, false);
            if (atomic_load(&wifi_enabled) && !atomic_load(&wifi_associated)) {
                atomic_store(&wifi_connecting, true);
                set_wifi_connect_grace(12000000LL);
                esp_wifi_connect();
            }
        }
        if (wifi_op_lock)
            xSemaphoreGive(wifi_op_lock);
        cJSON_Delete(result);
        return NULL;
    }
    uint16_t count = 16;
    esp_wifi_scan_get_ap_records(&count, records);
    if (paused_connect) {
        atomic_store(&wifi_scanning, false);
        if (atomic_load(&wifi_enabled) && !atomic_load(&wifi_associated)) {
            atomic_store(&wifi_connecting, true);
            set_wifi_connect_grace(12000000LL);
            esp_wifi_connect();
        }
    }
    if (wifi_op_lock)
        xSemaphoreGive(wifi_op_lock);
    cJSON *a = cJSON_AddArrayToObject(result, "networks");
    for (int i = 0; i < count; i++) {
        char safe_ssid[36];
        u2_sanitize_utf8(records[i].ssid, sizeof(records[i].ssid), safe_ssid, sizeof(safe_ssid));
        cJSON *v = cJSON_CreateObject();
        cJSON_AddStringToObject(v, "ssid", safe_ssid);
        cJSON_AddNumberToObject(v, "rssi_dbm", records[i].rssi);
        cJSON_AddNumberToObject(v, "channel", records[i].primary);
        cJSON_AddNumberToObject(v, "authmode", records[i].authmode);
        cJSON_AddItemToArray(a, v);
    }
    free(records);
    return result;
}
