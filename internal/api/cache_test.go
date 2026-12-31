package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// pollTogether sends n feed requests at the same time, each from a different
// pod, all with the same tenants and cursor. It returns the distinct bodies.
func pollTogether(t *testing.T, base string, n int, query string) map[string]int {
	t.Helper()
	var wg sync.WaitGroup
	var mu sync.Mutex
	bodies := map[string]int{}
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(fmt.Sprintf("%s/v1/changes?%s&pod=pod-%d", base, query, i))
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			mu.Lock()
			bodies[string(body)]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	return bodies
}

// The measurement behind T10: database queries for 50 polls at one cursor,
// with the response cache and without it.
func TestPollsAtTheSameCursorShareOneDatabaseQuery(t *testing.T) {
	const polls = 50
	s := storetest.Open(t)
	put(t, s, "checkout", "timeout_ms", "100")

	for _, tt := range []struct {
		name        string
		cacheFor    time.Duration
		wantQueries int64
	}{
		{"with the cache", time.Minute, 1},
		{"without the cache", 0, polls},
	} {
		srv := httptest.NewServer(Handler(s, tt.cacheFor))
		before := s.Queries()
		bodies := pollTogether(t, srv.URL, polls, "tenants=checkout&after=0")
		queries := s.Queries() - before
		t.Logf("%s: %d polls caused %d database queries", tt.name, polls, queries)

		if queries != tt.wantQueries {
			t.Errorf("%s: %d polls caused %d database queries, want %d", tt.name, polls, queries, tt.wantQueries)
		}
		if len(bodies) != 1 {
			t.Errorf("%s: the %d polls got %d different answers, want the same one", tt.name, polls, len(bodies))
		}
		for body := range bodies {
			if !strings.Contains(body, `"key":"timeout_ms"`) {
				t.Errorf("%s: answer %s does not hold the version", tt.name, body)
			}
		}
		// A cached answer still counts as that pod's report.
		if pods := getFleet(t, srv.URL); len(pods) != polls {
			t.Errorf("%s: the fleet lists %d pods, want %d", tt.name, len(pods), polls)
		}
		srv.Close()
	}
}

func TestTheCacheKeyIsTheTenantSetAndTheCursor(t *testing.T) {
	s := storetest.Open(t)
	first := put(t, s, "checkout", "timeout_ms", "100")
	put(t, s, "search", "page_size", "20")
	srv := httptest.NewServer(Handler(s, time.Minute))
	defer srv.Close()

	queriesFor := func(query string) int64 {
		before := s.Queries()
		changes(t, srv.URL, query)
		return s.Queries() - before
	}
	if n := queriesFor("tenants=checkout,search&after=0"); n != 1 {
		t.Fatalf("first request: %d queries, want 1", n)
	}
	// The same set in another order is the same question.
	if n := queriesFor("tenants=search,checkout&after=0"); n != 0 {
		t.Errorf("the same tenants in another order: %d queries, want 0", n)
	}
	// Another cursor or another tenant set is a different question, with a different answer.
	if n := queriesFor(fmt.Sprintf("tenants=checkout,search&after=%d", first.Seq)); n != 1 {
		t.Errorf("another cursor: %d queries, want 1", n)
	}
	if n := queriesFor("tenants=checkout&after=0"); n != 1 {
		t.Errorf("another tenant set: %d queries, want 1", n)
	}
	if got := changes(t, srv.URL, "tenants=checkout&after=0"); len(got.Versions) != 1 || got.Versions[0].Tenant != "checkout" {
		t.Errorf("tenants=checkout got %+v, want only checkout's version", got.Versions)
	}
}

func TestANewVersionIsDeliveredOnceTheCachedAnswerExpires(t *testing.T) {
	const window = 300 * time.Millisecond
	s := storetest.Open(t)
	srv := httptest.NewServer(Handler(s, window))
	defer srv.Close()

	// An agent polls and finds nothing; that empty answer is now cached.
	if got := changes(t, srv.URL, "tenants=checkout&after=0"); len(got.Versions) != 0 {
		t.Fatalf("before any write: %+v", got.Versions)
	}
	v := put(t, s, "checkout", "timeout_ms", "100")

	// One cache window later, the same poll must return the new version.
	time.Sleep(window)
	got := changes(t, srv.URL, "tenants=checkout&after=0")
	if len(got.Versions) != 1 || got.Cursor != v.Seq {
		t.Fatalf("one cache window after the write: %+v; want the new version", got)
	}
}

func TestMetrics(t *testing.T) {
	s := storetest.Open(t)
	srv := httptest.NewServer(Handler(s, time.Minute))
	defer srv.Close()
	for range 3 {
		changes(t, srv.URL, "tenants=checkout&after=0")
	}

	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	for _, want := range []string{
		"flagpole_feed_requests_total 3\n",
		"flagpole_feed_cache_hits_total 2\n",
		fmt.Sprintf("flagpole_db_queries_total %d\n", s.Queries()),
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/metrics does not contain %q:\n%s", want, body)
		}
	}
}
