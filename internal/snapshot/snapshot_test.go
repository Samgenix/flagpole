package snapshot_test

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/Samgenix/flagpole/internal/snapshot"
	"github.com/Samgenix/flagpole/internal/snapshot/snapshottest"
	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

var ctx = context.Background()

func put(t *testing.T, s *store.Store, tenant, key, value string) store.Version {
	t.Helper()
	v, err := s.Put(ctx, tenant, key, json.RawMessage(`{"type":"number"}`), json.RawMessage(value), "test")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// read fetches a tenant's snapshot the way an agent does: a plain HTTP GET
// with no credentials. It returns the status when that is not 200.
func read(t *testing.T, base, tenant string) (snapshot.Snapshot, int) {
	t.Helper()
	resp, err := http.Get(base + "/" + tenant + ".json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var snap snapshot.Snapshot
	if resp.StatusCode != http.StatusOK {
		return snap, resp.StatusCode
	}
	unzipped, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatalf("snapshot of %s is not gzip: %v", tenant, err)
	}
	if err := json.NewDecoder(unzipped).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	return snap, http.StatusOK
}

func TestWriteAllStoresOneSnapshotPerTenant(t *testing.T) {
	s := storetest.Open(t)
	w, base := snapshottest.Writer(t, s)

	put(t, s, "checkout", "timeout_ms", "100")
	put(t, s, "checkout", "timeout_ms", "200") // only this one belongs in the snapshot
	put(t, s, "checkout", "retries", "3")
	last := put(t, s, "search", "page_size", "20")

	if n, err := w.WriteAll(ctx); err != nil || n != 2 {
		t.Fatalf("WriteAll = %d, %v; want 2 tenants written", n, err)
	}

	checkout, _ := read(t, base, "checkout")
	if checkout.Tenant != "checkout" || len(checkout.Versions) != 2 {
		t.Fatalf("checkout snapshot: %+v; want the latest version of its two configs", checkout)
	}
	for _, v := range checkout.Versions {
		if v.Tenant != "checkout" || (v.Key == "timeout_ms" && string(v.Value) != "200") {
			t.Errorf("checkout snapshot holds %+v", v)
		}
	}
	// The cursor is the newest version of any tenant at the moment of the
	// snapshot: an agent that loads it asks the feed for what came after.
	search, _ := read(t, base, "search")
	if checkout.Cursor != last.Seq || search.Cursor != last.Seq {
		t.Errorf("cursors %d and %d, want %d for both", checkout.Cursor, search.Cursor, last.Seq)
	}
	if _, status := read(t, base, "no-such-tenant"); status == http.StatusOK {
		t.Error("a tenant with no configs has a snapshot")
	}

	// The next run replaces the file.
	newer := put(t, s, "checkout", "timeout_ms", "300")
	if _, err := w.WriteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if again, _ := read(t, base, "checkout"); again.Cursor != newer.Seq || len(again.Versions) != 2 {
		t.Errorf("after a second run: %+v; want cursor %d and still two configs", again, newer.Seq)
	}
}

func TestRunKeepsWritingOnASchedule(t *testing.T) {
	s := storetest.Open(t)
	w, base := snapshottest.Writer(t, s)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx, 100*time.Millisecond); close(done) }()
	defer func() { cancel(); <-done }()

	v := put(t, s, "checkout", "timeout_ms", "100") // written after Run started
	deadline := time.Now().Add(5 * time.Second)
	for {
		if snap, status := read(t, base, "checkout"); status == http.StatusOK && snap.Cursor == v.Seq {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a version written after Run started is not in a snapshot 5s later")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestWriteAllReportsAnUnreachableStore(t *testing.T) {
	s := storetest.Open(t)
	put(t, s, "checkout", "timeout_ms", "100")
	// Nothing listens on port 1.
	client, err := minio.New("127.0.0.1:1", &minio.Options{Creds: credentials.NewStaticV4("x", "x", "")})
	if err != nil {
		t.Fatal(err)
	}
	w := &snapshot.Writer{Store: s, Client: client, Bucket: "unreachable"}
	if _, err := w.WriteAll(ctx); err == nil {
		t.Error("WriteAll succeeded with no object store to write to")
	}
}
