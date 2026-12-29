package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// schema describes what a config's value may be. Type is boolean, number,
// string or json. A json config may list its fields; the value must then be an
// object with exactly those fields, each of the listed type.
type schema struct {
	Type   string            `json:"type"`
	Fields map[string]string `json:"fields"`
}

// validate reports the first way value breaks schemaJSON, naming the field.
func validate(schemaJSON, value json.RawMessage) error {
	var s schema
	dec := json.NewDecoder(bytes.NewReader(schemaJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return fmt.Errorf("schema: %v", err)
	}
	var v any
	if err := json.Unmarshal(value, &v); err != nil {
		return fmt.Errorf("value: not valid JSON")
	}

	if s.Type != "json" && s.Fields != nil {
		return fmt.Errorf("schema.fields: only allowed when type is json")
	}
	if err := check("value", s.Type, v); err != nil || s.Fields == nil {
		return err
	}

	object, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("value: want an object with the schema's fields, got %s", typeOf(v))
	}
	for _, name := range sortedKeys(s.Fields) {
		fieldValue, present := object[name]
		if !present {
			return fmt.Errorf("field %q: missing", name)
		}
		if err := check(fmt.Sprintf("field %q", name), s.Fields[name], fieldValue); err != nil {
			return err
		}
	}
	for _, name := range sortedKeys(object) {
		if _, known := s.Fields[name]; !known {
			return fmt.Errorf("field %q: not in the schema", name)
		}
	}
	return nil
}

// check reports whether v has the wanted type. "json" accepts anything.
func check(where, want string, v any) error {
	switch want {
	case "json":
		return nil
	case "boolean", "number", "string":
		if got := typeOf(v); got != want {
			return fmt.Errorf("%s: want %s, got %s", where, want, got)
		}
		return nil
	}
	return fmt.Errorf("%s: unknown type %q (want boolean, number, string or json)", where, want)
}

func typeOf(v any) string {
	switch v.(type) {
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case nil:
		return "null"
	case []any:
		return "array"
	}
	return "object"
}

// sortedKeys makes the first error reported the same on every run.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
