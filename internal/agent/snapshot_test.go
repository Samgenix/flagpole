package agent

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/snapshot/snapshottest"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// Tests for starting from a snapshot. They use the real MinIO from `make up`.

// An address nothing listens on: a server, or an object store, that is down.
const down = "http://127.0.0.1:1"

func TestANewAgentStartsFromTheSnapshotWhileTheServerIsDown(t *testing.T) {
	s := storetest.Open(t)
	w, snapshots := snapshottest.Writer(t, s)
	put(t, s, "checkout", "timeout_ms", "100")
	put(t, s, "search", "page_size", "20")
	if _, err := w.WriteAll(ctx); err != nil {
		t.Fatal(err)
	}

	db, path := openFile(t)
	r := run(t, &Agent{Server: down, Snapshots: snapshots, Tenants: []string{"checkout", "search"}, DB: db, Interval: testInterval}, path)
	r.eventually(t, 5*time.Second, "ready from the snapshot alone", r.isReady)

	file := openReader(t, path)
	if a, b := value(t, file, "checkout", "timeout_ms"), value(t, file, "search", "page_size"); a != "100" || b != "20" {
		t.Fatalf("file has timeout_ms=%q page_size=%q, want the snapshot's 100 and 20", a, b)
	}
	// It is ready, and honest about not having reached the server.
	r.eventually(t, 5*time.Second, "the failed sync shows in /status", func() bool { return r.status(t).LastError != "" })
	if st := r.status(t); !st.Ready || st.LastSync != nil {
		t.Errorf("status = %+v; want ready with no successful sync", st)
	}
}

func TestAfterTheSnapshotTheAgentAsksOnlyForWhatCameAfter(t *testing.T) {
	s := storetest.Open(t)
	w, snapshots := snapshottest.Writer(t, s)
	put(t, s, "checkout", "timeout_ms", "100")
	inSnapshot := put(t, s, "checkout", "retries", "3")
	if _, err := w.WriteAll(ctx); err != nil {
		t.Fatal(err)
	}
	put(t, s, "checkout", "timeout_ms", "200") // after the snapshot: only the feed has it

	// The real feed, with a note of the cursor each poll asked from.
	var mu sync.Mutex
	var asked []int64
	feed := api.Handler(s, fleet.New(), 0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/changes" { // not the stream, which an agent in push mode opens too
			after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
			mu.Lock()
			asked = append(asked, after)
			mu.Unlock()
		}
		feed.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close) // after the agent has stopped: Close waits for an open stream

	db, path := openFile(t)
	r := run(t, &Agent{Server: srv.URL, Snapshots: snapshots, Tenants: []string{"checkout"}, DB: db, Interval: testInterval}, path)
	file := openReader(t, path)
	r.eventually(t, 5*time.Second, "the newer version from the feed", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "200"
	})
	if got := value(t, file, "checkout", "retries"); got != "3" {
		t.Errorf("retries = %q, want 3 from the snapshot", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked[0] != inSnapshot.Seq {
		t.Errorf("the first poll asked for versions after %d, want %d (the snapshot's cursor), not everything", asked[0], inSnapshot.Seq)
	}
}

func TestARestartedAgentServesItsFileWithEverythingDown(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(api.Handler(s, fleet.New(), 0))
	put(t, s, "checkout", "timeout_ms", "100")

	// A first agent fills the file, then stops, as when its container is killed.
	first := startAgent(t, srv.URL, testInterval)
	file := openReader(t, first.path)
	first.eventually(t, 5*time.Second, "the file is filled", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "100"
	})
	first.cancel()
	<-first.done
	srv.Close()

	// A second agent on the same file, with the server and the object store both down.
	second := run(t, &Agent{Server: down, Snapshots: down + "/flagpole", Tenants: []string{"checkout"}, DB: first.DB, Interval: testInterval}, first.path)
	second.eventually(t, 2*time.Second, "ready from the existing file", second.isReady)
	if got := value(t, file, "checkout", "timeout_ms"); got != "100" {
		t.Errorf("timeout_ms = %q, want the existing 100", got)
	}
}

func TestWithNoSnapshotAndNoServerTheAgentIsNotReady(t *testing.T) {
	s := storetest.Open(t)
	_, emptyBucket := snapshottest.Writer(t, s) // nothing was ever written to it
	for name, snapshots := range map[string]string{"no snapshot location": "", "an empty bucket": emptyBucket, "the object store is down": down + "/flagpole"} {
		db, path := openFile(t)
		r := run(t, &Agent{Server: down, Snapshots: snapshots, Tenants: []string{"checkout"}, DB: db, Interval: testInterval}, path)
		time.Sleep(3 * testInterval)
		if r.isReady() {
			t.Errorf("%s: the agent is ready with an empty file", name)
		}
	}
}

// One of two tenants has no snapshot: the agent must not load half and call
// itself ready, and must not skip that tenant's older versions afterwards.
func TestAMissingSnapshotMeansAFullFetch(t *testing.T) {
	s := storetest.Open(t)
	w, snapshots := snapshottest.Writer(t, s)
	put(t, s, "search", "page_size", "20")
	put(t, s, "checkout", "timeout_ms", "100")
	if _, err := w.WriteAll(ctx); err != nil {
		t.Fatal(err)
	}
	// As if the upload of one tenant's file had failed.
	if err := w.Client.RemoveObject(ctx, w.Bucket, "search.json.gz", minio.RemoveObjectOptions{}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.Handler(s, fleet.New(), 0))
	t.Cleanup(srv.Close) // after the agent has stopped: Close waits for an open stream

	db, path := openFile(t)
	r := run(t, &Agent{Server: srv.URL, Snapshots: snapshots, Tenants: []string{"checkout", "search"}, DB: db, Interval: testInterval}, path)
	file := openReader(t, path)
	r.eventually(t, 5*time.Second, "both tenants in the file", func() bool {
		return value(t, file, "search", "page_size") == "20" && value(t, file, "checkout", "timeout_ms") == "100"
	})
}
