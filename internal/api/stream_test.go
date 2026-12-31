package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// openStream connects to /v1/stream and returns a function that gives the
// change number of the next line, failing the test if none comes in 2 seconds.
func openStream(t *testing.T, base string) (next func() int64, closeStream func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/stream: status %d", resp.StatusCode)
	}
	lines := make(chan int64)
	go func() {
		defer resp.Body.Close()
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			var line struct {
				Change *int64 `json:"change"`
			}
			if err := json.Unmarshal(sc.Bytes(), &line); err != nil || line.Change == nil {
				t.Errorf("stream line %q: want {\"change\":N}", sc.Text())
				return
			}
			select {
			case lines <- *line.Change:
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() int64 {
		t.Helper()
		select {
		case n := <-lines:
			return n
		case <-time.After(2 * time.Second):
			t.Fatal("no line on the stream within 2s")
			return 0
		}
	}, cancel
}

func metrics(t *testing.T, base string) string {
	t.Helper()
	resp, err := http.Get(base + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

// The stream says that something changed, not what: one line when it opens,
// and one after every write.
func TestTheStreamSendsALineWhenItOpensAndAfterEveryWrite(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(Handler(s, fleet.New(), 0))
	defer srv.Close()
	next, closeStream := openStream(t, srv.URL)
	defer closeStream() // runs before srv.Close, which waits for open requests

	first := next() // at once, without any write
	if !strings.Contains(metrics(t, srv.URL), "flagpole_streams_open 1\n") {
		t.Errorf("/metrics does not count the open stream:\n%s", metrics(t, srv.URL))
	}
	put(t, s, "checkout", "timeout_ms", "100")
	second := next()
	put(t, s, "checkout", "timeout_ms", "200")
	if third := next(); !(first < second && second < third) {
		t.Errorf("change numbers %d, %d, %d; want each write to raise the number", first, second, third)
	}

	closeStream()
	for deadline := time.Now().Add(2 * time.Second); !strings.Contains(metrics(t, srv.URL), "flagpole_streams_open 0\n"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the closed stream is still counted:\n%s", metrics(t, srv.URL))
		}
	}
}

// With no write, the line is repeated, so both ends can tell an idle stream
// from a dead connection.
func TestAnIdleStreamRepeatsItsLine(t *testing.T) {
	defer func(d time.Duration) { StreamBeat = d }(StreamBeat)
	StreamBeat = 50 * time.Millisecond
	srv := httptest.NewServer(Handler(storetest.Open(t), fleet.New(), 0))
	defer srv.Close()
	next, closeStream := openStream(t, srv.URL)
	defer closeStream()
	if a, b, c := next(), next(), next(); a != b || b != c {
		t.Errorf("lines with no write between them: %d, %d, %d; want the same number", a, b, c)
	}
}

// An agent woken by the stream must not be handed an answer that was cached
// before the write it was woken for. It passes the stream's number on its
// poll, and an answer is only shared between polls that carry the same one.
func TestAPollThatCarriesTheStreamsNumberIsNotAnsweredFromBeforeTheWrite(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(Handler(s, fleet.New(), time.Minute))
	defer srv.Close()
	next, closeStream := openStream(t, srv.URL)
	defer closeStream()
	next()

	// A poll finds nothing; that empty answer is now cached for a minute.
	if got := changes(t, srv.URL, "tenants=checkout&after=0"); len(got.Versions) != 0 {
		t.Fatalf("before any write: %+v", got.Versions)
	}
	v := put(t, s, "checkout", "timeout_ms", "100")
	n := next()

	// A plain poll still shares the cached answer, as before push existed.
	if got := changes(t, srv.URL, "tenants=checkout&after=0"); len(got.Versions) != 0 {
		t.Fatalf("a plain poll inside the cache window: %+v; want the cached empty answer", got.Versions)
	}
	query := "tenants=checkout&after=0&change=" + jsonNumber(n)
	before := s.Queries()
	if got := changes(t, srv.URL, query); len(got.Versions) != 1 || got.Cursor != v.Seq {
		t.Fatalf("the woken poll: %+v; want the new version", got)
	}
	// The other pods woken by the same write share that one query.
	if bodies := pollTogether(t, srv.URL, 20, query); len(bodies) != 1 {
		t.Errorf("20 woken polls got %d different answers, want 1", len(bodies))
	}
	if asked := s.Queries() - before; asked != 1 {
		t.Errorf("21 polls woken by one write asked the database %d times, want 1", asked)
	}

	if resp, err := http.Get(srv.URL + "/v1/changes?tenants=checkout&change=soon"); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Errorf("change=soon: status %v, %v; want 400", resp.StatusCode, err)
	}
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
