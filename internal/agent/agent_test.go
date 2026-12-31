package agent

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

var ctx = context.Background()

// put writes a config version straight to Postgres, as the server would.
func put(t *testing.T, s *store.Store, tenant, key, value string) store.Version {
	t.Helper()
	v, err := s.Put(ctx, tenant, key, json.RawMessage(`{"type":"number"}`), json.RawMessage(value), "test")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func openFile(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flagpole.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

// openReader opens the file the way a client would: its own read-only
// connection, knowing nothing but the path.
func openReader(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// value returns a config's value, or "" when it is not in the file.
func value(t *testing.T, db *sql.DB, tenant, key string) string {
	t.Helper()
	var v string
	err := db.QueryRow(`SELECT value FROM configs WHERE tenant = ? AND key = ?`, tenant, key).Scan(&v)
	if err != nil && err != sql.ErrNoRows {
		t.Fatalf("reading the file: %v", err)
	}
	return v
}

func TestOpenUsesWriteAheadLogAndStartsAtCursorZero(t *testing.T) {
	db, _ := openFile(t)

	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v; want wal", mode, err)
	}
	if c, err := Cursor(ctx, db); err != nil || c != 0 {
		t.Fatalf("new file: cursor = %d, %v; want 0", c, err)
	}
}

func TestApplyKeepsLatestVersionAndCursor(t *testing.T) {
	db, path := openFile(t)

	batch := []Version{
		{Seq: 3, Tenant: "checkout", Key: "timeout_ms", Schema: json.RawMessage(`{"type":"number"}`), Value: json.RawMessage(`100`)},
		{Seq: 5, Tenant: "search", Key: "page_size", Schema: json.RawMessage(`{"type":"number"}`), Value: json.RawMessage(`20`)},
		{Seq: 8, Tenant: "checkout", Key: "timeout_ms", Schema: json.RawMessage(`{"type":"number"}`), Value: json.RawMessage(`200`)},
	}
	if err := Apply(ctx, db, batch, 8); err != nil {
		t.Fatal(err)
	}
	if got := value(t, db, "checkout", "timeout_ms"); got != "200" {
		t.Fatalf("timeout_ms = %q, want the later version 200", got)
	}
	if got := value(t, db, "search", "page_size"); got != "20" {
		t.Fatalf("page_size = %q, want 20", got)
	}

	// Applying an old batch again must not bring an old value back.
	if err := Apply(ctx, db, batch[:1], 8); err != nil {
		t.Fatal(err)
	}
	if got := value(t, db, "checkout", "timeout_ms"); got != "200" {
		t.Fatalf("after re-applying version 3, timeout_ms = %q, want 200", got)
	}

	// The cursor is in the file, so it survives a restart of the agent.
	db.Close()
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if c, err := Cursor(ctx, again); err != nil || c != 8 {
		t.Fatalf("after reopening: cursor = %d, %v; want 8", c, err)
	}
}

func TestFetchReturnsVersionsAfterCursor(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(api.Handler(s, fleet.New(), 0))
	defer srv.Close()

	put(t, s, "checkout", "timeout_ms", "100")
	put(t, s, "search", "page_size", "20")
	last := put(t, s, "checkout", "timeout_ms", "200")

	versions, cursor, err := Fetch(ctx, srv.URL, "", []string{"checkout"}, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || cursor != last.Seq {
		t.Fatalf("got %d versions and cursor %d, want 2 and %d", len(versions), cursor, last.Seq)
	}
	if v := versions[1]; v.Seq != last.Seq || v.Tenant != "checkout" || v.Key != "timeout_ms" ||
		string(v.Value) != "200" || len(v.Schema) == 0 {
		t.Fatalf("unexpected last version: %+v", v)
	}

	if both, _, err := Fetch(ctx, srv.URL, "", []string{"checkout", "search"}, 0, ""); err != nil || len(both) != 3 {
		t.Fatalf("two tenants: %d versions, %v; want 3", len(both), err)
	}

	none, same, err := Fetch(ctx, srv.URL, "", []string{"checkout"}, cursor, "")
	if err != nil || len(none) != 0 || same != cursor {
		t.Fatalf("at the latest cursor: %d versions, cursor %d, %v; want 0, %d, nil", len(none), same, err, cursor)
	}
}

func TestFetchReportsFailure(t *testing.T) {
	srv := httptest.NewServer(api.Handler(storetest.Open(t), fleet.New(), 0))

	// The server refuses a request without tenants.
	if _, _, err := Fetch(ctx, srv.URL, "", nil, 0, ""); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("bad request: err = %v, want one naming status 400", err)
	}

	srv.Close()
	if _, cursor, err := Fetch(ctx, srv.URL, "", []string{"checkout"}, 7, ""); err == nil || cursor != 7 {
		t.Fatalf("server stopped: cursor %d, err %v; want the cursor that was sent and an error", cursor, err)
	}
}

func TestReadyzOnlyAfterFirstSync(t *testing.T) {
	db, _ := openFile(t)
	a := &Agent{DB: db}
	get := func() int {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
		return rec.Code
	}
	if code := get(); code != http.StatusServiceUnavailable {
		t.Fatalf("before the first sync: status %d, want 503", code)
	}
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/status", nil))
	if want := `{"ready":false,"streaming":false,"cursor":0,"last_sync":null,"last_error":"","exposures_dropped":0}`; strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("status before the first sync = %s, want %s", rec.Body, want)
	}

	a.ready.Store(true)
	if code := get(); code != http.StatusOK {
		t.Fatalf("after the first sync: status %d, want 200", code)
	}
}

// One batch in TestSecondProcessReadsWhileAgentWrites: every version in it and
// the cursor are written together, so the cursor always equals the highest seq.
const batchSize = 3

func TestSecondProcessReadsWhileAgentWrites(t *testing.T) {
	db, path := openFile(t)
	const batches = 200

	// The reader is this test binary started again as its own process,
	// running only TestReaderProcess.
	reader := exec.Command(os.Args[0], "-test.run=^TestReaderProcess$")
	reader.Env = append(os.Environ(), "AGENT_TEST_FILE="+path, "AGENT_TEST_UNTIL="+strconv.Itoa(batches*batchSize))
	out, err := reader.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Start(); err != nil {
		t.Fatal(err)
	}
	defer reader.Process.Kill() // no effect once it has exited

	// Start writing only once the reader is reading.
	lines := bufio.NewReader(out)
	if line, err := lines.ReadString('\n'); err != nil || line != "reading\n" {
		rest, _ := io.ReadAll(lines)
		t.Fatalf("reader process did not start: %q %v\n%s", line, err, rest)
	}

	seq := int64(0)
	for range batches {
		var batch []Version
		for k := range batchSize {
			seq++
			batch = append(batch, Version{Seq: seq, Tenant: "checkout", Key: fmt.Sprint("key", k),
				Schema: json.RawMessage(`{"type":"number"}`), Value: json.RawMessage(strconv.FormatInt(seq, 10))})
		}
		if err := Apply(ctx, db, batch, seq); err != nil {
			t.Fatalf("writing while another process reads: %v", err)
		}
	}

	rest, _ := io.ReadAll(lines)
	if err := reader.Wait(); err != nil {
		t.Fatalf("reader process failed: %v\n%s", err, rest)
	}
}

// TestReaderProcess is the second process of the test above and does nothing
// in a normal run. It reads the file in a loop until the cursor reaches
// AGENT_TEST_UNTIL, and fails if a read errors or shows half a batch.
func TestReaderProcess(t *testing.T) {
	path := os.Getenv("AGENT_TEST_FILE")
	if path == "" {
		return
	}
	until, _ := strconv.ParseInt(os.Getenv("AGENT_TEST_UNTIL"), 10, 64)
	db := openReader(t, path)

	announced := false
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		// A transaction, so both reads see the file at the same moment.
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		var cursor, highest, count int64
		if err := tx.QueryRow(`SELECT cursor FROM sync_state`).Scan(&cursor); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRow(`SELECT coalesce(max(seq), 0), count(*) FROM configs`).Scan(&highest, &count); err != nil {
			t.Fatal(err)
		}
		tx.Rollback()

		if cursor != highest || (cursor > 0 && count != batchSize) {
			t.Fatalf("saw half a batch: cursor %d, highest seq %d, %d configs", cursor, highest, count)
		}
		if !announced {
			fmt.Println("reading")
			announced = true
		}
		if cursor == until {
			return
		}
	}
	t.Fatalf("cursor never reached %d", until)
}
