package usage

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"unicode/utf8"
)

// All fields except error_code are emitted even when zero, empty or null.
// Keep the optional field last so required presence is checked independently
// of the number of fields: an optional field cannot replace a missing one.
var recordFields = []string{
	"id", "started_at", "finished_at", "config_revision", "provider_id",
	"provider_name", "client_id", "protocol", "endpoint", "mapping_id",
	"public_model", "source_model", "response_model", "outcome", "http_status",
	"streaming", "duration_ms", "first_byte_ms", "tokens", "error_code",
	"session_id", "ttft_ms", "tps", "tool_calls", "message_turns",
	"bridged", "cost_micros", "currency",
}

var tokenFields = []string{"input", "fresh_input", "cache_read", "cache_write", "output", "reasoning", "total"}

// decodeRecord validates our own persisted wire format before decoding values.
// DisallowUnknownFields alone still permits case aliases, duplicate keys and
// null scalar values. Those can change attribution or invent reported usage.
func decodeRecord(data []byte) (Record, error) {
	var r Record
	fields, err := strictObject(data, recordFields, 19)
	if err != nil {
		return r, ErrCorrupt
	}
	for name, value := range fields {
		switch name {
		case "tokens", "first_byte_ms", "ttft_ms", "tps", "cost_micros":
		default:
			if bytes.Equal(value, []byte("null")) {
				return r, ErrCorrupt
			}
		}
	}
	if raw := fields["tokens"]; !bytes.Equal(raw, []byte("null")) {
		counts, err := strictObject(raw, tokenFields, len(tokenFields))
		if err != nil {
			return r, ErrCorrupt
		}
		for _, value := range counts {
			if bytes.Equal(value, []byte("null")) {
				return r, ErrCorrupt
			}
		}
	}
	// Typed decoding now checks integer ranges (without float64 conversion),
	// booleans, timestamps, strings and the two explicitly nullable fields.
	if json.Unmarshal(data, &r) != nil || !validRecord(r) {
		return Record{}, ErrCorrupt
	}
	return r, nil
}

func strictObject(data []byte, allowed []string, required int) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, ErrCorrupt
	}
	fields := make(map[string]json.RawMessage, len(allowed))
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok || !slices.Contains(allowed, name) {
			return nil, ErrCorrupt
		}
		if _, exists := fields[name]; exists {
			return nil, ErrCorrupt
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, ErrCorrupt
		}
		fields[name] = value
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return nil, ErrCorrupt
	}
	var extra json.RawMessage
	if dec.Decode(&extra) != io.EOF {
		return nil, ErrCorrupt
	}
	for _, name := range allowed[:required] {
		if _, exists := fields[name]; !exists {
			return nil, ErrCorrupt
		}
	}
	return fields, nil
}

// encoding/json replaces malformed UTF-16 escapes with U+FFFD. Check the
// original bytes first so a damaged identity cannot silently become another
// identity. Escaped backslashes are skipped, valid surrogate pairs and an
// actual U+FFFD character are preserved. JSON syntax is checked by the decoder.
func validJSONUnicode(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		i++
		if i >= len(data) {
			return false
		}
		if data[i] != 'u' {
			continue
		}
		value, ok := hexQuad(data[i+1:])
		if !ok {
			return false
		}
		i += 4
		if value >= 0xdc00 && value <= 0xdfff {
			return false // low surrogate without a preceding high surrogate
		}
		if value >= 0xd800 && value <= 0xdbff {
			if i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
				return false
			}
			low, ok := hexQuad(data[i+3:])
			if !ok || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

func hexQuad(data []byte) (uint16, bool) {
	if len(data) < 4 {
		return 0, false
	}
	var value uint16
	for _, c := range data[:4] {
		value <<= 4
		switch {
		case c >= '0' && c <= '9':
			value |= uint16(c - '0')
		case c >= 'a' && c <= 'f':
			value |= uint16(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			value |= uint16(c - 'A' + 10)
		default:
			return 0, false
		}
	}
	return value, true
}
