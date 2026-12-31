package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/store/storetest"
)

func getFleet(t *testing.T, base string) []PodReport {
	t.Helper()
	resp, err := http.Get(base + "/v1/fleet")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out fleetResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/fleet: status %d, %v", resp.StatusCode, err)
	}
	return out.Pods
}

func TestFleetListsTheLastReportOfEachPod(t *testing.T) {
	srv := httptest.NewServer(Handler(storetest.Open(t)))
	defer srv.Close()

	if got := getFleet(t, srv.URL); got == nil || len(got) != 0 {
		t.Fatalf("before any poll: %+v, want an empty list", got)
	}

	// Two pods poll, and one request comes without a pod ID (a person with curl).
	changes(t, srv.URL, "tenants=checkout&after=0&pod=pod-b")
	changes(t, srv.URL, "tenants=checkout,search&after=0&pod=pod-a")
	changes(t, srv.URL, "tenants=checkout&after=0")

	body := `{"schema":{"type":"number"},"value":100,"author":"test"}`
	if code, msg := put(t, srv.URL, "/v1/configs/checkout/timeout_ms", body); code != http.StatusCreated {
		t.Fatalf("PUT: status %d: %s", code, msg)
	}
	// pod-a fetches the change, then polls again holding the new cursor.
	seq := changes(t, srv.URL, "tenants=checkout,search&after=0&pod=pod-a").Cursor
	changes(t, srv.URL, fmt.Sprintf("tenants=checkout,search&after=%d&pod=pod-a", seq))

	got := getFleet(t, srv.URL)
	if len(got) != 2 || got[0].Pod != "pod-a" || got[1].Pod != "pod-b" {
		t.Fatalf("fleet = %+v, want pod-a then pod-b", got)
	}
	a, b := got[0], got[1]
	if a.Cursor != seq || len(a.Tenants) != 2 || a.Stale || time.Since(a.LastSeen) > 5*time.Second {
		t.Errorf("pod-a = %+v, want cursor %d, two tenants, seen just now, not stale", a, seq)
	}
	if b.Cursor != 0 || b.Stale {
		t.Errorf("pod-b = %+v, want cursor 0 (it has not polled since the change), not stale", b)
	}
}

func TestFleetMarksASilentPodStaleThenForgetsIt(t *testing.T) {
	f := &fleet{staleAfter: 50 * time.Millisecond, forgetAfter: 300 * time.Millisecond, pods: map[string]PodReport{}}

	f.report("pod-a", []string{"checkout"}, 7)
	if got := f.list(); len(got) != 1 || got[0].Stale {
		t.Fatalf("just after a poll: %+v, want one pod, not stale", got)
	}

	time.Sleep(100 * time.Millisecond)
	if got := f.list(); len(got) != 1 || !got[0].Stale || got[0].Cursor != 7 {
		t.Fatalf("after missing its polls: %+v, want the pod still listed, stale, with its last cursor", got)
	}

	f.report("pod-a", []string{"checkout"}, 8)
	if got := f.list(); len(got) != 1 || got[0].Stale || got[0].Cursor != 8 {
		t.Fatalf("after polling again: %+v, want not stale, cursor 8", got)
	}

	time.Sleep(400 * time.Millisecond)
	if got := f.list(); len(got) != 0 {
		t.Fatalf("long after its last poll: %+v, want the pod forgotten", got)
	}
}
