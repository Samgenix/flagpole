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

	got, err := s.Changes(ctx, []string{"checkout"}, 0)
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
}

func TestChangesReturnsOnlyVersionsAfterTheCursor(t *testing.T) {
	s := storetest.Open(t)
	a := put(t, s, "checkout", "a", "1")
	put(t, s, "search", "other_tenant", "1")
	b := put(t, s, "checkout", "b", "2")

	got, err := s.Changes(ctx, []string{"checkout"}, a.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Seq != b.Seq {
		t.Fatalf("got %+v, want only version %d", got, b.Seq)
	}

	// Nothing new after the last version: an empty answer.
	got, err = s.Changes(ctx, []string{"checkout"}, b.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d versions after the newest one, want 0", len(got))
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
		got, err := s.Changes(ctx, []string{"checkout"}, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range got {
			seen = append(seen, v.Seq)
			cursor = v.Seq // the last one seen, as an agent's cursor is
		}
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

// apply writes checkout/timeout_ms through Apply, the path a real change takes.
func apply(t *testing.T, s *store.Store, value string, first store.Stage) store.Version {
	t.Helper()
	applied, _, err := s.Apply(ctx, "checkout", "alice", []string{"alice"},
		map[string]store.Config{"timeout_ms": {Schema: number, Value: json.RawMessage(value)}}, first, nil)
	if err != nil || len(applied) != 1 {
		t.Fatalf("apply %s: %d versions, %v", value, len(applied), err)
	}
	return applied[0]
}

// A snapshot is one file for every pod, so it must not hold a version that
// only some pods should have.
func TestASnapshotLeavesOutAVersionThatIsStillRollingOut(t *testing.T) {
	s := storetest.Open(t)
	old := apply(t, s, "250", store.Stage{})
	rolling := apply(t, s, "300", store.Stage{Percent: 1, Buckets: 100})
	other := put(t, s, "checkout", "retries", "3") // an unrelated config, written later

	snapshot := func() (timeout int64, cursor int64) {
		t.Helper()
		byTenant, cursor, err := s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(byTenant["checkout"]) != 2 {
			t.Fatalf("snapshot holds %d configs of checkout, want 2", len(byTenant["checkout"]))
		}
		for _, v := range byTenant["checkout"] {
			if v.Key == "timeout_ms" {
				timeout = v.Seq
			}
		}
		return timeout, cursor
	}

	// Mid-rollout: the old version, and a cursor just before the new one, so
	// that a pod started from this file asks the feed about it.
	if got, cursor := snapshot(); got != old.Seq || cursor != rolling.Seq-1 {
		t.Fatalf("mid-rollout: snapshot holds version %d with cursor %d, want the old version %d and cursor %d", got, cursor, old.Seq, rolling.Seq-1)
	}

	r, err := s.Rollout(ctx, "checkout", "timeout_ms")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Step(ctx, r, store.Stage{Percent: 100, Buckets: 10000}, store.Done, "alice", "advance"); err != nil {
		t.Fatal(err)
	}
	if got, cursor := snapshot(); got != rolling.Seq || cursor != other.Seq {
		t.Fatalf("after the rollout: snapshot holds version %d with cursor %d, want the new version %d and cursor %d", got, cursor, rolling.Seq, other.Seq)
	}

	// The same step written twice from one reading changes the rollout once.
	if err := s.Step(ctx, r, store.Stage{Percent: 100, Buckets: 10000}, store.Done, "alice", "advance"); err != store.ErrRolloutChanged {
		t.Errorf("a second step from a stale reading: %v, want ErrRolloutChanged", err)
	}
}
