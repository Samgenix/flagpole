// Package storetest gives tests a store on the real Postgres, isolated from dev data.
package storetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Samgenix/flagpole/internal/store"
)

// Open returns a store whose tables live in a fresh Postgres schema (a
// namespace inside the database). The schema is dropped when the test ends.
func Open(t testing.TB) *store.Store {
	t.Helper()
	s, _ := OpenURL(t)
	return s
}

// OpenURL is Open, and also returns the address of that schema, for a test
// that wants to look at the tables with its own SQL.
func OpenURL(t testing.TB) (*store.Store, string) {
	t.Helper()
	ctx := context.Background()
	schema := fmt.Sprintf("test_%d", time.Now().UnixNano())

	admin, err := pgx.Connect(ctx, store.URL())
	if err != nil {
		t.Fatalf("connect to Postgres (is `make up` running?): %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}

	url := store.URL() + "?search_path=" + schema
	s, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		admin.Close(ctx)
	})
	return s, url
}
