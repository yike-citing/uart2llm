package admin

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAggregationOpenAPIContract(t *testing.T) {
	var document struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(openAPIDocument, &document); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/catalog", "/catalog/discover", "/catalog/publish", "/usage/requests", "/usage/summary", "/clients", "/clients/{client}/plan", "/clients/{client}/apply", "/clients/{client}/restore"} {
		operations, ok := document.Paths["/admin/v1"+path]
		if !ok {
			t.Errorf("missing OpenAPI route %s", path)
			continue
		}
		for _, raw := range operations {
			var operation struct {
				Security  []any          `json:"security"`
				Responses map[string]any `json:"responses"`
			}
			if err := json.Unmarshal(raw, &operation); err != nil {
				t.Fatal(err)
			}
			if len(operation.Security) != 2 || operation.Responses["400"] == nil || operation.Responses["401"] == nil || operation.Responses["403"] == nil || operation.Responses["409"] == nil || operation.Responses["503"] == nil {
				t.Errorf("missing route protections %s", path)
			}
		}
	}
	var tree any
	if err := json.Unmarshal(openAPIDocument, &tree); err != nil {
		t.Fatal(err)
	}
	var checkReferences func(any)
	checkReferences = func(node any) {
		switch value := node.(type) {
		case map[string]any:
			if reference, ok := value["$ref"].(string); ok {
				name := strings.TrimPrefix(reference, "#/components/schemas/")
				if name == reference || document.Components.Schemas[name] == nil {
					t.Errorf("unresolved OpenAPI reference %s", reference)
				}
			}
			for _, child := range value {
				checkReferences(child)
			}
		case []any:
			for _, child := range value {
				checkReferences(child)
			}
		}
	}
	checkReferences(tree)
}
