package clientconfig

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func documentJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func documentEdit(t *testing.T, path []string, value any) fieldEdit {
	t.Helper()
	return fieldEdit{Path: path, After: documentJSON(t, value)}
}

func requireDocumentField(t *testing.T, codec string, body []byte, path []string, value json.RawMessage) {
	t.Helper()
	actual, err := inspectField(codec, body, path)
	if err != nil || !sameValue(actual, value) {
		t.Fatalf("field %q: got %s, want %s, error %v", path, actual, value, err)
	}
}

func TestDocumentTOMLSourcePreservation(t *testing.T) {
	before := []byte("# preserve heading\r\nmodel = 'old' # model comment\r\nmessage = '''\r\n[looks.like.a.table]\r\n# not a comment here\r\n'''\r\n[unrelated]\r\nenabled = true # user choice\r\n[empty] # preserve even when empty\r\n")
	before = append(bytes.Clone(documentBOM), before...)
	out, err := patchFields("toml", before, []fieldEdit{
		documentEdit(t, []string{"model"}, "模型新值"),
		documentEdit(t, []string{"model_providers", "uart2llm", "base_url"}, "http://127.0.0.1:9123/v1"),
		documentEdit(t, []string{"model_providers", "uart2llm", "supports_websockets"}, false),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, exact := range []string{
		"# preserve heading\r\n", " # model comment\r\n", "message = '''\r\n[looks.like.a.table]\r\n# not a comment here\r\n'''\r\n",
		"[unrelated]\r\nenabled = true # user choice\r\n[empty] # preserve even when empty\r\n",
	} {
		if !bytes.Contains(out, []byte(exact)) {
			t.Fatalf("lost unrelated source %q in %s", exact, out)
		}
	}
	if !bytes.HasPrefix(out, documentBOM) || bytes.Contains(bytes.ReplaceAll(out, []byte("\r\n"), nil), []byte("\n")) {
		t.Fatal("BOM or CRLF changed")
	}
	requireDocumentField(t, "toml", out, []string{"model"}, documentJSON(t, "模型新值"))
	requireDocumentField(t, "toml", out, []string{"model_providers", "uart2llm", "supports_websockets"}, json.RawMessage("false"))
	idempotent, err := patchFields("toml", out, []fieldEdit{documentEdit(t, []string{"model"}, "模型新值")})
	if err != nil || !bytes.Equal(out, idempotent) {
		t.Fatalf("same-value patch changed source: %v", err)
	}
}

func TestDocumentTOMLKeyForms(t *testing.T) {
	for _, fixture := range []struct {
		name, source string
		path         []string
	}{
		{"quoted header", "[\"model_providers\".'uart2llm']\n\"base_url\" = 'old' # retained\n", []string{"model_providers", "uart2llm", "base_url"}},
		{"dotted assignment", "model_providers . \"uart2llm\" . base_url = 'old' # retained\n", []string{"model_providers", "uart2llm", "base_url"}},
		{"literal dot", "[\"model.providers\".'uart.2llm']\n\"base.url\"='old' # retained\n", []string{"model.providers", "uart.2llm", "base.url"}},
		{"Unicode key", "[\"提供商\"]\n'模型'='old' # retained\n", []string{"提供商", "模型"}},
		{"escaped key", "[\"model\\u005fproviders\".uart2llm]\nbase_url='old' # retained\n", []string{"model_providers", "uart2llm", "base_url"}},
		{"empty key", "'' = 'old' # retained\n", []string{""}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			out, err := patchFields("toml", []byte(fixture.source), []fieldEdit{documentEdit(t, fixture.path, "更新")})
			if err != nil {
				t.Fatal(err)
			}
			requireDocumentField(t, "toml", out, fixture.path, documentJSON(t, "更新"))
			if !bytes.Contains(out, []byte("# retained")) {
				t.Fatal("comment lost")
			}
		})
	}
}

func TestDocumentTOMLInlineTables(t *testing.T) {
	for _, source := range []string{
		"model_providers = {uart2llm = {base_url = 'old', other = 9007199254740993}, unrelated = '保留'} # outside\n",
		"model_providers.uart2llm = {base_url = 'old', other = 9007199254740993} # outside\n",
		"[model_providers]\nuart2llm = {base_url = 'old', other = 9007199254740993} # outside\n",
		"model_providers = {uart2llm.base_url = 'old', uart2llm.other = 9007199254740993} # outside\n",
	} {
		t.Run(source, func(t *testing.T) {
			out, err := patchFields("toml", []byte(source), []fieldEdit{
				documentEdit(t, []string{"model_providers", "uart2llm", "base_url"}, "new"),
				documentEdit(t, []string{"model_providers", "uart2llm", "wire_api"}, "responses"),
			})
			if err != nil {
				t.Fatal(err)
			}
			requireDocumentField(t, "toml", out, []string{"model_providers", "uart2llm", "other"}, json.RawMessage("9007199254740993"))
			if !bytes.Contains(out, []byte("other = 9007199254740993")) || !bytes.Contains(out, []byte("# outside")) {
				t.Fatal("unrelated inline bytes changed")
			}
			out, err = patchFields("toml", out, []fieldEdit{{Path: []string{"model_providers", "uart2llm", "base_url"}}})
			if err != nil {
				t.Fatal(err)
			}
			requireDocumentField(t, "toml", out, []string{"model_providers", "uart2llm", "base_url"}, nil)
			requireDocumentField(t, "toml", out, []string{"model_providers", "uart2llm", "wire_api"}, documentJSON(t, "responses"))
		})
	}
}

func TestDocumentTOMLInlineDeletionSeparators(t *testing.T) {
	for _, source := range []string{
		"a = { owned = 'delete' } # outside\n",
		"a = { owned = 'delete', keep = true } # outside\n",
		"a = { keep = true, owned = 'delete' } # outside\n",
		"a = { first = 1, owned = 'delete', keep = true } # outside\n",
		"a = { owned = 'delete', } # outside\n",
		"a = {\n# before\nowned = '''delete\nmultiline''', # trailing\n# after\nkeep = true,\n} # outside\n",
		"a = {\nkeep = true, # separator\nowned = 'delete' # trailing\n# after\n} # outside\n",
		"a = {\n# before\nowned = 'delete' # trailing\n# after\n} # outside\n",
	} {
		t.Run(source, func(t *testing.T) {
			out, err := patchFields("toml", []byte(source), []fieldEdit{{Path: []string{"a", "owned"}}})
			if err != nil {
				t.Fatal(err)
			}
			requireDocumentField(t, "toml", out, []string{"a", "owned"}, nil)
			for _, marker := range []string{"# outside", "# before", "# trailing", "# after", "# separator"} {
				if strings.Contains(source, marker) && !bytes.Contains(out, []byte(marker)) {
					t.Fatalf("lost %s in %s", marker, out)
				}
			}
			if strings.Contains(source, "keep = true") {
				requireDocumentField(t, "toml", out, []string{"a", "keep"}, json.RawMessage("true"))
			} else {
				requireDocumentField(t, "toml", out, []string{"a"}, json.RawMessage("{}"))
			}
		})
	}
}

func TestDocumentTOMLMultilineDeletionAndEmptyTable(t *testing.T) {
	before := []byte("[owned] # header\ntext = \"\"\"\n[not.a.table]\n# part of value\n\"\"\" # keep trailing\n[empty]\n\n[other]\ntext = '''untouched'''\n")
	out, err := patchFields("toml", before, []fieldEdit{{Path: []string{"owned", "text"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := "[owned] # header\n # keep trailing\n[empty]\n\n[other]\ntext = '''untouched'''\n"
	if string(out) != want {
		t.Fatalf("unexpected deletion:\n%s", out)
	}
	requireDocumentField(t, "toml", out, []string{"owned"}, json.RawMessage("{}"))
}

func TestDocumentTOMLInsertionContexts(t *testing.T) {
	for _, source := range []string{
		"", "# comment without newline", "[unrelated]\nkey='stay'", "[model_providers]\n# parent comment\n[unrelated]\nkey='stay'\n",
		"[model_providers.uart2llm]\n# owned table\n[model_providers.other]\nkey='stay'\n", "model_providers.other.name='stay'\n",
		"model_providers={uart2llm={}}\n", "model_providers={uart2llm={# empty inline comment\n}}\n",
		"[[unrelated]]\nname='first'\n[[unrelated]]\nname='second'\n",
	} {
		t.Run(source, func(t *testing.T) {
			out, err := patchFields("toml", []byte(source), []fieldEdit{documentEdit(t, []string{"model_providers", "uart2llm", "base_url"}, "new")})
			if err != nil {
				t.Fatal(err)
			}
			requireDocumentField(t, "toml", out, []string{"model_providers", "uart2llm", "base_url"}, documentJSON(t, "new"))
			for _, marker := range []string{"key='stay'", "# parent comment", "# owned table", "# empty inline comment", "name='second'"} {
				if strings.Contains(source, marker) && !bytes.Contains(out, []byte(marker)) {
					t.Fatalf("lost %s", marker)
				}
			}
		})
	}
}

func TestDocumentInjectionAndValues(t *testing.T) {
	for _, codec := range []string{"toml", "json"} {
		for _, value := range []any{
			"\"\n[evil]\npwn=true\n#", "非ASCII 👩‍💻", "\x00\x01\x7f\b\f\t\r\n\\\"", true,
			json.Number("9007199254740993"), []any{"a", false, json.Number("42")}, map[string]any{"a.b": "v", "其他": true},
		} {
			t.Run(codec, func(t *testing.T) {
				path := []string{"model\"\n[injected]", "键.名\x7f"}
				out, err := patchFields(codec, nil, []fieldEdit{documentEdit(t, path, value)})
				if err != nil {
					t.Fatal(err)
				}
				requireDocumentField(t, codec, out, path, documentJSON(t, value))
				requireDocumentField(t, codec, out, []string{"evil"}, nil)
				requireDocumentField(t, codec, out, []string{"injected"}, nil)
			})
		}
	}
}

func TestDocumentTOMLArraysAndControlCharacters(t *testing.T) {
	for _, source := range []string{
		"\"owned=key\" = [1, 2] # retained\nkeep = true\n",
		"container = {\"owned=key\" = [1, 2], keep = true} # retained\n",
	} {
		path := []string{"owned=key"}
		if strings.HasPrefix(source, "container") {
			path = []string{"container", "owned=key"}
		}
		for _, value := range []any{
			[]any{"a", false, json.Number("42")},
			"\x00\x01\x7f\b\f\t\r\n\\\"",
		} {
			out, err := patchFields("toml", []byte(source), []fieldEdit{documentEdit(t, path, value)})
			if err != nil {
				t.Fatalf("synthetic regression value %T: %v", value, err)
			}
			requireDocumentField(t, "toml", out, path, documentJSON(t, value))
			if !bytes.Contains(out, []byte("# retained")) || !bytes.Contains(out, []byte("keep = true")) {
				t.Fatalf("array replacement damaged unrelated source: %s", out)
			}
		}
	}
}

func TestDocumentJSONPreservesValuesAndFormat(t *testing.T) {
	before := append(bytes.Clone(documentBOM), []byte("{\r\n  \"env\": {\"KEEP\": \"值\", \"TOKEN\": \"old\"},\r\n  \"unrelated\": [9007199254740993,1e300,null,{\"empty\":{}}],\r\n  \"permissions\": {\"allow\": [\"Read\"]}\r\n}\r\n")...)
	unrelated, err := inspectField("json", before, []string{"unrelated"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := patchFields("json", before, []fieldEdit{
		documentEdit(t, []string{"env", "TOKEN"}, "synthetic-token"),
		documentEdit(t, []string{"modelPicker"}, []any{map[string]any{"value": "中文", "description": "保留"}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	requireDocumentField(t, "json", out, []string{"unrelated"}, unrelated)
	requireDocumentField(t, "json", out, []string{"permissions"}, json.RawMessage(`{"allow":["Read"]}`))
	requireDocumentField(t, "json", out, []string{"env", "KEEP"}, documentJSON(t, "值"))
	if !bytes.HasPrefix(out, documentBOM) || bytes.Contains(bytes.ReplaceAll(out, []byte("\r\n"), nil), []byte("\n")) {
		t.Fatal("BOM or CRLF changed")
	}
	removed, err := patchFields("json", out, []fieldEdit{{Path: []string{"env", "TOKEN"}}})
	if err != nil {
		t.Fatal(err)
	}
	requireDocumentField(t, "json", removed, []string{"env", "TOKEN"}, nil)
	requireDocumentField(t, "json", removed, []string{"env", "KEEP"}, documentJSON(t, "值"))
}

func TestDocumentJSONDeletionRetainsEmptyObjects(t *testing.T) {
	out, err := patchFields("json", []byte(`{"env":{"owned":true},"unrelated":{}}`), []fieldEdit{{Path: []string{"env", "owned"}}})
	if err != nil {
		t.Fatal(err)
	}
	requireDocumentField(t, "json", out, []string{"env"}, json.RawMessage(`{}`))
	requireDocumentField(t, "json", out, []string{"unrelated"}, json.RawMessage(`{}`))
	missing, err := patchFields("json", nil, []fieldEdit{{Path: []string{"env", "missing"}}})
	if err != nil || len(missing) != 0 {
		t.Fatalf("deleting missing fields created a document: %v", err)
	}
}

func TestDocumentCatalogWholeValue(t *testing.T) {
	before := append(bytes.Clone(documentBOM), []byte("{\r\n\"models\": [{\"id\":\"before\"}]\r\n}\r\n")...)
	after := json.RawMessage(`{"models":[{"id":"新模型"}],"version":1}`)
	out, err := patchFields("catalog", before, []fieldEdit{{After: after}})
	if err != nil {
		t.Fatal(err)
	}
	requireDocumentField(t, "catalog", out, nil, after)
	if !bytes.HasPrefix(out, documentBOM) || !bytes.Contains(out, []byte("\r\n")) {
		t.Fatal("catalog BOM/CRLF changed")
	}
	removed, err := patchFields("catalog", out, []fieldEdit{{}})
	if err != nil || len(removed) != 0 {
		t.Fatalf("catalog removal: %v", err)
	}
	requireDocumentField(t, "catalog", nil, nil, nil)
}

func TestDocumentRejectsMalformedSourceWithoutLeaking(t *testing.T) {
	const secret = "SYNTHETIC-PRIVATE-VALUE"
	cases := []struct{ codec, source string }{
		{"toml", "key='" + secret + "'\nkey='duplicate'\n"},
		{"toml", "key='" + secret + "'\n\"k\\u0065y\"=2\n"},
		{"toml", "key='" + secret + "'\n[key]\n"},
		{"toml", "[x]\na='" + secret + "'\n[x]\n"},
		{"toml", "token=\"" + secret + "\n"},
		{"toml", "token='" + secret + "'\nkey=\xff"},
		{"json", `{"token":"` + secret + `","token":"duplicate"}`},
		{"json", `{"token":"` + secret + `","nested":{"x":1,"\u0078":2}}`},
		{"json", `{"token":"` + secret + `","x":"\ud800"}`},
		{"json", `{"token":"` + secret + `","x":"\udc00"}`},
		{"json", `{"token":"` + secret + `","x":"\ud800\u0041"}`},
		{"json", `{"token":"` + secret + `"} {}`},
		{"json", `{"token":"` + secret + `",}`},
		{"json", "{\"token\":\"" + secret + "\",\"x\":\"\xff\"}"},
		{"json", `[]`}, {"json", `null`}, {"json", " \r\n"},
		{"catalog", `{"nested":{"x":1,"x":2}}`}, {"unknown", secret},
	}
	for _, tc := range cases {
		t.Run(tc.codec+"/"+tc.source, func(t *testing.T) {
			path := []string{"model"}
			if tc.codec == "catalog" {
				path = nil
			}
			_, inspectErr := inspectField(tc.codec, []byte(tc.source), path)
			_, patchErr := patchFields(tc.codec, []byte(tc.source), []fieldEdit{documentEdit(t, path, "new")})
			for _, err := range []error{inspectErr, patchErr} {
				if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), tc.source) {
					t.Fatalf("missing or unsafe error: %v", err)
				}
			}
		})
	}
}

func TestDocumentRejectsAncestorTypeConflicts(t *testing.T) {
	for _, fixture := range []struct{ codec, source string }{
		{"toml", "env='synthetic-secret'\n"}, {"toml", "env=[1,2]\n"},
		{"toml", "[[env]]\nkey=1\n"}, {"json", `{"env":null}`},
		{"json", `{"env":"synthetic-secret"}`}, {"json", `{"env":[]}`},
	} {
		t.Run(fixture.codec+fixture.source, func(t *testing.T) {
			path := []string{"env", "owned"}
			if _, err := inspectField(fixture.codec, []byte(fixture.source), path); err == nil {
				t.Fatal("inspect accepted non-object ancestor")
			}
			for _, after := range []json.RawMessage{nil, documentJSON(t, "new")} {
				if _, err := patchFields(fixture.codec, []byte(fixture.source), []fieldEdit{{Path: path, After: after}}); err == nil {
					t.Fatal("patch accepted non-object ancestor")
				}
			}
		})
	}
}

func TestDocumentRejectsUnsafeEdits(t *testing.T) {
	for _, codec := range []string{"json", "toml"} {
		for _, edits := range [][]fieldEdit{
			{{Path: nil, After: json.RawMessage(`true`)}},
			{{Path: []string{"a"}, After: json.RawMessage(`{"x":1,"x":2}`)}},
			{{Path: []string{"a"}, After: json.RawMessage(`"\ud800"`)}},
			{{Path: []string{"a"}, After: json.RawMessage{}}},
			{{Path: []string{"a"}, After: json.RawMessage(`1 2`)}},
			{{Path: []string{"a"}}, {Path: []string{"a"}}},
			{{Path: []string{"a"}}, {Path: []string{"a", "b"}}},
			{{Path: []string{"a", "b"}}, {Path: []string{"a"}}},
			{{Path: []string{"\xff"}, After: json.RawMessage(`true`)}},
		} {
			if _, err := patchFields(codec, nil, edits); err == nil {
				t.Fatalf("accepted unsafe %s edit: %v", codec, edits)
			}
		}
	}
	for _, raw := range []string{`null`, `[null]`, `{"x":null}`, `9223372036854775808`, `1e9999`} {
		if _, err := patchFields("toml", nil, []fieldEdit{{Path: []string{"x"}, After: json.RawMessage(raw)}}); err == nil {
			t.Fatalf("accepted unrepresentable TOML value %s", raw)
		}
	}
	if _, err := patchFields("toml", []byte("[parent]\nkeep=true\n"), []fieldEdit{documentEdit(t, []string{"parent"}, "replace")}); err == nil {
		t.Fatal("accepted destructive explicit-table replacement")
	}
	if _, err := patchFields("catalog", nil, []fieldEdit{documentEdit(t, []string{"models"}, "new")}); err == nil {
		t.Fatal("accepted catalog partial field")
	}
}

func TestDocumentSameValueExactSemantics(t *testing.T) {
	for _, tc := range []struct {
		a, b  string
		equal bool
	}{
		{`{"b":2,"a":1}`, ` { "a":1.0,"b":2e0 } `, true},
		{`[1,"a",null]`, `[1.0,"a",null]`, true},
		{`9007199254740992`, `9007199254740993`, false},
		{`9007199254740993`, `9007199254740993.0000`, true},
		{`1e99999999999999999999999`, `10e99999999999999999999998`, true},
		{`0`, `-0.0e-9999999999999999999999999`, true},
		{`0.0001`, `1e-4`, true}, {`1e+001`, `10.0`, true},
		{`"1"`, `1`, false}, {`true`, `1`, false}, {`null`, `{}`, false},
		{`{"x":null}`, `{"y":null}`, false}, {`[1,2]`, `[2,1]`, false},
		{`{"x":1,"x":1}`, `{"x":1}`, false}, {`"\ud800"`, `"�"`, false},
		{`"\ud83d\ude00"`, `"😀"`, true}, {`"\\ud800"`, `"\\ud800"`, true},
		{`1 2`, `1 2`, false},
	} {
		if got := sameValue(json.RawMessage(tc.a), json.RawMessage(tc.b)); got != tc.equal {
			t.Fatalf("sameValue(%s,%s) = %v", tc.a, tc.b, got)
		}
	}
	if !sameValue(nil, nil) || sameValue(nil, json.RawMessage(`null`)) || sameValue(json.RawMessage{}, nil) || sameValue(json.RawMessage{}, json.RawMessage{}) {
		t.Fatal("absence/null/invalid empty raw message conflated")
	}
}

func TestDocumentNoOpPreservesSource(t *testing.T) {
	for _, tc := range []struct{ codec, source string }{
		{"toml", "# comment\nmodel='existing' # trailing\n[empty]\n"},
		{"json", "{ \"model\" : \"existing\", \"empty\":{} }"},
		{"catalog", "{ \"models\": [] }"},
	} {
		for _, edits := range [][]fieldEdit{nil, {}} {
			out, err := patchFields(tc.codec, []byte(tc.source), edits)
			if err != nil || string(out) != tc.source {
				t.Fatalf("no-op changed source: %v", err)
			}
		}
		if tc.codec == "catalog" {
			continue
		}
		for _, edit := range []fieldEdit{documentEdit(t, []string{"model"}, "existing"), {Path: []string{"missing", "leaf"}}} {
			out, err := patchFields(tc.codec, []byte(tc.source), []fieldEdit{edit})
			if err != nil || string(out) != tc.source {
				t.Fatalf("semantic no-op changed source: %v", err)
			}
		}
	}
}

func TestDocumentJSONDepthBound(t *testing.T) {
	deep := strings.Repeat("[", 258) + "0" + strings.Repeat("]", 258)
	if sameValue(json.RawMessage(deep), json.RawMessage(deep)) {
		t.Fatal("accepted excessive recursion")
	}
	if _, err := patchFields("catalog", []byte(deep), nil); err == nil {
		t.Fatal("accepted excessively nested catalog")
	}
}
