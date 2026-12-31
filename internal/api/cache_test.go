package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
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
		srv := httptest.NewServer(Handler(s, fleet.New(), tt.cacheFor))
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
	srv := httptest.NewServer(Handler(s, fleet.New(), time.Minute))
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

// During a staged rollout two pods with the same cursor must get different
// answers, and still cost one database query between them.
func TestPodsInAndOutOfAStageShareAQueryButNotAnAnswer(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	config := func(value string) map[string]store.Config {
		return map[string]store.Config{"timeout_ms": {Schema: json.RawMessage(`{"type":"number"}`), Value: json.RawMessage(value)}}
	}
	first, _, err := s.Apply(ctx, "checkout", "alice", []string{"alice"}, config("100"), store.Stage{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A rollout whose stage is the lower half of the buckets.
	second, staged, err := s.Apply(ctx, "checkout", "alice", []string{"alice"}, config("200"), store.Stage{Percent: 50, Buckets: 5000}, nil)
	if err != nil || len(staged) != 1 {
		t.Fatalf("staged apply: %v, %d staged", err, len(staged))
	}
	in, out := "pod-a", "pod-f" // buckets 1860 and 5880
	if fleet.Bucket(in) >= 5000 || fleet.Bucket(out) < 5000 {
		t.Fatalf("buckets: %s = %d, %s = %d; want the first below 5000 and the second not", in, fleet.Bucket(in), out, fleet.Bucket(out))
	}

	srv := httptest.NewServer(Handler(s, fleet.New(), time.Minute))
	defer srv.Close()
	query := fmt.Sprintf("tenants=checkout&after=%d&pod=", first[0].Seq)
	before := s.Queries()
	// The pod outside the stage asks first, so its answer is the one a
	// cache of finished answers would have kept.
	gotOut := changes(t, srv.URL, query+out)
	gotIn := changes(t, srv.URL, query+in)

	if n := s.Queries() - before; n != 1 {
		t.Errorf("two pods at one cursor caused %d database queries, want 1", n)
	}
	if len(gotOut.Versions) != 0 || gotOut.Cursor != first[0].Seq {
		t.Errorf("the pod outside the stage got %+v, want nothing and its cursor unchanged", gotOut)
	}
	if len(gotIn.Versions) != 1 || string(gotIn.Versions[0].Value) != "200" || gotIn.Cursor != second[0].Seq {
		t.Errorf("the pod in the stage got %+v, want the new version and its cursor", gotIn)
	}
	// A request that names no pod is in no stage.
	if got := changes(t, srv.URL, fmt.Sprintf("tenants=checkout&after=%d", first[0].Seq)); len(got.Versions) != 0 {
		t.Errorf("a request without a pod got %+v, want nothing while the rollout is in progress", got.Versions)
	}
}

func TestANewVersionIsDeliveredOnceTheCachedAnswerExpires(t *testing.T) {
	const window = 300 * time.Millisecond
	s := storetest.Open(t)
	srv := httptest.NewServer(Handler(s, fleet.New(), window))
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
	srv := httptest.NewServer(Handler(s, fleet.New(), time.Minute))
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
