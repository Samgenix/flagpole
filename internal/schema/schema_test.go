package schema

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	object := `{"type":"json","fields":{"retries":"number","region":"string"}}`
	flag := `{"type":"flag"}`
	experiment := `{"type":"experiment"}`
	tests := []struct {
		schema, value string
		wantErr       string // empty means valid; otherwise the error must contain it
	}{
		{experiment, `{"variants":[{"name":"control","weight":50},{"name":"treatment","weight":50}]}`, ""},
		{experiment, `{"variants":[{"name":"a","weight":33.3},{"name":"b","weight":33.3},{"name":"c","weight":33.4}]}`, ""},
		{experiment, `{"variants":[{"name":"only","weight":100}]}`, ""},
		{experiment, `{"variants":[{"name":"control","weight":50},{"name":"treatment","weight":40}]}`, "add up to 90"},
		{experiment, `{"variants":[{"name":"control","weight":50},{"name":"control","weight":50}]}`, "twice"},
		{experiment, `{"variants":[{"name":"control","weight":100},{"name":"treatment","weight":-20}]}`, "variants[1].weight"},
		{experiment, `{"variants":[{"name":"control","weight":50},{"name":"treatment"}]}`, "variants[1].weight"},
		{experiment, `{"variants":[{"name":"Big Button","weight":100}]}`, "variants[0].name"},
		{experiment, `{"variants":[]}`, "variants"},
		{experiment, `{}`, "variants"},
		{experiment, `{"variants":[{"name":"control","weight":100}],"rollout":10}`, "rollout"},
		{experiment, `"control"`, "value"},
		{flag, `{"rollout":10}`, ""},
		{flag, `{"rollout":0.5,"rules":[{"attribute":"country","in":["NG","GH"],"on":true}]}`, ""},
		{flag, `{"rollout":101}`, "rollout"},
		{flag, `{"rollout":-1}`, "rollout"},
		{flag, `{}`, "rollout"},
		{flag, `{"rollout":"10"}`, "rollout"},
		{flag, `true`, "value"},
		{flag, `{"rollout":10,"rolout":5}`, "rolout"},
		{flag, `{"rollout":10,"rules":[{"in":["NG"],"on":true}]}`, "rules[0].attribute"},
		{flag, `{"rollout":10,"rules":[{"attribute":"country","in":[],"on":true}]}`, "rules[0].in"},
		{flag, `{"rollout":10,"rules":[{"attribute":"country","in":["NG"]}]}`, "rules[0].on"},
		{flag, `{"rollout":10,"rules":[{"attribute":"country","in":[234],"on":true}]}`, "in"},
		{`{"type":"flag","fields":{"a":"number"}}`, `{"rollout":1}`, "fields"},

		{`{"type":"boolean"}`, `true`, ""},
		{`{"type":"number"}`, `1.5`, ""},
		{`{"type":"string"}`, `"hi"`, ""},
		{`{"type":"json"}`, `[1, {"a": null}]`, ""},
		{object, `{"retries":3,"region":"eu"}`, ""},

		{`{"type":"number"}`, `"1"`, "value"},
		{`{"type":"boolean"}`, `0`, "value"},
		{`{"type":"string"}`, ``, "value"},
		{object, `{"retries":3}`, "region"},
		{object, `{"retries":3,"region":"eu","extra":1}`, "extra"},
		{object, `{"retries":3,"region":5}`, "region"},
		{object, `[1]`, "value"},
		{`{"type":"float"}`, `1`, "type"},
		{`{"type":"number","fields":{"a":"number"}}`, `1`, "fields"},
		{`{"type":"json","fields":{"a":"float"}}`, `{"a":1}`, "a"},
		{`{"kind":"number"}`, `1`, "kind"},
		{``, `1`, "schema"},
	}
	for _, tt := range tests {
		err := Validate(json.RawMessage(tt.schema), json.RawMessage(tt.value))
		switch {
		case tt.wantErr == "" && err != nil:
			t.Errorf("Validate(%s, %s) = %v, want valid", tt.schema, tt.value, err)
		case tt.wantErr != "" && err == nil:
			t.Errorf("Validate(%s, %s) passed, want an error naming %q", tt.schema, tt.value, tt.wantErr)
		case tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr):
			t.Errorf("Validate(%s, %s) = %q, want it to name %q", tt.schema, tt.value, err, tt.wantErr)
		}
	}
}

func TestCheckName(t *testing.T) {
	for _, good := range []string{"checkout", "timeout_ms", "a", "v2-flags", "9lives"} {
		if err := CheckName(good); err != nil {
			t.Errorf("CheckName(%q) = %v, want valid", good, err)
		}
	}
	for _, bad := range []string{"", "Checkout", "a,b", "a/b", "a b", "-a", "_a", "a.b", strings.Repeat("a", 64)} {
		if CheckName(bad) == nil {
			t.Errorf("CheckName(%q) passed, want an error", bad)
		}
	}
}
