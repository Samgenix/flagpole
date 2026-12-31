package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/client"
	"github.com/Samgenix/flagpole/internal/agent"
	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// The whole path: Postgres -> server -> agent -> SQLite file -> client -> demo.
func TestGreetingFlagAndExperimentChangeWithoutARestart(t *testing.T) {
	s := storetest.Open(t)
	server := httptest.NewServer(api.Handler(s, fleet.New(), 0))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "flagpole.db")
	db, err := agent.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &agent.Agent{Server: server.URL, Tenants: []string{tenant}, DB: db, Interval: 50 * time.Millisecond}
	go a.Run(ctx)

	c, err := client.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	demo := httptest.NewServer(handler(c))
	defer demo.Close()

	get := func(path string) string {
		resp, err := http.Get(demo.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	greeting := func() string { return get("/") }

	if got := greeting(); got != "hello\n" {
		t.Fatalf("with no config: %q, want the default hello", got)
	}

	_, err = s.Put(ctx, tenant, greetingKey, json.RawMessage(`{"type":"string"}`), json.RawMessage(`"good morning"`), "test")
	if err != nil {
		t.Fatal(err)
	}
	// One agent poll plus one client refresh, with room to spare.
	for deadline := time.Now().Add(5 * time.Second); greeting() != "good morning\n"; {
		if time.Now().After(deadline) {
			t.Fatalf("5s after the change the demo still answers %q", greeting())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A flag at 0% with one rule: off for everyone except users in NG.
	if got := get("/flag?user=ada"); got != "off\n" {
		t.Fatalf("with no flag config: %q, want the default off", got)
	}
	_, err = s.Put(ctx, tenant, flagKey, json.RawMessage(`{"type":"flag"}`),
		json.RawMessage(`{"rollout":0,"rules":[{"attribute":"country","in":["NG"],"on":true}]}`), "test")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); get("/flag?user=ada&country=NG") != "on\n"; {
		if time.Now().After(deadline) {
			t.Fatal("5s after the flag was written the demo still answers off for a user in NG")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := get("/flag?user=ada&country=US"); got != "off\n" {
		t.Errorf("a user in US at 0%%: %q, want off", got)
	}

	// An experiment where one variant has all the weight.
	if got := get("/variant?user=ada"); got != "none\n" {
		t.Fatalf("with no experiment config: %q, want none", got)
	}
	_, err = s.Put(ctx, tenant, experimentKey, json.RawMessage(`{"type":"experiment"}`),
		json.RawMessage(`{"variants":[{"name":"blue","weight":0},{"name":"green","weight":100}]}`), "test")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); get("/variant?user=ada") != "green\n"; {
		if time.Now().After(deadline) {
			t.Fatalf("5s after the experiment was written the demo answers %q, want green", get("/variant?user=ada"))
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A config that is valid and still breaks the service: an empty greeting.
	// The demo says so on /healthz, which is what the pod's agent probes.
	health := func() int {
		resp, err := http.Get(demo.URL + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := health(); got != http.StatusOK {
		t.Fatalf("/healthz with a greeting: status %d, want 200", got)
	}
	if _, err = s.Put(ctx, tenant, greetingKey, json.RawMessage(`{"type":"string"}`), json.RawMessage(`""`), "test"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); health() != http.StatusServiceUnavailable; {
		if time.Now().After(deadline) {
			t.Fatalf("5s after the greeting was emptied /healthz still answers %d, want 503", health())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
