// Host-only cJSON subset for exercising the production configuration code.
#include <arpa/inet.h>
#include <assert.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define CONFIG_U2_UART_RTS 1
#define CONFIG_U2_UART_CTS 2
#define CONFIG_U2_CELLULAR_RNDIS_DRIVER 0
#define CONFIG_U2_CELLULAR_USB_HOST_WIRED 0
#define U2_INTERNAL_USB_PHY_RESERVED 0

typedef struct cJSON {
    struct cJSON *next, *child;
    char *string, *valuestring;
    int type, valueint;
    double valuedouble;
} cJSON;
enum { JSON_OBJECT = 1, JSON_STRING, JSON_BOOL, JSON_NUMBER };
#define cJSON_ArrayForEach(element, object) \
    for ((element) = (object) ? (object)->child : NULL; (element); (element) = (element)->next)

static char *copy_string(const char *text) {
    size_t length = strlen(text) + 1;
    char *copy = malloc(length);
    assert(copy);
    memcpy(copy, text, length);
    return copy;
}
static cJSON *new_item(int type) {
    cJSON *item = calloc(1, sizeof(*item));
    assert(item);
    item->type = type;
    return item;
}
static cJSON *cJSON_CreateObject(void) { return new_item(JSON_OBJECT); }
static cJSON *cJSON_CreateString(const char *text) {
    cJSON *item = new_item(JSON_STRING);
    item->valuestring = copy_string(text);
    return item;
}
static cJSON *cJSON_CreateBool(int value) {
    cJSON *item = new_item(JSON_BOOL);
    item->valueint = !!value;
    return item;
}
static cJSON *cJSON_CreateNumber(double value) {
    cJSON *item = new_item(JSON_NUMBER);
    item->valuedouble = value;
    item->valueint = (int)value;
    return item;
}
static void cJSON_Delete(cJSON *item) {
    while (item) {
        cJSON *next = item->next;
        cJSON_Delete(item->child);
        free(item->string);
        free(item->valuestring);
        free(item);
        item = next;
    }
}
static void cJSON_AddItemToObject(cJSON *object, const char *key, cJSON *item) {
    assert(object && object->type == JSON_OBJECT && item);
    item->string = copy_string(key);
    cJSON **tail = &object->child;
    while (*tail)
        tail = &(*tail)->next;
    *tail = item;
}
static void cJSON_AddStringToObject(cJSON *o, const char *k, const char *v) {
    cJSON_AddItemToObject(o, k, cJSON_CreateString(v));
}
static void cJSON_AddBoolToObject(cJSON *o, const char *k, int v) {
    cJSON_AddItemToObject(o, k, cJSON_CreateBool(v));
}
static void cJSON_AddNumberToObject(cJSON *o, const char *k, double v) {
    cJSON_AddItemToObject(o, k, cJSON_CreateNumber(v));
}
static cJSON *cJSON_GetObjectItemCaseSensitive(const cJSON *o, const char *key) {
    if (!o || o->type != JSON_OBJECT)
        return NULL;
    for (cJSON *item = o->child; item; item = item->next)
        if (!strcmp(item->string, key))
            return item;
    return NULL;
}
static cJSON *cJSON_Duplicate(const cJSON *item, int recursive) {
    if (!item)
        return NULL;
    cJSON *copy = new_item(item->type);
    if (item->string)
        copy->string = copy_string(item->string);
    if (item->valuestring)
        copy->valuestring = copy_string(item->valuestring);
    copy->valueint = item->valueint;
    copy->valuedouble = item->valuedouble;
    if (recursive) {
        cJSON **tail = &copy->child;
        for (const cJSON *child = item->child; child; child = child->next) {
            *tail = cJSON_Duplicate(child, true);
            tail = &(*tail)->next;
        }
    }
    return copy;
}
static void cJSON_ReplaceItemInObjectCaseSensitive(cJSON *o, const char *key, cJSON *new_item) {
    cJSON **slot = &o->child;
    while (*slot && strcmp((*slot)->string, key))
        slot = &(*slot)->next;
    assert(*slot);
    cJSON *old = *slot;
    new_item->string = copy_string(key);
    new_item->next = old->next;
    *slot = new_item;
    old->next = NULL;
    cJSON_Delete(old);
}
static bool cJSON_IsString(const cJSON *v) { return v && v->type == JSON_STRING; }
static bool cJSON_IsBool(const cJSON *v) { return v && v->type == JSON_BOOL; }
static bool cJSON_IsNumber(const cJSON *v) { return v && v->type == JSON_NUMBER; }
static bool cJSON_IsObject(const cJSON *v) { return v && v->type == JSON_OBJECT; }
static bool cJSON_IsTrue(const cJSON *v) { return cJSON_IsBool(v) && v->valueint; }

// The runner inserts the actual field table, defaults, enum_contains, validate,
// merge_with_defaults, and NVS active-value loading branch at this marker.
/* PRODUCTION_CONFIG */

static void set_string(cJSON *o, const char *key, const char *value) {
    cJSON_ReplaceItemInObjectCaseSensitive(o, key, cJSON_CreateString(value));
}
static void expect_invalid(cJSON *o, const char *key) {
    const char *error = validate(o);
    assert(error && !strcmp(error, key));
}
int main(void) {
    cJSON *all = defaults();
    assert(validate(all) == NULL);
    for (size_t i = 0; i < FIELD_COUNT; i++) {
        const field *f = &fields[i];
        if (!f->choices)
            continue;
        char *choices = copy_string(f->choices);
        for (char *choice = strtok(choices, ","); choice; choice = strtok(NULL, ",")) {
            set_string(all, f->key, choice);
            assert(validate(all) == NULL);
        }
        free(choices);
        set_string(all, f->key, f->default_string);
    }
    set_string(all, "uplink.preference", "invalid");
    expect_invalid(all, "uplink.preference");
    set_string(all, "uplink.preference", "wifi_first");
    set_string(all, "cellular.transport", "invalid");
    expect_invalid(all, "cellular.transport");
    set_string(all, "cellular.transport", "auto");
    set_string(all, "wifi.ssid", "123456789012345678901234567890123");
    expect_invalid(all, "wifi.ssid");
    set_string(all, "wifi.ssid", "bad\x01ssid");
    expect_invalid(all, "wifi.ssid");
    set_string(all, "wifi.ssid", "bad\xffssid");
    expect_invalid(all, "wifi.ssid");
    set_string(all, "wifi.ssid", "valid-中文-ssid");
    assert(validate(all) == NULL);
    set_string(all, "wifi.password", "bad\x07password");
    assert(validate(all) != NULL);
    set_string(all, "wifi.password", "");
    set_string(all, "wifi.ssid", "");
    cJSON_Delete(all);

    persisted = defaults();
    cJSON *legacy = cJSON_CreateObject();
    cJSON *original = defaults();
    for (size_t i = 0; i < LEGACY_FIELD_COUNT; i++)
        cJSON_AddItemToObject(legacy, fields[i].key,
                              cJSON_Duplicate(cJSON_GetObjectItemCaseSensitive(original, fields[i].key), true));
    set_string(legacy, "wifi.ssid", "existing-network");
    set_string(legacy, "wifi.password", "existing-secret");
    cJSON *doc = cJSON_CreateObject();
    cJSON_AddItemToObject(doc, "values", legacy);
    cJSON_AddNumberToObject(doc, "revision", 47);
    load_active(doc);
    assert(revision == 47);
    assert(!strcmp(cJSON_GetObjectItemCaseSensitive(persisted, "wifi.ssid")->valuestring,
                   "existing-network"));
    assert(!strcmp(cJSON_GetObjectItemCaseSensitive(persisted, "wifi.password")->valuestring,
                   "existing-secret"));
    assert(!strcmp(cJSON_GetObjectItemCaseSensitive(persisted, "uplink.preference")->valuestring,
                   "wifi_first"));
    assert(!strcmp(cJSON_GetObjectItemCaseSensitive(persisted, "cellular.transport")->valuestring,
                   "auto"));
    assert(validate(persisted) == NULL);
    cJSON *invalid_doc = cJSON_CreateObject();
    cJSON *invalid_values = cJSON_Duplicate(persisted, true);
    set_string(invalid_values, "uplink.preference", "not-a-choice");
    cJSON_AddItemToObject(invalid_doc, "values", invalid_values);
    cJSON_AddNumberToObject(invalid_doc, "revision", 48);
    load_active(invalid_doc);
    assert(revision == 47);
    assert(!strcmp(cJSON_GetObjectItemCaseSensitive(persisted, "wifi.ssid")->valuestring,
                   "existing-network"));
    cJSON_Delete(original);
    cJSON_Delete(persisted);
    puts("management config defaults, enums, and legacy NVS load passed");
    return 0;
}
