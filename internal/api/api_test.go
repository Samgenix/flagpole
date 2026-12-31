package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// put writes a config version straight to the store. Writing over HTTP is
// package control's job and is tested there.
func put(t *testing.T, s *store.Store, tenant, key, value string) store.Version {
	t.Helper()
	v, err := s.Put(context.Background(), tenant, key, json.RawMessage(`{"type":"number"}`), json.RawMessage(value), "test")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func changes(t *testing.T, base, query string) changesResponse {
	t.Helper()
	resp, err := http.Get(base + "/v1/changes?" + query)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/changes?%s: status %d", query, resp.StatusCode)
	}
	var out changesResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestChanges(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(Handler(s, fleet.New(), 0))
	defer srv.Close()

	put(t, s, "checkout", "timeout_ms", "100")
	put(t, s, "checkout", "timeout_ms", "200")

	all := changes(t, srv.URL, "tenants=checkout,search&after=0")
	if len(all.Versions) != 2 {
		t.Fatalf("writing twice gave %d versions, want 2", len(all.Versions))
	}
	first := all.Versions[0]
	if first.Tenant != "checkout" || first.Key != "timeout_ms" || string(first.Value) != "100" || first.Author != "test" {
		t.Fatalf("unexpected first version: %+v", first)
	}

	later := changes(t, srv.URL, fmt.Sprintf("tenants=checkout&after=%d", first.Seq))
	if len(later.Versions) != 1 || string(later.Versions[0].Value) != "200" {
		t.Fatalf("after the first version, got %+v, want only the second", later.Versions)
	}
	if none := changes(t, srv.URL, fmt.Sprintf("tenants=checkout&after=%d", later.Cursor)); len(none.Versions) != 0 || none.Cursor != later.Cursor {
		t.Fatalf("at the latest cursor, got %+v", none)
	}
}

func TestBadRequests(t *testing.T) {
	srv := httptest.NewServer(Handler(storetest.Open(t), fleet.New(), 0))
	defer srv.Close()

	for _, query := range []string{"", "tenants=checkout&after=abc", "tenants=checkout&after=-1"} {
		resp, err := http.Get(srv.URL + "/v1/changes?" + query)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET /v1/changes?%s: status %d, want 400", query, resp.StatusCode)
		}
	}
}
