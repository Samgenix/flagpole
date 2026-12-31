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
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// The whole path: Postgres -> server -> agent -> SQLite file -> client -> demo.
func TestGreetingChangesWithoutARestart(t *testing.T) {
	s := storetest.Open(t)
	server := httptest.NewServer(api.Handler(s, 0))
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

	greeting := func() string {
		resp, err := http.Get(demo.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}

	if got := greeting(); got != "hello\n" {
		t.Fatalf("with no config: %q, want the default hello", got)
	}

	_, err = s.Put(ctx, tenant, key, json.RawMessage(`{"type":"string"}`), json.RawMessage(`"good morning"`), "test")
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
}
