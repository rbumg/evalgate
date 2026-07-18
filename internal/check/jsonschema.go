package check

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
)

// schema is the subset of JSON Schema evalgate validates:
// type, required, properties, items, enum. Nested schemas work; anything
// else (allOf, pattern, format, ...) is intentionally out of scope.
type schema struct {
	typ        string
	required   []string
	properties map[string]*schema
	items      *schema
	enum       []any
}

func compileSchema(raw map[string]any) (*schema, error) {
	s := &schema{}
	for key, v := range raw {
		switch key {
		case "type":
			t, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("type must be a string, got %T", v)
			}
			switch t {
			case "string", "number", "integer", "boolean", "object", "array", "null":
				s.typ = t
			default:
				return nil, fmt.Errorf("unsupported type %q", t)
			}
		case "required":
			list, ok := toAnySlice(v)
			if !ok {
				return nil, fmt.Errorf("required must be a list")
			}
			for _, r := range list {
				name, ok := r.(string)
				if !ok {
					return nil, fmt.Errorf("required entries must be strings, got %T", r)
				}
				s.required = append(s.required, name)
			}
		case "properties":
			props, ok := toStringMap(v)
			if !ok {
				return nil, fmt.Errorf("properties must be a mapping")
			}
			s.properties = map[string]*schema{}
			for name, sub := range props {
				subMap, ok := toStringMap(sub)
				if !ok {
					return nil, fmt.Errorf("property %q must be a schema mapping", name)
				}
				compiled, err := compileSchema(subMap)
				if err != nil {
					return nil, fmt.Errorf("property %q: %w", name, err)
				}
				s.properties[name] = compiled
			}
		case "items":
			subMap, ok := toStringMap(v)
			if !ok {
				return nil, fmt.Errorf("items must be a schema mapping")
			}
			compiled, err := compileSchema(subMap)
			if err != nil {
				return nil, fmt.Errorf("items: %w", err)
			}
			s.items = compiled
		case "enum":
			list, ok := toAnySlice(v)
			if !ok || len(list) == 0 {
				return nil, fmt.Errorf("enum must be a non-empty list")
			}
			s.enum = list
		default:
			return nil, fmt.Errorf("unsupported schema keyword %q", key)
		}
	}
	return s, nil
}

func toAnySlice(v any) ([]any, bool) {
	s, ok := v.([]any)
	return s, ok
}

func toStringMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func (s *schema) validate(v any, path string) error {
	switch s.typ {
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("%s: expected string, got %s", path, jsonTypeName(v))
		}
	case "number":
		if _, ok := asFloat(v); !ok {
			return fmt.Errorf("%s: expected number, got %s", path, jsonTypeName(v))
		}
	case "integer":
		f, ok := asFloat(v)
		if !ok || f != float64(int64(f)) {
			return fmt.Errorf("%s: expected integer, got %s", path, jsonTypeName(v))
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s: expected boolean, got %s", path, jsonTypeName(v))
		}
	case "object":
		if _, ok := v.(map[string]any); !ok {
			return fmt.Errorf("%s: expected object, got %s", path, jsonTypeName(v))
		}
	case "array":
		if _, ok := v.([]any); !ok {
			return fmt.Errorf("%s: expected array, got %s", path, jsonTypeName(v))
		}
	case "null":
		if v != nil {
			return fmt.Errorf("%s: expected null, got %s", path, jsonTypeName(v))
		}
	}

	if s.enum != nil {
		found := false
		for _, e := range s.enum {
			if jsonEqual(e, v) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s: value %v not in enum %v", path, v, s.enum)
		}
	}

	if obj, ok := v.(map[string]any); ok {
		for _, req := range s.required {
			if _, present := obj[req]; !present {
				return fmt.Errorf("%s: missing required property %q", path, req)
			}
		}
		for name, sub := range s.properties {
			if pv, present := obj[name]; present {
				if err := sub.validate(pv, path+"."+name); err != nil {
					return err
				}
			}
		}
	}

	if arr, ok := v.([]any); ok && s.items != nil {
		for i, item := range arr {
			if err := s.items.validate(item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// jsonEqual compares an enum value (from YAML, where numbers may be int) with
// a decoded JSON value (where numbers are float64).
func jsonEqual(a, b any) bool {
	fa, aok := asFloat(a)
	fb, bok := asFloat(b)
	if aok || bok {
		return aok && bok && fa == fb
	}
	return reflect.DeepEqual(a, b)
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func jsonTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, json.Number:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return fmt.Sprintf("%T", v)
	}
}

var fenceRe = regexp.MustCompile("(?s)```(?:json)?\\s*(.*?)```")

type schemaScorer struct {
	schema *schema
}

func (s *schemaScorer) Type() string { return "json_schema" }

func (s *schemaScorer) Score(_ context.Context, response string) (Result, error) {
	text := strings.TrimSpace(response)
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		// Second chance: models love fencing JSON in markdown.
		if m := fenceRe.FindStringSubmatch(text); m != nil {
			if err2 := json.Unmarshal([]byte(strings.TrimSpace(m[1])), &v); err2 != nil {
				return binary("json_schema", false, fmt.Sprintf("response is not valid JSON: %v", err2)), nil
			}
		} else {
			return binary("json_schema", false, fmt.Sprintf("response is not valid JSON: %v", err)), nil
		}
	}
	if err := s.schema.validate(v, "$"); err != nil {
		return binary("json_schema", false, err.Error()), nil
	}
	return binary("json_schema", true, ""), nil
}
