package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

func TestExposuresCountsUnitsPerVariant(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(Handler(s, fleet.New(), 0))
	defer srv.Close()

	get := func() string {
		t.Helper()
		resp, err := http.Get(srv.URL + "/v1/exposures")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v1/exposures: status %d: %s", resp.StatusCode, body)
		}
		return strings.TrimSpace(string(body))
	}

	if got, want := get(), `{"exposures":[]}`; got != want {
		t.Fatalf("with no exposures: %s, want %s", got, want)
	}

	now := time.Now()
	err := s.AddExposures(context.Background(), []store.Exposure{
		{Experiment: "demo/button_color", Variant: "green", Unit: "user-1", Time: now},
		{Experiment: "demo/button_color", Variant: "blue", Unit: "user-2", Time: now},
		{Experiment: "demo/button_color", Variant: "green", Unit: "user-3", Time: now},
		{Experiment: "demo/button_color", Variant: "green", Unit: "user-3", Time: now}, // a repeat
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"exposures":[{"experiment":"demo/button_color","variant":"blue","units":1},{"experiment":"demo/button_color","variant":"green","units":2}]}`
	if got := get(); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
