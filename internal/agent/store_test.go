package agent

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/v2"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// Tests that every Store must pass. SQLite-only behaviour (write-ahead log,
// a second process reading) is in agent_test.go.

var stores = []struct {
	name string
	open func(path string) (Store, error)
}{
	{"sqlite", func(path string) (Store, error) { return Open(path) }},
	{"pebble", func(path string) (Store, error) { return OpenPebble(path) }},
}

func TestStoreKeepsLatestVersionAndCursor(t *testing.T) {
	for _, st := range stores {
		t.Run(st.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "flagpole.db")
			db, err := st.open(path)
			if err != nil {
				t.Fatal(err)
			}
			value := func(tenant, key string) string {
				t.Helper()
				v, err := db.Value(ctx, tenant, key)
				if err != nil {
					t.Fatalf("reading %s/%s: %v", tenant, key, err)
				}
				return string(v)
			}

			if c, err := db.Cursor(ctx); err != nil || c != 0 {
				t.Fatalf("new store: cursor = %d, %v; want 0", c, err)
			}
			if got := value("checkout", "timeout_ms"); got != "" {
				t.Fatalf("new store: timeout_ms = %q, want nothing", got)
			}

			batch := []Version{
				{Seq: 3, Tenant: "checkout", Key: "timeout_ms", Schema: json.RawMessage(`{"type":"number"}`), Value: json.RawMessage(`100`)},
				{Seq: 5, Tenant: "search", Key: "page_size", Schema: json.RawMessage(`{"type":"number"}`), Value: json.RawMessage(`20`)},
				{Seq: 8, Tenant: "checkout", Key: "timeout_ms", Schema: json.RawMessage(`{"type":"number"}`), Value: json.RawMessage(`200`)},
			}
			if err := db.Apply(ctx, batch, 8); err != nil {
				t.Fatal(err)
			}
			if got := value("checkout", "timeout_ms"); got != "200" {
				t.Fatalf("timeout_ms = %q, want the later version 200", got)
			}
			if got := value("search", "page_size"); got != "20" {
				t.Fatalf("page_size = %q, want 20", got)
			}
			// A key that only shares a prefix with a stored one is not stored.
			if got := value("checkout", "timeout"); got != "" {
				t.Fatalf("timeout = %q, want nothing", got)
			}

			// Applying an old batch again must not bring an old value back.
			if err := db.Apply(ctx, batch[:1], 8); err != nil {
				t.Fatal(err)
			}
			if got := value("checkout", "timeout_ms"); got != "200" {
				t.Fatalf("after re-applying version 3, timeout_ms = %q, want 200", got)
			}

			// An empty batch moves only the cursor, as a poll with no changes can.
			if err := db.Apply(ctx, nil, 9); err != nil {
				t.Fatal(err)
			}

			// Cursor and values are on disk, so they survive a restart of the agent.
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if db, err = st.open(path); err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if c, err := db.Cursor(ctx); err != nil || c != 9 {
				t.Fatalf("after reopening: cursor = %d, %v; want 9", c, err)
			}
			if got := value("checkout", "timeout_ms"); got != "200" {
				t.Fatalf("after reopening: timeout_ms = %q, want 200", got)
			}
		})
	}
}

// The poll loop itself, against a real server, writing to each store.
func TestRunSyncsIntoEitherStore(t *testing.T) {
	for _, st := range stores {
		t.Run(st.name, func(t *testing.T) {
			s := storetest.Open(t)
			srv := httptest.NewServer(api.Handler(s, fleet.New(), 0))
			// A cleanup, not a defer: Close waits for the agent's stream to
			// end, and the agent is stopped by a cleanup registered later.
			t.Cleanup(srv.Close)
			put(t, s, "checkout", "timeout_ms", "100")

			path := filepath.Join(t.TempDir(), "flagpole.db")
			db, err := st.open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			r := run(t, &Agent{Server: srv.URL, Pod: "test-pod", Tenants: []string{"checkout"}, DB: db, Interval: testInterval}, path)

			holds := func(want string) func() bool {
				return func() bool {
					v, err := db.Value(ctx, "checkout", "timeout_ms")
					return err == nil && string(v) == want
				}
			}
			r.eventually(t, 2*time.Second, "the first sync stores the config", holds("100"))
			last := put(t, s, "checkout", "timeout_ms", "200")
			r.eventually(t, 2*testInterval, "a change arrives within one poll", holds("200"))
			if st := r.status(t); !st.Ready || st.Cursor != last.Seq {
				t.Fatalf("status = %+v, want ready at cursor %d", st, last.Seq)
			}
		})
	}
}

// The reason Pebble cannot replace SQLite here: while the agent has the
// store open, no other process can open it, not even to read. A client
// library in the service container is exactly such a process.
func TestASecondProcessCannotOpenPebbleWhileTheAgentHasIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "flagpole.db")
	db, err := OpenPebble(dir)
	if err != nil {
		t.Fatal(err)
	}
	v := Version{Seq: 1, Tenant: "checkout", Key: "timeout_ms", Schema: json.RawMessage(`{}`), Value: json.RawMessage(`100`)}
	if err := db.Apply(ctx, []Version{v}, 1); err != nil {
		t.Fatal(err)
	}

	// The reader is this test binary started again, running only TestPebbleReaderProcess.
	read := func() string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPebbleReaderProcess$")
		cmd.Env = append(os.Environ(), "AGENT_TEST_PEBBLE="+dir)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if out := read(); !strings.Contains(out, "open refused") {
		t.Fatalf("a second process read a Pebble store the agent has open; if that now works, the clients could use it:\n%s", out)
	}
	// Only after the agent lets go can another process read what it wrote.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if out := read(); !strings.Contains(out, "read 100") {
		t.Fatalf("a second process could not read the closed store:\n%s", out)
	}
}

// TestPebbleReaderProcess is the second process of the test above and does
// nothing in a normal run. It opens the store read-only, the most a reader
// can ask for, and prints what happened.
func TestPebbleReaderProcess(t *testing.T) {
	dir := os.Getenv("AGENT_TEST_PEBBLE")
	if dir == "" {
		return
	}
	db, err := pebble.Open(dir, &pebble.Options{ReadOnly: true})
	if err != nil {
		println("open refused:", err.Error())
		return
	}
	defer db.Close()
	v, err := (&Pebble{db}).Value(ctx, "checkout", "timeout_ms")
	println("read", string(v), err)
}
