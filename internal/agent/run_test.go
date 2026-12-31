package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// Tests for the poll loop, Agent.Run.

// A short poll interval so the tests are fast. "Within one poll" is checked
// as two intervals, which leaves room for jitter and a slow machine.
const testInterval = 250 * time.Millisecond

type running struct {
	*Agent
	path   string        // the SQLite file
	cancel func()        // stops Run
	done   chan struct{} // closed when Run has returned
	err    error         // what Run returned; read only after done is closed
}

// startAgent runs a new agent with an empty file against the given server.
func startAgent(t *testing.T, server string, interval time.Duration) *running {
	t.Helper()
	db, path := openFile(t)
	return run(t, &Agent{Server: server, Pod: "test-pod", Tenants: []string{"checkout"}, DB: db, Interval: interval}, path)
}

// run runs a.Run in the background until the test ends.
func run(t *testing.T, a *Agent, path string) *running {
	t.Helper()
	a.Stream = a.Stream || streamByDefault
	runCtx, cancel := context.WithCancel(ctx)
	r := &running{Agent: a, path: path, cancel: cancel, done: make(chan struct{})}
	go func() {
		r.err = r.Run(runCtx)
		close(r.done)
	}()
	t.Cleanup(func() { // registered after the file's, so Run stops before the file closes
		cancel()
		select {
		case <-r.done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not return within 5s of its context being cancelled")
		}
	})
	return r
}

func (r *running) isReady() bool {
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	return rec.Code == http.StatusOK
}

func (r *running) status(t *testing.T) Status {
	t.Helper()
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/status", nil))
	var st Status
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET /status: status %d, %v", rec.Code, err)
	}
	return st
}

// eventually waits until ok returns true. It fails if that takes longer than
// within, or if Run returns in the meantime: Run must keep going until its
// context is cancelled.
func (r *running) eventually(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ok() {
		select {
		case <-r.done:
			t.Fatalf("Run returned (%v) while waiting for: %s", r.err, what)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("not within %v: %s", within, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunDeliversAChangeWithinOnePoll(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(api.Handler(s, fleet.New(), 0))
	t.Cleanup(srv.Close) // after the agent has stopped: Close waits for an open stream

	r := startAgent(t, srv.URL, testInterval)
	file := openReader(t, r.path)

	r.eventually(t, 2*testInterval, "ready after the first sync, even with nothing to fetch", r.isReady)

	put(t, s, "checkout", "timeout_ms", "100")
	r.eventually(t, 2*testInterval, "first version in the file", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "100"
	})

	last := put(t, s, "checkout", "timeout_ms", "200")
	r.eventually(t, 2*testInterval, "second version in the file", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "200"
	})
	if c, err := (SQLite{file}).Cursor(ctx); err != nil || c != last.Seq {
		t.Fatalf("stored cursor = %d, %v; want %d", c, err, last.Seq)
	}
}

func TestRunSyncsAtOnceAndStopsWhenCancelled(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(api.Handler(s, fleet.New(), 0))
	t.Cleanup(srv.Close) // after the agent has stopped: Close waits for an open stream
	put(t, s, "checkout", "timeout_ms", "100")

	// With an hour between polls, only a sync at start can deliver this.
	r := startAgent(t, srv.URL, time.Hour)
	file := openReader(t, r.path)
	r.eventually(t, 5*time.Second, "first sync at start, without waiting an interval", func() bool {
		return r.isReady() && value(t, file, "checkout", "timeout_ms") == "100"
	})

	// Run is now in the middle of its hour-long wait.
	r.cancel()
	select {
	case <-r.done:
		if r.err != nil {
			t.Fatalf("Run returned %v after cancel, want nil", r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return within 5s of its context being cancelled")
	}
}

func TestRunSurvivesServerOutageAndRecovers(t *testing.T) {
	s := storetest.Open(t)
	// A real listener, not httptest, so the server can come back on the same address.
	listen := func(addr string) *http.Server {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Addr: ln.Addr().String(), Handler: api.Handler(s, fleet.New(), 0)}
		go srv.Serve(ln)
		return srv
	}
	srv := listen("127.0.0.1:0")

	r := startAgent(t, "http://"+srv.Addr, testInterval)
	file := openReader(t, r.path)

	first := put(t, s, "checkout", "timeout_ms", "100")
	r.eventually(t, 2*testInterval, "first version in the file", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "100"
	})

	// Stop the server. A change made meanwhile cannot arrive.
	srv.Close()
	put(t, s, "checkout", "timeout_ms", "200")
	time.Sleep(3 * testInterval) // several failed polls

	select {
	case <-r.done:
		t.Fatalf("Run returned (%v) while the server was down; it must keep running", r.err)
	default:
	}
	if got := value(t, file, "checkout", "timeout_ms"); got != "100" {
		t.Fatalf("with the server down the file has %q, want the old value 100", got)
	}
	if !r.isReady() {
		t.Fatal("agent stopped being ready while the server was down; it still has its local copy")
	}

	// /status says what happened without anyone reading the logs.
	st := r.status(t)
	if !st.Ready || st.Cursor != first.Seq || st.LastSync == nil || st.LastError == "" {
		t.Fatalf("status during the outage = %+v; want ready, cursor %d, a last sync time and an error", st, first.Seq)
	}
	synced := *st.LastSync

	// The server returns; the agent catches up by itself.
	srv = listen(srv.Addr)
	defer srv.Close()
	r.eventually(t, 2*testInterval, "the missed version in the file after the server returned", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "200"
	})
	r.eventually(t, 2*testInterval, "status cleared after recovery", func() bool {
		st := r.status(t)
		return st.LastError == "" && st.LastSync.After(synced)
	})
}

func TestRunReportsItsNewCursorWithoutWaitingAnInterval(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(api.Handler(s, fleet.New(), 0))
	t.Cleanup(srv.Close) // after the agent has stopped: Close waits for an open stream
	v := put(t, s, "checkout", "timeout_ms", "100")

	// With an hour between polls, the server can only learn that this pod
	// holds v if the agent polls again right after a sync that brought changes.
	r := startAgent(t, srv.URL, time.Hour)
	want := fmt.Sprintf(`"pod":"test-pod","tenants":["checkout"],"cursor":%d,`, v.Seq)
	r.eventually(t, 5*time.Second, "the fleet report shows this pod at the new cursor", func() bool {
		resp, err := http.Get(srv.URL + "/v1/fleet")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(body), want)
	})
}
