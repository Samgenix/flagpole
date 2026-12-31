package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// Tests for push delivery: an agent started with Stream.
//
// `make test` also runs every other test of this package a second time with
// FLAGPOLE_TEST_STREAM set, which turns the stream on for each agent they
// start. With their short poll intervals those runs show that nothing breaks
// in push mode; the tests below, with an hour between polls, show that the
// stream itself delivers.
var streamByDefault = os.Getenv("FLAGPOLE_TEST_STREAM") != ""

func TestWithTheStreamAChangeArrivesWithoutWaitingForAPoll(t *testing.T) {
	s := storetest.Open(t)
	// A one-minute feed cache: the first sync caches an empty answer, and a
	// woken agent must not be given it.
	srv := httptest.NewServer(api.Handler(s, fleet.New(), time.Minute))
	t.Cleanup(srv.Close)

	db, path := openFile(t)
	// With an hour between polls, only the stream can deliver these.
	r := run(t, &Agent{Server: srv.URL, Pod: "test-pod", Tenants: []string{"checkout"}, DB: db, Interval: time.Hour, Stream: true}, path)
	file := openReader(t, path)
	r.eventually(t, 5*time.Second, "ready, with the stream open", func() bool { return r.isReady() && r.status(t).Streaming })

	put(t, s, "checkout", "timeout_ms", "100")
	r.eventually(t, 2*time.Second, "first version in the file", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "100"
	})
	v := put(t, s, "checkout", "timeout_ms", "200")
	r.eventually(t, 2*time.Second, "second version in the file", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "200"
	})
	// The server hears of the new cursor at once too, as it does in pull mode.
	want := fmt.Sprintf(`"pod":"test-pod","tenants":["checkout"],"cursor":%d,`, v.Seq)
	r.eventually(t, 2*time.Second, "the fleet report shows this pod at the new cursor", func() bool {
		resp, err := http.Get(srv.URL + "/v1/fleet")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(body), want)
	})
}

func TestWhenTheStreamBreaksTheAgentPollsAndTriesTheStreamAgain(t *testing.T) {
	s := storetest.Open(t)
	feed := api.Handler(s, fleet.New(), 0)
	// The real server, with a switch on its stream: while it is off a new
	// stream is refused, and cut ends the one that is open.
	var on atomic.Bool
	var cut atomic.Pointer[context.CancelFunc]
	on.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/stream" {
			if !on.Load() {
				http.Error(w, "no stream today", http.StatusServiceUnavailable)
				return
			}
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			cut.Store(&cancel)
			r = r.WithContext(ctx)
		}
		feed.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	db, path := openFile(t)
	r := run(t, &Agent{Server: srv.URL, Pod: "test-pod", Tenants: []string{"checkout"}, DB: db, Interval: testInterval, Stream: true}, path)
	file := openReader(t, path)
	r.eventually(t, 5*time.Second, "the stream open", func() bool { return r.status(t).Streaming })

	on.Store(false)
	(*cut.Load())()
	r.eventually(t, 2*time.Second, "the agent notices that the stream ended", func() bool { return !r.status(t).Streaming })

	// Without the stream the change still arrives, by the poll.
	put(t, s, "checkout", "timeout_ms", "100")
	r.eventually(t, 2*testInterval, "the version in the file, by polling", func() bool {
		return value(t, file, "checkout", "timeout_ms") == "100"
	})
	if !r.isReady() || r.status(t).Streaming {
		t.Fatalf("status with the stream refused = %+v; want ready and not streaming", r.status(t))
	}

	// The agent keeps trying; once the server offers the stream again it is used.
	on.Store(true)
	r.eventually(t, 5*time.Second, "the stream open again", func() bool { return r.status(t).Streaming })
}

// A connection can die without either end being told (a node that vanishes).
// The server repeats its line while nothing changes, so an agent that hears
// nothing for long enough ends the stream and opens a new one.
func TestAStreamThatGoesSilentIsOpenedAgain(t *testing.T) {
	var opened atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/stream" {
			io.WriteString(w, `{"versions":[],"cursor":0}`)
			return
		}
		opened.Add(1)
		io.WriteString(w, "{\"change\":1}\n") // one line, then nothing, with the connection left open
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	db, path := openFile(t)
	r := run(t, &Agent{Server: srv.URL, Tenants: []string{"checkout"}, DB: db, Interval: testInterval, Stream: true, silence: 100 * time.Millisecond}, path)
	r.eventually(t, 5*time.Second, "a second stream after the first went silent", func() bool { return opened.Load() >= 2 })
}
