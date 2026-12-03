package clientconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// fieldEdit carries JSON semantic values; nil represents an absent field.
// Before is captured by Manager; the document codec only applies After.
type fieldEdit struct {
	Path   []string        `json:"path"`
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
	Secret bool            `json:"secret"`
}

// Parser errors are deliberately not wrapped: their context can contain tokens,
// arbitrary user values, or even a complete source line.
var errDocument = errors.New("invalid or unsupported client configuration document")

var documentBOM = []byte{0xef, 0xbb, 0xbf}

func documentBody(data []byte) ([]byte, bool, error) {
	bom := bytes.HasPrefix(data, documentBOM)
	if bom {
		data = data[len(documentBOM):]
	}
	if !utf8.Valid(data) {
		return nil, false, errDocument
	}
	return data, bom, nil
}

// strictJSON retains exact numeric values and refuses duplicate object names,
// including escaped aliases. encoding/json alone accepts duplicates and repairs
// unpaired UTF-16 surrogates, which would hide ownership conflicts.
func strictJSON(data []byte) (any, error) {
	if !utf8.Valid(data) || !json.Valid(data) || !validJSONSurrogates(data) {
		return nil, errDocument
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	v, err := jsonValue(d, 0)
	if err != nil {
		return nil, errDocument
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, errDocument
	}
	return v, nil
}

func jsonValue(d *json.Decoder, depth int) (any, error) {
	if depth > 256 {
		return nil, errDocument
	}
	token, err := d.Token()
	if err != nil {
		return nil, errDocument
	}
	delim, container := token.(json.Delim)
	if !container {
		return token, nil
	}
	switch delim {
	case '{':
		obj := make(map[string]any)
		for d.More() {
			t, err := d.Token()
			key, ok := t.(string)
			if err != nil || !ok {
				return nil, errDocument
			}
			if _, exists := obj[key]; exists {
				return nil, errDocument
			}
			v, err := jsonValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			obj[key] = v
		}
		if end, err := d.Token(); err != nil || end != json.Delim('}') {
			return nil, errDocument
		}
		return obj, nil
	case '[':
		array := make([]any, 0)
		for d.More() {
			v, err := jsonValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			array = append(array, v)
		}
		if end, err := d.Token(); err != nil || end != json.Delim(']') {
			return nil, errDocument
		}
		return array, nil
	}
	return nil, errDocument
}

func validJSONSurrogates(data []byte) bool {
	for i := 0; i < len(data); i++ {
		if data[i] != '"' {
			continue
		}
		for i++; i < len(data) && data[i] != '"'; i++ {
			if data[i] != '\\' {
				continue
			}
			i++
			if data[i] != 'u' {
				continue
			}
			n, _ := strconv.ParseUint(string(data[i+1:i+5]), 16, 16)
			i += 4
			if n >= 0xdc00 && n <= 0xdfff {
				return false
			}
			if n < 0xd800 || n > 0xdbff {
				continue
			}
			if i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
				return false
			}
			low, _ := strconv.ParseUint(string(data[i+3:i+7]), 16, 16)
			if utf16.DecodeRune(rune(n), rune(low)) == utf8.RuneError {
				return false
			}
			i += 6
		}
	}
	return true
}

func decodeDocument(codec string, body []byte) (any, error) {
	if codec != "toml" && codec != "json" && codec != "catalog" {
		return nil, errDocument
	}
	if len(body) == 0 {
		return map[string]any{}, nil
	}
	if codec == "toml" {
		var obj map[string]any
		if err := toml.Unmarshal(body, &obj); err != nil {
			return nil, errDocument
		}
		return obj, nil
	}
	v, err := strictJSON(body)
	if err != nil {
		return nil, err
	}
	if _, ok := v.(map[string]any); !ok && codec == "json" {
		return nil, errDocument
	}
	return v, nil
}

func fieldValue(root any, path []string) (any, bool, error) {
	current := root
	for _, key := range path {
		obj, ok := current.(map[string]any)
		if !ok {
			return nil, false, errDocument
		}
		current, ok = obj[key]
		if !ok {
			return nil, false, nil
		}
	}
	return current, true, nil
}

func validFieldPath(codec string, path []string) bool {
	if codec == "catalog" {
		return len(path) == 0
	}
	if len(path) == 0 || len(path) > 256 {
		return false
	}
	for _, key := range path {
		if !utf8.ValidString(key) {
			return false
		}
	}
	return true
}

func inspectField(codec string, data []byte, path []string) (json.RawMessage, error) {
	body, _, err := documentBody(data)
	if err != nil || !validFieldPath(codec, path) {
		return nil, errDocument
	}
	root, err := decodeDocument(codec, body)
	if err != nil {
		return nil, err
	}
	if codec == "catalog" && len(body) == 0 {
		return nil, nil
	}
	value, exists, err := fieldValue(root, path)
	if err != nil || !exists {
		return nil, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, errDocument
	}
	return raw, nil
}

// sameValue compares JSON values without converting numbers to float64 (which
// would conflate distinct integers above 2^53). Absence is distinct from null.
func sameValue(a, b json.RawMessage) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	av, ae := strictJSON(a)
	bv, be := strictJSON(b)
	return ae == nil && be == nil && equalJSON(av, bv)
}

func equalJSON(a, b any) bool {
	switch av := a.(type) {
	case json.Number:
		bv, ok := b.(json.Number)
		return ok && canonicalNumber(av) == canonicalNumber(bv)
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for key, value := range av {
			other, found := bv[key]
			if !found || !equalJSON(value, other) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !equalJSON(av[i], bv[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

// Decimal normalization avoids allocating 10^exponent for hostile JSON numbers.
func canonicalNumber(n json.Number) string {
	s := string(n)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	var exponent big.Int
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exponent.SetString(s[i+1:], 10)
		s = s[:i]
	}
	if i := strings.IndexByte(s, '.'); i >= 0 {
		exponent.Sub(&exponent, big.NewInt(int64(len(s)-i-1)))
		s = s[:i] + s[i+1:]
	}
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return "0"
	}
	trimmed := strings.TrimRight(s, "0")
	exponent.Add(&exponent, big.NewInt(int64(len(s)-len(trimmed))))
	return sign + trimmed + "e" + exponent.String()
}

func pathPrefix(prefix, path []string) bool {
	if len(prefix) > len(path) {
		return false
	}
	for i := range prefix {
		if prefix[i] != path[i] {
			return false
		}
	}
	return true
}

func patchFields(codec string, data []byte, edits []fieldEdit) ([]byte, error) {
	body, bom, err := documentBody(data)
	if err != nil {
		return nil, err
	}
	root, err := decodeDocument(codec, body)
	if err != nil {
		return nil, err
	}
	for i, edit := range edits {
		if !validFieldPath(codec, edit.Path) {
			return nil, errDocument
		}
		for _, prior := range edits[:i] {
			if pathPrefix(prior.Path, edit.Path) || pathPrefix(edit.Path, prior.Path) {
				return nil, errDocument
			}
		}
		if edit.After != nil {
			if _, err := strictJSON(edit.After); err != nil {
				return nil, err
			}
		}
	}
	if len(edits) == 0 {
		return bytes.Clone(data), nil
	}
	newline := "\n"
	if bytes.Contains(body, []byte("\r\n")) {
		newline = "\r\n"
	}
	if codec == "toml" {
		for _, edit := range edits {
			body, err = patchTOML(body, edit, newline)
			if err != nil {
				return nil, err
			}
		}
	} else {
		changed := false
		for _, edit := range edits {
			var after any
			if edit.After != nil {
				after, _ = strictJSON(edit.After)
			}
			if codec == "catalog" {
				if edit.After == nil {
					return nil, nil
				}
				if len(body) > 0 && equalJSON(root, after) {
					continue
				}
				root, changed = after, true
				continue
			}
			before, exists, err := fieldValue(root, edit.Path)
			if err != nil {
				return nil, err
			}
			if edit.After == nil && !exists || edit.After != nil && exists && equalJSON(before, after) {
				continue
			}
			current := root.(map[string]any)
			for _, key := range edit.Path[:len(edit.Path)-1] {
				next, exists := current[key]
				if !exists {
					next = map[string]any{}
					current[key] = next
				}
				var ok bool
				current, ok = next.(map[string]any)
				if !ok {
					return nil, errDocument
				}
			}
			key := edit.Path[len(edit.Path)-1]
			if edit.After == nil {
				delete(current, key)
			} else {
				current[key] = after
			}
			changed = true
		}
		if !changed {
			return bytes.Clone(data), nil
		}
		body, err = json.MarshalIndent(root, "", "  ")
		if err != nil {
			return nil, errDocument
		}
		body = append(body, '\n')
		if newline == "\r\n" {
			body = bytes.ReplaceAll(body, []byte("\n"), []byte("\r\n"))
		}
	}
	if bom {
		body = append(bytes.Clone(documentBOM), body...)
	}
	// Reparse and verify the requested values before returning any replacement.
	for _, edit := range edits {
		actual, err := inspectField(codec, body, edit.Path)
		if err != nil || !sameValue(actual, edit.After) {
			return nil, errDocument
		}
	}
	return body, nil
}

type documentSpan struct {
	start, end int
	text       []byte
}

func replaceDocumentSpans(body []byte, spans []documentSpan) []byte {
	sort.Slice(spans, func(i, j int) bool { return spans[i].start > spans[j].start })
	for _, span := range spans {
		out := make([]byte, 0, len(body)-(span.end-span.start)+len(span.text))
		out = append(out, body[:span.start]...)
		out = append(out, span.text...)
		body = append(out, body[span.end:]...)
	}
	return body
}

func tomlKey(n *unstable.Node) []string {
	it := n.Key()
	var path []string
	for it.Next() {
		path = append(path, string(it.Node().Data))
	}
	return path
}

func quotedTOMLPath(path []string) string {
	parts := make([]string, len(path))
	for i, key := range path {
		bare := key != ""
		for _, r := range key {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				bare = false
				break
			}
		}
		if bare {
			parts[i] = key
			continue
		}
		encoded, _ := json.Marshal(key)
		parts[i] = strings.ReplaceAll(string(encoded), "\x7f", `\u007f`)
	}
	return strings.Join(parts, ".")
}

func tomlContainsNull(v any) bool {
	switch value := v.(type) {
	case nil:
		return true
	case map[string]any:
		for _, child := range value {
			if tomlContainsNull(child) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if tomlContainsNull(child) {
				return true
			}
		}
	}
	return false
}

func tomlValue(v any) (any, error) {
	switch value := v.(type) {
	case json.Number:
		s := string(value)
		if !strings.ContainsAny(s, ".eE") {
			if integer, err := strconv.ParseInt(s, 10, 64); err == nil {
				return integer, nil
			}
			if unsigned, err := strconv.ParseUint(s, 10, 64); err == nil {
				return unsigned, nil
			}
			return nil, errDocument
		}
		floating, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(floating) || math.IsInf(floating, 0) {
			return nil, errDocument
		}
		return floating, nil
	case []any:
		converted := make([]any, len(value))
		for i, child := range value {
			var err error
			converted[i], err = tomlValue(child)
			if err != nil {
				return nil, err
			}
		}
		return converted, nil
	case map[string]any:
		converted := make(map[string]any, len(value))
		for key, child := range value {
			var err error
			converted[key], err = tomlValue(child)
			if err != nil {
				return nil, err
			}
		}
		return converted, nil
	default:
		return v, nil
	}
}

func encodeTOMLValue(raw json.RawMessage) ([]byte, error) {
	value, err := strictJSON(raw)
	if err != nil || tomlContainsNull(value) {
		return nil, errDocument
	}
	value, err = tomlValue(value)
	if err != nil {
		return nil, err
	}
	if stringValue, ok := value.(string); ok {
		encoded, err := json.Marshal(stringValue)
		if err != nil {
			return nil, errDocument
		}
		return bytes.ReplaceAll(encoded, []byte{0x7f}, []byte(`\u007f`)), nil
	}
	var buffer bytes.Buffer
	encoder := toml.NewEncoder(&buffer).SetTablesInline(true).SetMarshalJSONNumbers(true)
	if encoder.Encode(map[string]any{"value": value}) != nil {
		return nil, errDocument
	}
	var parser unstable.Parser
	parser.Reset(buffer.Bytes())
	if !parser.NextExpression() || parser.Expression().Kind != unstable.KeyValue {
		return nil, errDocument
	}
	n := parser.Expression()
	start, end, err := tomlValueSpan(buffer.Bytes(), n)
	if err != nil {
		return nil, err
	}
	encoded := bytes.TrimSpace(buffer.Bytes()[start:end])
	return bytes.Clone(encoded), nil
}

// Array nodes have no useful Raw range in the pinned unstable API. The
// KeyValue range and its decoded key nodes delimit the assignment reliably,
// including quoted keys which themselves contain equals signs.
func tomlValueSpan(body []byte, field *unstable.Node) (int, int, error) {
	start, end := int(field.Raw.Offset), int(field.Raw.Offset+field.Raw.Length)
	if start < 0 || end > len(body) || start >= end {
		return 0, 0, errDocument
	}
	it := field.Key()
	for it.Next() {
		key := it.Node()
		keyEnd := int(key.Raw.Offset + key.Raw.Length)
		if int(key.Raw.Offset) < start || keyEnd <= start || keyEnd >= end {
			return 0, 0, errDocument
		}
		start = keyEnd
	}
	for start < end && (body[start] == ' ' || body[start] == '\t') {
		start++
	}
	if start >= end || body[start] != '=' {
		return 0, 0, errDocument
	}
	start++
	for start < end && (body[start] == ' ' || body[start] == '\t') {
		start++
	}
	if start >= end {
		return 0, 0, errDocument
	}
	return start, end, nil
}

// patchTOML uses the version-pinned parser's source ranges, never line regexes.
// A fresh strict decode precedes every edit and the completed document is
// checked again, including duplicate keys and table/value type conflicts.
func patchTOML(body []byte, edit fieldEdit, newline string) ([]byte, error) {
	root, err := decodeDocument("toml", body)
	if err != nil {
		return nil, err
	}
	before, exists, err := fieldValue(root, edit.Path)
	if err != nil {
		return nil, err
	}
	if edit.After == nil && !exists {
		return body, nil
	}
	if exists && edit.After != nil {
		encoded, err := json.Marshal(before)
		if err == nil && sameValue(encoded, edit.After) {
			return body, nil
		}
	}
	var replacement []byte
	if edit.After != nil {
		replacement, err = encodeTOMLValue(edit.After)
		if err != nil {
			return nil, err
		}
	}
	var parser unstable.Parser
	parser.KeepComments = true
	parser.Reset(body)
	var table []string
	bestDepth, insertion := 0, len(body)
	bestActive := true // the root table ends at the first header
	for parser.NextExpression() {
		n := parser.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			key := n.Key()
			key.Next()
			start := int(key.Node().Raw.Offset)
			line := bytes.LastIndexByte(body[:start], '\n') + 1
			if bestActive {
				insertion = line
				bestActive = false
			}
			table = tomlKey(n)
			if n.Kind == unstable.Table && len(table) < len(edit.Path) && len(table) > bestDepth && pathPrefix(table, edit.Path) {
				bestDepth, insertion, bestActive = len(table), len(body), true
			}
		case unstable.KeyValue:
			path := append(append([]string{}, table...), tomlKey(n)...)
			if reflect.DeepEqual(path, edit.Path) {
				start, end, err := tomlValueSpan(body, n)
				if err != nil {
					return nil, err
				}
				if edit.After == nil {
					start = int(n.Raw.Offset)
				}
				return replaceDocumentSpans(body, []documentSpan{{start, end, replacement}}), nil
			}
			if pathPrefix(path, edit.Path) && n.Value().Kind == unstable.InlineTable {
				return patchInlineTOML(body, n.Value(), int(n.Raw.Offset+n.Raw.Length), edit.Path[len(path):], replacement, edit.After == nil)
			}
		}
	}
	if parser.Error() != nil || exists {
		// Replacing an explicit table or a parent synthesized by dotted keys is
		// deliberately rejected rather than removing its unrelated children.
		return nil, errDocument
	}
	line := quotedTOMLPath(edit.Path[bestDepth:]) + " = " + string(replacement) + newline
	if insertion > 0 && body[insertion-1] != '\n' {
		line = newline + line
	}
	return replaceDocumentSpans(body, []documentSpan{{insertion, insertion, []byte(line)}}), nil
}

// TOML 1.1 permits comments and trailing commas in multiline inline tables.
// Only the owned key/value and one separator are removed; trivia is retained.
func tomlSeparator(body []byte, start, end int) int {
	for i := start; i < end; i++ {
		switch body[i] {
		case '#':
			for i < end && body[i] != '\n' {
				i++
			}
		case ',':
			return i
		}
	}
	return -1
}

func patchInlineTOML(body []byte, table *unstable.Node, end int, path []string, replacement []byte, remove bool) ([]byte, error) {
	it := table.Children()
	var fields []*unstable.Node
	for it.Next() {
		if it.Node().Kind == unstable.KeyValue {
			fields = append(fields, it.Node())
		}
	}
	for i, field := range fields {
		key := tomlKey(field)
		if reflect.DeepEqual(key, path) {
			start, fieldEnd, err := tomlValueSpan(body, field)
			if err != nil {
				return nil, err
			}
			spans := []documentSpan{{start, fieldEnd, replacement}}
			if remove {
				spans[0].start = int(field.Raw.Offset)
				next := end - 1
				if i+1 < len(fields) {
					next = int(fields[i+1].Raw.Offset)
				}
				comma := tomlSeparator(body, fieldEnd, next)
				if comma < 0 && i > 0 {
					prior := fields[i-1]
					comma = tomlSeparator(body, int(prior.Raw.Offset+prior.Raw.Length), int(field.Raw.Offset))
				}
				if comma >= 0 {
					spans = append(spans, documentSpan{comma, comma + 1, nil})
				}
			}
			return replaceDocumentSpans(body, spans), nil
		}
		if pathPrefix(key, path) {
			if field.Value().Kind != unstable.InlineTable {
				return nil, errDocument
			}
			return patchInlineTOML(body, field.Value(), int(field.Raw.Offset+field.Raw.Length), path[len(key):], replacement, remove)
		}
	}
	if remove {
		return nil, errDocument
	}
	addition := quotedTOMLPath(path) + " = " + string(replacement)
	if len(fields) > 0 {
		addition += ", "
	}
	start := int(table.Raw.Offset) + 1
	return replaceDocumentSpans(body, []documentSpan{{start, start, []byte(addition)}}), nil
}
