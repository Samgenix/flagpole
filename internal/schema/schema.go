// Package schema checks a config value against its schema. The server and the
// flagpole command both use it, so a file that passes in CI passes at the server.
package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

// schema describes what a config's value may be. Type is boolean, number,
// string, json, flag or experiment. A json config may list its fields; the
// value must then be an object with exactly those fields, each of the listed
// type. A flag's and an experiment's value have a fixed shape of their own,
// see checkFlag and checkExperiment.
type schema struct {
	Type   string            `json:"type"`
	Fields map[string]string `json:"fields"`
}

// Validate reports the first way value breaks schemaJSON, naming the field.
func Validate(schemaJSON, value json.RawMessage) error {
	var s schema
	if err := decodeStrict(schemaJSON, &s); err != nil {
		return fmt.Errorf("schema: %v", err)
	}
	var v any
	if err := json.Unmarshal(value, &v); err != nil {
		return fmt.Errorf("value: not valid JSON")
	}

	if s.Type != "json" && s.Fields != nil {
		return fmt.Errorf("schema.fields: only allowed when type is json")
	}
	switch s.Type {
	case "flag":
		return checkFlag(value)
	case "experiment":
		return checkExperiment(value)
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
	return fmt.Errorf("%s: unknown type %q (want boolean, number, string or json; a config may also be a flag or an experiment)", where, want)
}

// flag is the value of a config of type flag: the percentage of units that
// get it, and rules that decide it for units with certain attributes. The
// client libraries read the same shape. The pointers tell "missing" from 0 and false.
type flag struct {
	Rollout *float64 `json:"rollout"`
	Rules   []struct {
		Attribute string   `json:"attribute"`
		In        []string `json:"in"`
		On        *bool    `json:"on"`
	} `json:"rules"`
}

func checkFlag(value json.RawMessage) error {
	var f flag
	if err := decodeStrict(value, &f); err != nil {
		return fmt.Errorf("value: not a flag: %v", err)
	}
	if f.Rollout == nil || *f.Rollout < 0 || *f.Rollout > 100 {
		return fmt.Errorf(`field "rollout": want a percentage from 0 to 100`)
	}
	for i, r := range f.Rules {
		switch {
		case r.Attribute == "":
			return fmt.Errorf("rules[%d].attribute: missing", i)
		case len(r.In) == 0:
			return fmt.Errorf("rules[%d].in: want at least one value", i)
		case r.On == nil:
			return fmt.Errorf("rules[%d].on: missing (true or false)", i)
		}
	}
	return nil
}

// experiment is the value of a config of type experiment: named variants and
// the percentage of units each should get.
type experiment struct {
	Variants []struct {
		Name   string   `json:"name"`
		Weight *float64 `json:"weight"`
	} `json:"variants"`
}

func checkExperiment(value json.RawMessage) error {
	var e experiment
	if err := decodeStrict(value, &e); err != nil {
		return fmt.Errorf("value: not an experiment: %v", err)
	}
	if len(e.Variants) == 0 {
		return fmt.Errorf(`field "variants": want at least one variant`)
	}
	seen := map[string]bool{}
	total := 0 // in buckets: hundredths of a percent, as the clients count them
	for i, v := range e.Variants {
		if err := CheckName(v.Name); err != nil {
			return fmt.Errorf("variants[%d].name: %v", i, err)
		}
		if seen[v.Name] {
			return fmt.Errorf("variants[%d].name: %q is listed twice", i, v.Name)
		}
		seen[v.Name] = true
		if v.Weight == nil || *v.Weight < 0 || *v.Weight > 100 {
			return fmt.Errorf("variants[%d].weight: want a percentage from 0 to 100", i)
		}
		total += int(math.Round(*v.Weight * 100))
	}
	// Exactly 100, so every bucket belongs to a variant and no unit is left out.
	if total != 10000 {
		return fmt.Errorf("variants: the weights add up to %v, want 100", float64(total)/100)
	}
	return nil
}

// decodeStrict decodes data into v and rejects any field v does not have, so
// a misspelt "rolout" is an error and not a flag silently left at 0.
func decodeStrict(data json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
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

// CheckName reports why s cannot be a tenant, config key or person name.
// Names appear in URLs, file names and comma-separated lists, so they are
// kept to lower-case letters, digits, "-" and "_".
func CheckName(s string) error {
	if s == "" || len(s) > 63 {
		return fmt.Errorf("name %q: want 1 to 63 characters", s)
	}
	for i, c := range s {
		letterOrDigit := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !letterOrDigit && (i == 0 || (c != '-' && c != '_')) {
			return fmt.Errorf("name %q: want lower-case letters, digits, - and _, starting with a letter or digit", s)
		}
	}
	return nil
}

// CheckOwners reports why a tenant's owners list is not acceptable: it needs
// at least one valid name, and no name twice.
func CheckOwners(owners []string) error {
	if len(owners) == 0 {
		return fmt.Errorf("owners: want at least one name")
	}
	seen := map[string]bool{}
	for _, o := range owners {
		if err := CheckName(o); err != nil {
			return fmt.Errorf("owners: %v", err)
		}
		if seen[o] {
			return fmt.Errorf("owners: %q is listed twice", o)
		}
		seen[o] = true
	}
	return nil
}
