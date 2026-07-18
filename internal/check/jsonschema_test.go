package check

import (
	"context"
	"strings"
	"testing"

	"github.com/rbumg/evalgate/internal/config"
)

// schemas are written the way they arrive from YAML: numbers may be int.
func objSchema() map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []any{"name", "priority"},
		"properties": map[string]any{
			"name":     map[string]any{"type": "string"},
			"priority": map[string]any{"type": "integer"},
			"severity": map[string]any{"enum": []any{"low", "high"}},
			"score":    map[string]any{"type": "number"},
			"tags": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
			"meta": map[string]any{
				"type":     "object",
				"required": []any{"source"},
				"properties": map[string]any{
					"source": map[string]any{"type": "string"},
				},
			},
		},
	}
}

func TestJSONSchema(t *testing.T) {
	tests := []struct {
		name       string
		schema     map[string]any
		response   string
		pass       bool
		wantDetail string
	}{
		{"valid object", objSchema(), `{"name": "x", "priority": 2}`, true, ""},
		{"not json", objSchema(), "definitely not json", false, "not valid JSON"},
		{"missing required", objSchema(), `{"name": "x"}`, false, `missing required property "priority"`},
		{"wrong type", objSchema(), `{"name": 5, "priority": 2}`, false, "$.name: expected string"},
		{"integer rejects float", objSchema(), `{"name": "x", "priority": 2.5}`, false, "expected integer"},
		{"number accepts float", objSchema(), `{"name": "x", "priority": 2, "score": 0.7}`, true, ""},
		{"enum ok", objSchema(), `{"name": "x", "priority": 1, "severity": "high"}`, true, ""},
		{"enum violation", objSchema(), `{"name": "x", "priority": 1, "severity": "medium"}`, false, "not in enum"},
		{"array items ok", objSchema(), `{"name": "x", "priority": 1, "tags": ["a", "b"]}`, true, ""},
		{"array item wrong type", objSchema(), `{"name": "x", "priority": 1, "tags": ["a", 3]}`, false, "$.tags[1]: expected string"},
		{"nested object", objSchema(), `{"name": "x", "priority": 1, "meta": {"source": "crm"}}`, true, ""},
		{"nested missing required", objSchema(), `{"name": "x", "priority": 1, "meta": {}}`, false, `$.meta: missing required property "source"`},
		{"top-level not object", objSchema(), `[1, 2]`, false, "expected object"},
		{"fenced json accepted", objSchema(), "```json\n{\"name\": \"x\", \"priority\": 2}\n```", true, ""},
		{
			"int enum matches json float",
			map[string]any{"enum": []any{1, 2, 3}},
			`2`,
			true, "",
		},
		{
			"null type",
			map[string]any{"type": "null"},
			`null`,
			true, "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := New(config.Check{Type: "json_schema", Schema: tt.schema}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.Score(context.Background(), tt.response)
			if err != nil {
				t.Fatal(err)
			}
			if r.Pass != tt.pass {
				t.Fatalf("pass = %v, want %v (detail: %s)", r.Pass, tt.pass, r.Detail)
			}
			if tt.wantDetail != "" && !strings.Contains(r.Detail, tt.wantDetail) {
				t.Fatalf("detail %q does not contain %q", r.Detail, tt.wantDetail)
			}
		})
	}
}

func TestSchemaCompileErrors(t *testing.T) {
	tests := []struct {
		name   string
		schema map[string]any
	}{
		{"unsupported keyword", map[string]any{"allOf": []any{}}},
		{"unsupported type", map[string]any{"type": "date"}},
		{"bad required", map[string]any{"required": "name"}},
		{"bad property schema", map[string]any{"properties": map[string]any{"x": "string"}}},
		{"empty enum", map[string]any{"enum": []any{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(config.Check{Type: "json_schema", Schema: tt.schema}, Options{}); err == nil {
				t.Fatal("want compile error, got nil")
			}
		})
	}
}
