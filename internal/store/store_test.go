package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

var (
	ctx    = context.Background()
	number = json.RawMessage(`{"type":"number"}`)
)

func put(t *testing.T, s *store.Store, tenant, key, value string) store.Version {
	t.Helper()
	v, err := s.Put(ctx, tenant, key, number, json.RawMessage(value), "test")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPutTwiceMakesTwoVersions(t *testing.T) {
	s := storetest.Open(t)
	first := put(t, s, "checkout", "timeout_ms", "100")
	second := put(t, s, "checkout", "timeout_ms", "200")

	got, cursor, err := s.Changes(ctx, []string{"checkout"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d versions, want 2", len(got))
	}
	if got[0].Seq != first.Seq || got[1].Seq != second.Seq || first.Seq >= second.Seq {
		t.Fatalf("versions out of order: %d, %d", got[0].Seq, got[1].Seq)
	}
	if string(got[0].Value) != "100" || string(got[1].Value) != "200" {
		t.Fatalf("the first version was changed: %s, %s", got[0].Value, got[1].Value)
	}
	if cursor != second.Seq {
		t.Fatalf("cursor = %d, want %d", cursor, second.Seq)
	}
}

func TestChangesReturnsOnlyVersionsAfterTheCursor(t *testing.T) {
	s := storetest.Open(t)
	a := put(t, s, "checkout", "a", "1")
	put(t, s, "search", "other_tenant", "1")
	b := put(t, s, "checkout", "b", "2")

	got, cursor, err := s.Changes(ctx, []string{"checkout"}, a.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Seq != b.Seq {
		t.Fatalf("got %+v, want only version %d", got, b.Seq)
	}

	// Nothing new: an empty answer, and the cursor stays where it was.
	got, again, err := s.Changes(ctx, []string{"checkout"}, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || again != cursor {
		t.Fatalf("got %d versions and cursor %d, want 0 and %d", len(got), again, cursor)
	}
}

// Two writers commit at the same time while a reader follows the feed with a
// cursor, the way an agent does. The reader must see every version exactly
// once, in order.
func TestConcurrentWritersNothingMissedNothingRepeated(t *testing.T) {
	s := storetest.Open(t)
	const writers, perWriter = 2, 300

	var mu sync.Mutex
	written := map[int64]bool{}

	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range perWriter {
				v, err := s.Put(ctx, "checkout", fmt.Sprintf("key_%d", w), number, json.RawMessage(fmt.Sprint(i)), "test")
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				written[v.Seq] = true
				mu.Unlock()
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	var seen []int64
	var cursor int64
	poll := func() {
		got, next, err := s.Changes(ctx, []string{"checkout"}, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range got {
			seen = append(seen, v.Seq)
		}
		cursor = next
	}
	for polling := true; polling; {
		select {
		case <-done:
			polling = false
		default:
		}
		poll() // runs once more after the writers finish
	}

	for i := 1; i < len(seen); i++ {
		if seen[i] <= seen[i-1] {
			t.Fatalf("version %d arrived after %d: repeated or out of order", seen[i], seen[i-1])
		}
	}
	if len(seen) != len(written) {
		t.Fatalf("reader saw %d versions, writers committed %d: some were missed", len(seen), len(written))
	}
}
