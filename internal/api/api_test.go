package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Samgenix/flagpole/internal/store/storetest"
)

func put(t *testing.T, base, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("PUT", base+path, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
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

func TestPutThenChanges(t *testing.T) {
	srv := httptest.NewServer(Handler(storetest.Open(t)))
	defer srv.Close()

	for _, value := range []string{"100", "200"} {
		body := `{"schema":{"type":"number"},"value":` + value + `,"author":"test"}`
		if code, msg := put(t, srv.URL, "/v1/configs/checkout/timeout_ms", body); code != http.StatusCreated {
			t.Fatalf("PUT: status %d: %s", code, msg)
		}
	}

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

func TestPutRejectsAValueThatFailsItsSchema(t *testing.T) {
	srv := httptest.NewServer(Handler(storetest.Open(t)))
	defer srv.Close()

	body := `{"schema":{"type":"json","fields":{"retries":"number","region":"string"}},
	          "value":{"retries":"three","region":"eu"},"author":"test"}`
	code, msg := put(t, srv.URL, "/v1/configs/checkout/http_client", body)
	if code != http.StatusBadRequest || !strings.Contains(msg, "retries") {
		t.Fatalf("got status %d %q, want 400 naming the field retries", code, msg)
	}
	if got := changes(t, srv.URL, "tenants=checkout"); len(got.Versions) != 0 {
		t.Fatalf("a rejected value was stored: %+v", got.Versions)
	}
}

func TestBadRequests(t *testing.T) {
	srv := httptest.NewServer(Handler(storetest.Open(t)))
	defer srv.Close()

	if code, _ := put(t, srv.URL, "/v1/configs/checkout/x", `{"schema":{"type":"number"},"value":1}`); code != http.StatusBadRequest {
		t.Errorf("missing author: status %d, want 400", code)
	}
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
