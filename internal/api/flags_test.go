package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

func TestFlagsListsTheLatestVersionOfEachFlagAndExperiment(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(Handler(s, fleet.New(), 0))
	defer srv.Close()
	ctx := context.Background()

	list := func() []json.RawMessage {
		t.Helper()
		resp, err := http.Get(srv.URL + "/v1/flags")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Flags []struct {
				Tenant, Key string
				Seq         int64
				Schema      struct{ Type string }
				Value       json.RawMessage
			}
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v1/flags: status %d, %v", resp.StatusCode, err)
		}
		var rows []json.RawMessage
		for _, f := range out.Flags {
			row, _ := json.Marshal([]any{f.Tenant, f.Key, f.Schema.Type, f.Seq, f.Value})
			rows = append(rows, row)
		}
		return rows
	}
	put := func(tenant, key, schema, value string) int64 {
		t.Helper()
		v, err := s.Put(ctx, tenant, key, json.RawMessage(schema), json.RawMessage(value), "test")
		if err != nil {
			t.Fatal(err)
		}
		return v.Seq
	}

	if got := list(); len(got) != 0 {
		t.Fatalf("with no configs: %s, want an empty list", got)
	}

	put("demo", "greeting", `{"type":"string"}`, `"hi"`) // not a flag: never listed
	put("demo", "new_checkout", `{"type":"flag"}`, `{"rollout":10}`)
	exp := put("demo", "button_color", `{"type":"experiment"}`, `{"variants":[{"name":"blue","weight":100}]}`)
	flag := put("demo", "new_checkout", `{"type":"flag"}`, `{"rollout":20}`)
	// A config that was a flag and is now a plain boolean is no longer listed.
	put("checkout", "old_flag", `{"type":"flag"}`, `{"rollout":5}`)
	put("checkout", "old_flag", `{"type":"boolean"}`, `true`)

	got := list()
	if len(got) != 2 {
		t.Fatalf("flags = %s, want the experiment and the flag", got)
	}
	// Sorted by tenant, then key; each at its latest version.
	wantExp, _ := json.Marshal([]any{"demo", "button_color", "experiment", exp, json.RawMessage(`{"variants":[{"name":"blue","weight":100}]}`)})
	wantFlag, _ := json.Marshal([]any{"demo", "new_checkout", "flag", flag, json.RawMessage(`{"rollout":20}`)})
	if string(got[0]) != string(wantExp) || string(got[1]) != string(wantFlag) {
		t.Errorf("flags = %s\nwant    [%s %s]", got, wantExp, wantFlag)
	}
}
