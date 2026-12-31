// Package api is the data plane's HTTP interface: reading the change feed,
// listing the pods that poll it, listing the flags, and a few counters. Writes go through package control.
package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Samgenix/flagpole/internal/store"
)

type changesResponse struct {
	Versions []store.Version `json:"versions"`
	Cursor   int64           `json:"cursor"` // pass as after= on the next call
}

type flagsResponse struct {
	Flags []store.Version `json:"flags"`
}

type fleetResponse struct {
	Pods []PodReport `json:"pods"`
}

// Handler serves the feed, the fleet list, the flag list and /metrics. Feed answers are
// cached for cacheFor; 0 means every poll asks the database.
func Handler(s *store.Store, cacheFor time.Duration) http.Handler {
	mux := http.NewServeMux()
	cache := &feedCache{keepFor: cacheFor, entries: map[string]cachedAnswer{}}
	// Agents poll every 10 seconds, so 30 seconds of silence is three missed polls.
	pods := &fleet{staleAfter: 30 * time.Second, forgetAfter: 10 * time.Minute, pods: map[string]PodReport{}}

	mux.HandleFunc("GET /v1/changes", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("tenants") == "" {
			http.Error(w, "tenants: missing (comma-separated tenant names)", http.StatusBadRequest)
			return
		}
		var after int64
		if a := q.Get("after"); a != "" {
			var err error
			if after, err = strconv.ParseInt(a, 10, 64); err != nil || after < 0 {
				http.Error(w, "after: want a cursor from an earlier response, or 0", http.StatusBadRequest)
				return
			}
		}
		tenants := strings.Split(q.Get("tenants"), ",")
		// An agent names its pod; "after" is the cursor it holds. A request
		// without a pod ID (a person with curl) is served but not listed.
		if pod := q.Get("pod"); pod != "" {
			if len(pod) > 253 { // the longest name Kubernetes allows
				http.Error(w, "pod: longer than 253 characters", http.StatusBadRequest)
				return
			}
			pods.report(pod, tenants, after)
		}
		// The key is the question: which tenants, after which cursor. The
		// tenants are sorted so that "a,b" and "b,a" share an answer.
		sorted := slices.Sorted(slices.Values(tenants))
		key := strings.Join(sorted, ",") + "|" + strconv.FormatInt(after, 10)
		body, err := cache.get(key, func() ([]byte, error) {
			versions, cursor, err := s.Changes(r.Context(), tenants, after)
			if err != nil {
				return nil, err
			}
			return json.Marshal(changesResponse{versions, cursor})
		})
		if err != nil {
			serverError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	})

	// Counters in the Prometheus text format. Database queries per poll is
	// flagpole_db_queries_total divided by flagpole_feed_requests_total,
	// while nothing else is using the database.
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		fmt.Fprintf(w, "# TYPE flagpole_feed_requests_total counter\nflagpole_feed_requests_total %d\n", cache.requests.Load())
		fmt.Fprintf(w, "# TYPE flagpole_feed_cache_hits_total counter\nflagpole_feed_cache_hits_total %d\n", cache.hits.Load())
		fmt.Fprintf(w, "# TYPE flagpole_db_queries_total counter\nflagpole_db_queries_total %d\n", s.Queries())
	})

	mux.HandleFunc("GET /v1/fleet", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, fleetResponse{pods.list()})
	})

	// Every flag and experiment at its latest version, for the status page.
	mux.HandleFunc("GET /v1/flags", func(w http.ResponseWriter, r *http.Request) {
		flags, err := s.Flags(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, flagsResponse{flags})
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// serverError logs the cause and keeps database details out of the response.
func serverError(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}
