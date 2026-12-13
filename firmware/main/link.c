#include "u2.h"
#include <stdatomic.h>
#include <string.h>
#include <stdlib.h>
#include "driver/uart.h"
#include "driver/usb_serial_jtag.h"
#include "driver/gpio.h"
#include "esp_rom_crc.h"
#include "freertos/semphr.h"
#include "freertos/idf_additions.h"
#include "esp_timer.h"
#include "esp_heap_caps.h"

#if CONFIG_U2_USB_VALIDATION || CONFIG_U2_DUAL_TRANSPORT
#if !CONFIG_ESP_CONSOLE_NONE
#error "Native USB transport requires ESP_CONSOLE_NONE; console output corrupts binary frames"
#endif
#if CONFIG_ESP_CONSOLE_SECONDARY_USB_SERIAL_JTAG
#error "Native USB transport requires ESP_CONSOLE_SECONDARY_NONE"
#endif
#endif

#define VALID_PIN(p) ((p) > 0 && (p) <= 48 && !((p) >= 22 && (p) <= 37))
_Static_assert(VALID_PIN(CONFIG_U2_UART_TX) && CONFIG_U2_UART_TX != 46,
               "TX unavailable or reserved for flash/PSRAM");
_Static_assert(VALID_PIN(CONFIG_U2_UART_RX), "RX unavailable or reserved for flash/PSRAM");
_Static_assert(CONFIG_U2_UART_TX != CONFIG_U2_UART_RX, "TX/RX conflict");
_Static_assert(CONFIG_U2_UART_RTS == -1 ||
                   (VALID_PIN(CONFIG_U2_UART_RTS) && CONFIG_U2_UART_RTS != 46),
               "RTS invalid");
_Static_assert(CONFIG_U2_UART_CTS == -1 || VALID_PIN(CONFIG_U2_UART_CTS), "CTS invalid");
_Static_assert(CONFIG_U2_UART_RTS == -1 || (CONFIG_U2_UART_RTS != CONFIG_U2_UART_RX &&
                                            CONFIG_U2_UART_RTS != CONFIG_U2_UART_TX),
               "RTS conflict");
_Static_assert(CONFIG_U2_UART_CTS == -1 || (CONFIG_U2_UART_CTS != CONFIG_U2_UART_RX &&
                                            CONFIG_U2_UART_CTS != CONFIG_U2_UART_TX &&
                                            CONFIG_U2_UART_CTS != CONFIG_U2_UART_RTS),
               "CTS conflict");
#if CONFIG_ESP_CONSOLE_USB_SERIAL_JTAG || CONFIG_U2_USB_VALIDATION || CONFIG_U2_DUAL_TRANSPORT
_Static_assert(CONFIG_U2_UART_TX != 19 && CONFIG_U2_UART_TX != 20 && CONFIG_U2_UART_RX != 19 &&
                   CONFIG_U2_UART_RX != 20,
               "USB console pin conflict");
#endif
#if CONFIG_ESP_CONSOLE_UART
_Static_assert(CONFIG_U2_UART_NUM != CONFIG_ESP_CONSOLE_UART_NUM,
               "Console cannot share tunnel UART");
_Static_assert(CONFIG_U2_UART_TX != CONFIG_ESP_CONSOLE_UART_TX_GPIO &&
                   CONFIG_U2_UART_RX != CONFIG_ESP_CONSOLE_UART_TX_GPIO &&
                   CONFIG_U2_UART_RTS != CONFIG_ESP_CONSOLE_UART_TX_GPIO &&
                   CONFIG_U2_UART_CTS != CONFIG_ESP_CONSOLE_UART_TX_GPIO,
               "Console TX GPIO conflict");
_Static_assert(CONFIG_U2_UART_TX != CONFIG_ESP_CONSOLE_UART_RX_GPIO &&
                   CONFIG_U2_UART_RX != CONFIG_ESP_CONSOLE_UART_RX_GPIO &&
                   CONFIG_U2_UART_RTS != CONFIG_ESP_CONSOLE_UART_RX_GPIO &&
                   CONFIG_U2_UART_CTS != CONFIG_ESP_CONSOLE_UART_RX_GPIO,
               "Console RX GPIO conflict");
#endif
#define BOARD_FREE_PIN(p)                                                                          \
    ((p) == -1 || (VALID_PIN(p) && (p) != CONFIG_U2_UART_TX && (p) != CONFIG_U2_UART_RX &&         \
                   (p) != CONFIG_U2_UART_RTS && (p) != CONFIG_U2_UART_CTS))
_Static_assert(BOARD_FREE_PIN(CONFIG_U2_SPI_MOSI) && BOARD_FREE_PIN(CONFIG_U2_SPI_MISO) &&
                   BOARD_FREE_PIN(CONFIG_U2_SPI_CLK) && BOARD_FREE_PIN(CONFIG_U2_SPI_CS),
               "SPI reserved mapping conflicts with hardware/UART");
_Static_assert(CONFIG_U2_SPI_MOSI == -1 || (CONFIG_U2_SPI_MOSI != CONFIG_U2_SPI_MISO &&
                                            CONFIG_U2_SPI_MOSI != CONFIG_U2_SPI_CLK &&
                                            CONFIG_U2_SPI_MOSI != CONFIG_U2_SPI_CS),
               "SPI MOSI conflict");
_Static_assert(CONFIG_U2_SPI_MISO == -1 ||
                   (CONFIG_U2_SPI_MISO != 46 && CONFIG_U2_SPI_MISO != CONFIG_U2_SPI_CLK &&
                    CONFIG_U2_SPI_MISO != CONFIG_U2_SPI_CS),
               "SPI MISO conflict or input-only pin");
_Static_assert(CONFIG_U2_SPI_CLK == -1 || CONFIG_U2_SPI_CLK != CONFIG_U2_SPI_CS,
               "SPI clock/chip-select conflict");
#if CONFIG_ESP_CONSOLE_USB_SERIAL_JTAG || CONFIG_U2_USB_VALIDATION || CONFIG_U2_DUAL_TRANSPORT
_Static_assert(CONFIG_U2_UART_RTS != 19 && CONFIG_U2_UART_RTS != 20 && CONFIG_U2_UART_CTS != 19 &&
                   CONFIG_U2_UART_CTS != 20 && CONFIG_U2_SPI_MOSI != 19 &&
                   CONFIG_U2_SPI_MOSI != 20 && CONFIG_U2_SPI_MISO != 19 &&
                   CONFIG_U2_SPI_MISO != 20 && CONFIG_U2_SPI_CLK != 19 && CONFIG_U2_SPI_CLK != 20 &&
                   CONFIG_U2_SPI_CS != 19 && CONFIG_U2_SPI_CS != 20,
               "USB console pin conflict with flow-control/SPI");
#endif

enum {
    U2_WIRE_USB = 1,
    U2_WIRE_UART = 2,
};
#if CONFIG_U2_USB_VALIDATION || CONFIG_U2_DUAL_TRANSPORT
static atomic_int active_wire = ATOMIC_VAR_INIT(U2_WIRE_USB);
#else
static atomic_int active_wire = ATOMIC_VAR_INIT(U2_WIRE_UART);
#endif

const char *u2_transport_name(void) {
#if CONFIG_U2_USB_VALIDATION
    return "usb_serial_jtag_validation";
#elif CONFIG_U2_DUAL_TRANSPORT
    return atomic_load(&active_wire) == U2_WIRE_UART ? "uart" : "usb_serial_jtag";
#else
    return "uart";
#endif
}

bool u2_uart_active(void) {
#if CONFIG_U2_USB_VALIDATION
    return false;
#elif CONFIG_U2_DUAL_TRANSPORT
    return atomic_load(&active_wire) == U2_WIRE_UART;
#else
    return true;
#endif
}

volatile uint32_t u2_session;
volatile bool u2_authenticated;
u2_link_stats u2_stats;
static portMUX_TYPE stats_guard = portMUX_INITIALIZER_UNLOCKED;
static void stats_add(uint64_t *counter, uint64_t value) {
    taskENTER_CRITICAL(&stats_guard);
    *counter += value;
    taskEXIT_CRITICAL(&stats_guard);
}
u2_link_stats u2_stats_snapshot(void) {
    taskENTER_CRITICAL(&stats_guard);
    u2_link_stats s = u2_stats;
    taskEXIT_CRITICAL(&stats_guard);
    return s;
}
QueueHandle_t u2_rx[U2_CHANNELS];
static QueueHandle_t tx[U2_CHANNELS];
static SemaphoreHandle_t uart_lock, reset_lock, acks[U2_CHANNELS];
static portMUX_TYPE state_guard = portMUX_INITIALIZER_UNLOCKED;
static uint32_t rx_next[U2_CHANNELS], tx_next[U2_CHANNELS];
static volatile uint32_t ack_seq[U2_CHANNELS];
static volatile uint32_t busy_seq[U2_CHANNELS];
static volatile bool tx_active[U2_CHANNELS];
static atomic_int active_baud = ATOMIC_VAR_INIT(115200);
static atomic_bool active_flow = ATOMIC_VAR_INIT(false);

int u2_uart_active_baud(void) {
    return atomic_load(&active_baud);
}

bool u2_uart_active_flow(void) {
    return atomic_load(&active_flow);
}

bool u2_authenticate_session(uint32_t session) {
    bool ok = false;
    taskENTER_CRITICAL(&state_guard);
    if (session && session != UINT32_MAX && u2_session == session) {
        u2_authenticated = true;
        ok = true;
    }
    taskEXIT_CRITICAL(&state_guard);
    return ok;
}

void u2_sanitize_utf8(const uint8_t *in, size_t max_len, char *out, size_t out_size) {
    if (!out || !out_size)
        return;
    out[0] = 0;
    if (!in)
        return;
    size_t i = 0, w = 0;
    while (i < max_len && in[i] != 0 && w + 1 < out_size) {
        uint8_t b = in[i];
        if (b >= 0x20 && b < 0x7F) {
            out[w++] = (char)b;
            i++;
        } else if ((b & 0xE0) == 0xC0 && b >= 0xC2 && i + 1 < max_len &&
                   (in[i + 1] & 0xC0) == 0x80) {
            if (w + 2 >= out_size)
                break;
            out[w++] = (char)b;
            out[w++] = (char)in[i + 1];
            i += 2;
        } else if ((b & 0xF0) == 0xE0 && i + 2 < max_len && (in[i + 1] & 0xC0) == 0x80 &&
                   (in[i + 2] & 0xC0) == 0x80 && !(b == 0xE0 && in[i + 1] < 0xA0) &&
                   !(b == 0xED && in[i + 1] >= 0xA0)) {
            if (w + 3 >= out_size)
                break;
            out[w++] = (char)b;
            out[w++] = (char)in[i + 1];
            out[w++] = (char)in[i + 2];
            i += 3;
        } else if ((b & 0xF8) == 0xF0 && b <= 0xF4 && i + 3 < max_len &&
                   (in[i + 1] & 0xC0) == 0x80 && (in[i + 2] & 0xC0) == 0x80 &&
                   (in[i + 3] & 0xC0) == 0x80 && !(b == 0xF0 && in[i + 1] < 0x90) &&
                   !(b == 0xF4 && in[i + 1] >= 0x90)) {
            if (w + 4 >= out_size)
                break;
            out[w++] = (char)b;
            out[w++] = (char)in[i + 1];
            out[w++] = (char)in[i + 2];
            out[w++] = (char)in[i + 3];
            i += 4;
        } else {
            out[w++] = '?';
            i++;
        }
    }
    out[w] = 0;
}
static QueueHandle_t psram_queue(unsigned count) {
    StaticQueue_t *control =
        heap_caps_calloc(1, sizeof(*control), MALLOC_CAP_INTERNAL | MALLOC_CAP_8BIT);
    uint8_t *buffer =
        heap_caps_malloc(count * sizeof(u2_message), MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT);
    configASSERT(control && buffer);
    return xQueueCreateStatic(count, sizeof(u2_message), buffer, control);
}
bool u2_control_idle(void) {
    for (int c = 0; c < U2_CHANNELS; c++) {
        if (!U2_IS_DATA_CHANNEL(c) && (tx_active[c] || uxQueueMessagesWaiting(tx[c]) != 0))
            return false;
    }
    return true;
}
static uint16_t get16(const uint8_t *p) {
    return p[0] | ((uint16_t)p[1] << 8);
}
static uint32_t get32(const uint8_t *p) {
    return get16(p) | ((uint32_t)get16(p + 2) << 16);
}
static void put16(uint8_t *p, uint16_t v) {
    p[0] = v;
    p[1] = v >> 8;
}
static void put32(uint8_t *p, uint32_t v) {
    put16(p, v);
    put16(p + 2, v >> 16);
}

static void wire_send_on(int wire, const u2_message *m) {
    uint8_t *raw = u2_buffer_alloc(22 + m->len),
            *out = u2_buffer_alloc(24 + m->len + (m->len + 22) / 254);
    if (!raw || !out) {
        free(raw);
        free(out);
        return;
    }
    memset(raw, 0, 18);
    put16(raw, 0x3255);
    raw[2] = 1;
    raw[3] = m->kind;
    put32(raw + 4, m->session);
    raw[8] = m->channel;
    put32(raw + 10, m->seq);
    put16(raw + 14, m->len);
    memcpy(raw + 18, m->data, m->len);
    put32(raw + 18 + m->len, esp_rom_crc32_le(0, raw, 18 + m->len));
    size_t code_at = 0, w = 1;
    uint8_t code = 1;
    for (size_t i = 0; i < m->len + 22; i++) {
        if (raw[i] == 0) {
            out[code_at] = code;
            code_at = w++;
            code = 1;
        } else {
            out[w++] = raw[i];
            if (++code == 255) {
                out[code_at] = code;
                code_at = w++;
                code = 1;
            }
        }
    }
    out[code_at] = code;
    out[w++] = 0;
    xSemaphoreTake(uart_lock, portMAX_DELAY);
    // Never block indefinitely on missing CTS. A failed flow-control change must
    // leave the maintenance task able to restore the fixed recovery settings.
    int effective_baud = (wire == U2_WIRE_USB) ? 115200 : atomic_load(&active_baud);
    int64_t deadline = esp_timer_get_time() + 1000000 + (int64_t)w * 10000000 / effective_baud;
    size_t sent = 0;
    while (sent < w && esp_timer_get_time() < deadline) {
        int n = 0;
#if CONFIG_U2_USB_VALIDATION || CONFIG_U2_DUAL_TRANSPORT
        if (wire == U2_WIRE_USB) {
            n = usb_serial_jtag_write_bytes(out + sent, w - sent, pdMS_TO_TICKS(20));
        }
#endif
#if !CONFIG_U2_USB_VALIDATION
        if (wire == U2_WIRE_UART) {
            n = uart_tx_chars(CONFIG_U2_UART_NUM, (const char *)out + sent, w - sent);
        }
#endif
        if (n > 0)
            sent += n;
        else
            vTaskDelay(pdMS_TO_TICKS(1));
    }
    xSemaphoreGive(uart_lock);
    stats_add(&u2_stats.tx_bytes, sent);
    stats_add(&u2_stats.tx_frames, 1);
    free(raw);
    free(out);
}
static void wire_send(const u2_message *m) {
    wire_send_on(atomic_load(&active_wire), m);
}
static void control_send_on(int wire, u2_message *ctrl, uint8_t kind, uint8_t channel,
                            uint32_t session, uint32_t seq) {
    ctrl->kind = kind;
    ctrl->channel = channel;
    ctrl->session = session;
    ctrl->seq = seq;
    ctrl->len = 0;
    wire_send_on(wire, ctrl);
}

static void reset_session_on(uint32_t expected, uint32_t replacement, int new_wire) {
    xSemaphoreTake(reset_lock, portMAX_DELAY);
    if (expected && expected != u2_session) {
        xSemaphoreGive(reset_lock);
        return;
    }
    taskENTER_CRITICAL(&state_guard);
    u2_session = 0;
    u2_authenticated = false;
    taskEXIT_CRITICAL(&state_guard);
    stats_add(&u2_stats.resets, 1);
    u2_network_reset();
    int prev_wire = atomic_load(&active_wire);
    if (new_wire != 0)
        atomic_store(&active_wire, new_wire);
#if !CONFIG_U2_USB_VALIDATION
    if (new_wire == U2_WIRE_UART || (new_wire == 0 && prev_wire == U2_WIRE_UART)) {
        xSemaphoreTake(uart_lock, portMAX_DELAY);
        if (atomic_load(&active_baud) != 115200 || atomic_load(&active_flow)) {
            uart_set_hw_flow_ctrl(CONFIG_U2_UART_NUM, UART_HW_FLOWCTRL_DISABLE, 64);
            uart_set_baudrate(CONFIG_U2_UART_NUM, 115200);
            atomic_store(&active_baud, 115200);
            atomic_store(&active_flow, false);
        }
        xSemaphoreGive(uart_lock);
    }
#else
    (void)prev_wire;
#endif
    taskENTER_CRITICAL(&state_guard);
    for (int c = 0; c < U2_CHANNELS; c++) {
        rx_next[c] = 1;
        tx_next[c] = 1;
        ack_seq[c] = 0;
        busy_seq[c] = 0;
    }
    taskEXIT_CRITICAL(&state_guard);
    for (int c = 0; c < U2_CHANNELS; c++) {
        if (tx[c])
            xQueueReset(tx[c]);
        if (u2_rx[c])
            xQueueReset(u2_rx[c]);
        if (acks[c])
            xSemaphoreGive(acks[c]);
    }
    taskENTER_CRITICAL(&state_guard);
    u2_session = replacement;
    taskEXIT_CRITICAL(&state_guard);
    xSemaphoreGive(reset_lock);
}
static void reset_session(uint32_t expected, uint32_t replacement) {
    reset_session_on(expected, replacement, 0);
}
void u2_link_reset(void) {
    reset_session(0, 0);
}

static void tx_worker(void *arg) {
    int c = (intptr_t)arg;
    u2_message *m = u2_buffer_alloc(sizeof(*m));
    configASSERT(m);
    for (;;) {
        xQueueReceive(tx[c], m, portMAX_DELAY);
        if (!m->session || m->session != u2_session)
            continue;
        tx_active[c] = true;
        taskENTER_CRITICAL(&state_guard);
        m->seq = tx_next[c];
        taskEXIT_CRITICAL(&state_guard);
        bool ok = false;
        int64_t busy_started_us = 0;
        for (int attempt = 0; attempt < 10 && m->session == u2_session; attempt++) {
            if (attempt) {
                stats_add(&u2_stats.retries, 1);
            }
            wire_send(m);
            int64_t deadline = esp_timer_get_time() + 500000;
            bool busy_seen = false;
            do {
                if (ack_seq[c] == m->seq) {
                    ok = true;
                    break;
                }
                if (!busy_seen && busy_seq[c] == m->seq) {
                    busy_seen = true;
                    // Keep lost-ACK recovery at 500 ms, but probe a live peer
                    // with exhausted receive credit no faster than every 20 ms.
                    deadline = esp_timer_get_time() + 20000;
                }
                xSemaphoreTake(acks[c], pdMS_TO_TICKS(20));
            } while (esp_timer_get_time() < deadline && m->session == u2_session);
            if (ok)
                break;
            if (busy_seq[c] == m->seq) {
                busy_seq[c] = 0;
                if (U2_IS_DATA_CHANNEL(c) && !u2_network_stream_valid(c, m->session)) {
                    if (!busy_started_us)
                        busy_started_us = esp_timer_get_time();
                    else if (esp_timer_get_time() - busy_started_us > 10000000LL)
                        break;
                } else {
                    busy_started_us = 0;
                }
                attempt = -1;
            }
        }
        tx_active[c] = false;
        bool reset = false;
        taskENTER_CRITICAL(&state_guard);
        if (m->session == u2_session) {
            if (ok)
                reset = ++tx_next[c] == 0;
            else
                reset = true;
        }
        taskEXIT_CRITICAL(&state_guard);
        if (reset)
            reset_session(m->session, 0);
    }
}
bool u2_send(uint8_t c, uint8_t kind, const void *data, size_t len, uint32_t session) {
    if (c >= U2_CHANNELS || len > U2_MAX_PAYLOAD || !session || session == UINT32_MAX ||
        session != u2_session)
        return false;
    u2_message *m = u2_buffer_alloc(sizeof(*m));
    if (!m)
        return false;
    *m = (u2_message){.session = session, .kind = kind, .channel = c, .len = len};
    if (len)
        memcpy(m->data, data, len);
    bool ok = false;
    int close_waits = 0;
    while (session == u2_session) {
        if (kind == U2_DATA && !u2_network_stream_valid(c, session))
            break;
        if (xQueueSend(tx[c], m, pdMS_TO_TICKS(100)) == pdTRUE) {
            ok = true;
            break;
        }
        if (kind == U2_CLOSE && U2_IS_DATA_CHANNEL(c) && ++close_waits >= 120) {
            reset_session(session, 0);
            break;
        }
    }
    free(m);
    return ok;
}
static bool accept_session_frame(int wire, u2_message *ctrl, uint8_t *raw, uint16_t len) {
    uint8_t kind = raw[3], c = raw[8];
    uint32_t session = get32(raw + 4), seq = get32(raw + 10);
    if (!session || session == UINT32_MAX || session != u2_session)
        return false;
    stats_add(&u2_stats.rx_frames, 1);
    if (kind == U2_ACK) {
        if (len)
            return false;
        ack_seq[c] = seq;
        xSemaphoreGive(acks[c]);
        return false;
    }
    if (kind == U2_BUSY) {
        if (len)
            return false;
        busy_seq[c] = seq;
        xSemaphoreGive(acks[c]);
        return false;
    }
    if (kind == U2_ABORT) {
        if (!len && U2_IS_DATA_CHANNEL(c))
            u2_network_abort(c, session, seq);
        return false;
    }
    if (kind < U2_OPEN || kind > U2_ERROR || seq > rx_next[c])
        return false;
    if (U2_IS_DATA_CHANNEL(c)) {
        if (kind != U2_OPEN && kind != U2_DATA && kind != U2_CLOSE)
            return false;
    } else if (kind != U2_RPC) {
        return false;
    }
    if (!seq || (kind == U2_DATA && len > U2_DATA_CHUNK))
        return false;
    if (seq == rx_next[c]) {
        u2_message *m = u2_buffer_alloc(sizeof(*m));
        if (!m)
            return false;
        *m = (u2_message){.kind = kind, .session = session, .channel = c, .seq = seq, .len = len};
        memcpy(m->data, raw + 18, len);
        bool accepted =
            !(U2_IS_DATA_CHANNEL(c) && kind == U2_DATA && uxQueueMessagesWaiting(u2_rx[c]) >= 4) &&
            xQueueSend(u2_rx[c], m, 0) == pdTRUE;
        free(m);
        if (!accepted) {
            stats_add(&u2_stats.queue_full, 1);
            control_send_on(wire, ctrl, U2_BUSY, c, session, seq);
            return false;
        }
        if (kind == U2_CLOSE && U2_IS_DATA_CHANNEL(c))
            u2_network_cancel(c, session, seq);
        if (++rx_next[c] == 0)
            return true;
    } else
        stats_add(&u2_stats.duplicates, 1);
    control_send_on(wire, ctrl, U2_ACK, c, session, seq);
    return false;
}
static void receive_frame(int wire, u2_message *ctrl, uint8_t *raw, size_t n) {
    if (n < 22 || get16(raw) != 0x3255 || raw[2] != 1 || raw[8] >= U2_CHANNELS || raw[9] ||
        get16(raw + 16)) {
        stats_add(&u2_stats.framing_errors, 1);
        return;
    }
    uint16_t len = get16(raw + 14);
    if (len > U2_MAX_PAYLOAD || n != len + 22) {
        stats_add(&u2_stats.framing_errors, 1);
        return;
    }
    if (get32(raw + n - 4) != esp_rom_crc32_le(0, raw, n - 4)) {
        stats_add(&u2_stats.crc_errors, 1);
        return;
    }
    uint32_t session = get32(raw + 4);
    if (raw[3] == U2_HELLO && raw[8] == 0 && get32(raw + 10) == 0 && !len && session &&
        session != UINT32_MAX) {
        if (session != u2_session || wire != atomic_load(&active_wire))
            reset_session_on(0, session, wire);
        control_send_on(wire, ctrl, U2_HELLO_ACK, 0, session, 0);
        return;
    }
    if (wire != atomic_load(&active_wire))
        return;
    xSemaphoreTake(reset_lock, portMAX_DELAY);
    bool reset = accept_session_frame(wire, ctrl, raw, len);
    xSemaphoreGive(reset_lock);
    if (reset)
        reset_session(session, 0);
}
static void rx_worker(void *arg) {
    int wire = (int)(intptr_t)arg;
    u2_message *ctrl = u2_buffer_alloc(sizeof(*ctrl));
    uint8_t *encoded = u2_buffer_alloc(4200), *raw = u2_buffer_alloc(4200), input[128];
    configASSERT(ctrl && encoded && raw);
    size_t n = 0;
    bool overflow = false;
    for (;;) {
        int got = 0;
#if CONFIG_U2_USB_VALIDATION || CONFIG_U2_DUAL_TRANSPORT
        if (wire == U2_WIRE_USB) {
            got = usb_serial_jtag_read_bytes(input, sizeof(input), pdMS_TO_TICKS(100));
        }
#endif
#if !CONFIG_U2_USB_VALIDATION
        if (wire == U2_WIRE_UART) {
            got = uart_read_bytes(CONFIG_U2_UART_NUM, input, sizeof(input), pdMS_TO_TICKS(100));
        }
#endif
        if (got > 0)
            stats_add(&u2_stats.rx_bytes, got);
        for (int i = 0; i < got; i++) {
            uint8_t b = input[i];
            if (b) {
                if (n < 4200 && !overflow)
                    encoded[n++] = b;
                else
                    overflow = true;
                continue;
            }
            if (!overflow && n) {
                size_t r = 0, w = 0;
                bool valid = true;
                while (r < n) {
                    uint8_t code = encoded[r++];
                    if (!code || r + code - 1 > n) {
                        valid = false;
                        break;
                    }
                    for (int j = 1; j < code; j++)
                        raw[w++] = encoded[r++];
                    if (code < 255 && r < n)
                        raw[w++] = 0;
                }
                if (valid)
                    receive_frame(wire, ctrl, raw, w);
                else
                    stats_add(&u2_stats.framing_errors, 1);
            }
            n = 0;
            overflow = false;
        }
        // Session liveness follows reliable traffic. Idle sessions stay usable without artificial
        // disconnects.
    }
}
esp_err_t u2_uart_config(int baud, bool flow) {
    if (!u2_uart_active()) {
        return baud == 115200 && !flow ? ESP_OK : ESP_ERR_NOT_SUPPORTED;
    }
#if CONFIG_U2_USB_VALIDATION
    return ESP_ERR_NOT_SUPPORTED;
#else
    if (flow && (CONFIG_U2_UART_RTS < 0 || CONFIG_U2_UART_CTS < 0))
        return ESP_ERR_INVALID_ARG;
    xSemaphoreTake(uart_lock, portMAX_DELAY);
    if (!flow)
        uart_set_hw_flow_ctrl(CONFIG_U2_UART_NUM, UART_HW_FLOWCTRL_DISABLE, 64);
    uart_wait_tx_done(CONFIG_U2_UART_NUM, pdMS_TO_TICKS(1000));
    esp_err_t err = uart_set_baudrate(CONFIG_U2_UART_NUM, baud);
    if (err == ESP_OK)
        err = uart_set_hw_flow_ctrl(CONFIG_U2_UART_NUM,
                                    flow ? UART_HW_FLOWCTRL_CTS_RTS : UART_HW_FLOWCTRL_DISABLE, 64);
    if (err == ESP_OK) {
        atomic_store(&active_baud, baud);
        atomic_store(&active_flow, flow);
    }
    xSemaphoreGive(uart_lock);
    return err;
#endif
}
void u2_link_init(void) {
    uart_lock = xSemaphoreCreateMutex();
    reset_lock = xSemaphoreCreateMutex();
    configASSERT(uart_lock && reset_lock);
#if CONFIG_U2_USB_VALIDATION || CONFIG_U2_DUAL_TRANSPORT
    usb_serial_jtag_driver_config_t usb_cfg = {.tx_buffer_size = 8192, .rx_buffer_size = 16384};
    ESP_ERROR_CHECK(usb_serial_jtag_driver_install(&usb_cfg));
#endif
#if !CONFIG_U2_USB_VALIDATION
    uart_config_t cfg = {.baud_rate = 115200,
                         .data_bits = UART_DATA_8_BITS,
                         .parity = UART_PARITY_DISABLE,
                         .stop_bits = UART_STOP_BITS_1,
                         .flow_ctrl = UART_HW_FLOWCTRL_DISABLE,
                         .source_clk = UART_SCLK_DEFAULT};
    ESP_ERROR_CHECK(uart_param_config(CONFIG_U2_UART_NUM, &cfg));
    ESP_ERROR_CHECK(uart_set_pin(CONFIG_U2_UART_NUM, CONFIG_U2_UART_TX, CONFIG_U2_UART_RX,
                                 CONFIG_U2_UART_RTS, CONFIG_U2_UART_CTS));
    ESP_ERROR_CHECK(uart_driver_install(CONFIG_U2_UART_NUM, 16384, 0, 0, NULL, 0));
#endif
    for (int c = 0; c < U2_CHANNELS; c++) {
        bool data = U2_IS_DATA_CHANNEL(c);
        unsigned rx_capacity = c == 0 ? 8 : data ? 5 : c == U2_LOG_CHANNEL ? 2 : 4;
        unsigned tx_capacity = c == 0 ? 8 : c == U2_LOG_CHANNEL ? 2 : 4;
        u2_rx[c] = psram_queue(rx_capacity);
        tx[c] = psram_queue(tx_capacity);
        acks[c] = xSemaphoreCreateBinary();
        configASSERT(u2_rx[c] && tx[c] && acks[c]);
        rx_next[c] = tx_next[c] = 1;
        const char *task_name = c == 0                ? "control-tx"
                                : data                ? "data-tx"
                                : c == U2_LOG_CHANNEL ? "logs-tx"
                                : c == U2_OTA_CHANNEL ? "ota-tx"
                                                      : "telemetry-tx";
        UBaseType_t priority = c == 0 ? 7 : c == U2_LOG_CHANNEL ? 4 : 5;
        if (data) {
            configASSERT(xTaskCreateWithCaps(tx_worker, task_name, 3072, (void *)(intptr_t)c,
                                             priority, NULL,
                                             MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) == pdPASS);
        } else {
            configASSERT(xTaskCreate(tx_worker, task_name, 3072, (void *)(intptr_t)c, priority,
                                     NULL) == pdPASS);
        }
    }
#if CONFIG_U2_USB_VALIDATION
    configASSERT(xTaskCreate(rx_worker, "usb-rx", 8192, (void *)(intptr_t)U2_WIRE_USB, 8, NULL) ==
                 pdPASS);
#elif CONFIG_U2_DUAL_TRANSPORT
    configASSERT(xTaskCreate(rx_worker, "usb-rx", 8192, (void *)(intptr_t)U2_WIRE_USB, 8, NULL) ==
                 pdPASS);
    configASSERT(xTaskCreate(rx_worker, "uart-rx", 8192, (void *)(intptr_t)U2_WIRE_UART, 8, NULL) ==
                 pdPASS);
#else
    configASSERT(xTaskCreate(rx_worker, "uart-rx", 8192, (void *)(intptr_t)U2_WIRE_UART, 8, NULL) ==
                 pdPASS);
#endif
}
