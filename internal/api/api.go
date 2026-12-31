// Package api is the data plane's HTTP interface: reading the change feed,
// listing the pods that poll it, the flags and the rollouts, and a few
// counters. Writes go through package control.
package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
)

type changesResponse struct {
	Versions []store.Version `json:"versions"`
	Cursor   int64           `json:"cursor"` // pass as after= on the next call
}

type flagsResponse struct {
	Flags []store.Version `json:"flags"`
}

type exposuresResponse struct {
	Exposures []store.ExposureCount `json:"exposures"`
}

type fleetResponse struct {
	Pods []fleet.PodReport `json:"pods"`
}

// RolloutStatus is one rollout and how far the pods have followed it.
type RolloutStatus struct {
	store.Rollout
	Pods    int `json:"pods"`    // live pods that subscribe to the rollout's tenant
	Holding int `json:"holding"` // how many of them hold the rollout's version
}

type rolloutsResponse struct {
	Rollouts []RolloutStatus `json:"rollouts"`
}

type configsResponse struct {
	Configs []store.ConfigState `json:"configs"`
}

// HistoryEntry is one version of a config, and what it changed.
type HistoryEntry struct {
	store.Version
	Rollout string   `json:"rollout"` // its rollout's state; "" when it went to every pod at once
	Changed []string `json:"changed"` // against the version before, one line per difference; empty for the first version
}

type historyResponse struct {
	Versions []HistoryEntry `json:"versions"` // newest first
}

// changed says in words how a version differs from the one before it. An
// object is compared field by field, so a flag with ten rules shows the one
// field that moved; anything else is shown whole.
func changed(before, after store.Version) []string {
	lines := []string{} // not nil, so it is [] in JSON
	if !bytes.Equal(before.Schema, after.Schema) {
		lines = append(lines, fmt.Sprintf("schema: %s → %s", before.Schema, after.Schema))
	}
	var old, now map[string]json.RawMessage
	if json.Unmarshal(before.Value, &old) != nil || json.Unmarshal(after.Value, &now) != nil || old == nil || now == nil {
		// Not two objects. Postgres stores JSON in one normal form, so equal
		// bytes means equal values.
		if !bytes.Equal(before.Value, after.Value) {
			lines = append(lines, fmt.Sprintf("%s → %s", before.Value, after.Value))
		}
		return lines
	}
	fields := maps.Clone(old)
	maps.Copy(fields, now)
	for _, f := range slices.Sorted(maps.Keys(fields)) {
		was, had := old[f]
		is, has := now[f]
		switch {
		case !had:
			lines = append(lines, fmt.Sprintf("%s: added %s", f, is))
		case !has:
			lines = append(lines, fmt.Sprintf("%s: removed (was %s)", f, was))
		case !bytes.Equal(was, is):
			lines = append(lines, fmt.Sprintf("%s: %s → %s", f, was, is))
		}
	}
	return lines
}

// forPod is where a staged rollout is decided: of the changes after a pod's
// cursor, it returns the versions this pod should be given, and the pod's
// next cursor. bucket is the pod's bucket (fleet.Bucket).
//
// The changes are the same for every pod at that cursor, so they can be
// cached and shared. The decision is not shared: it is made here, for each
// request, after the cache.
func forPod(changes []store.Change, bucket int, after int64) ([]store.Version, int64) {
	versions := []store.Version{} // not nil, so it is [] in JSON
	cursor := after
	for _, c := range changes {
		switch c.Rollout {
		case "", store.Done:
			// Never staged, or its rollout reached every pod: for everyone.
		case store.RolledBack:
			// Withdrawn. No pod gets it any more; the version that copies
			// the old value is a later row, and that one is for everyone.
			continue
		default:
			// Active or paused: only for the pods in the stage. The others
			// keep the version they have, and their cursor stays where it
			// is, so the fleet list shows them at the older number.
			if bucket >= c.Buckets {
				continue
			}
		}
		versions = append(versions, c.Version)
		// A step of the rollout counts as a change too (see store.Changes).
		// Moving the cursor past it means this pod has heard of that step,
		// so the pod is not sent the version again at every poll.
		cursor = max(cursor, c.Seq, c.StepSeq)
	}
	return versions, cursor
}

// holding counts the pods that hold a rollout's version, from what each pod
// last reported.
func holding(r store.Rollout, pods []fleet.PodReport) int {
	n := 0
	for _, p := range pods {
		inStage := fleet.Bucket(p.Pod) < r.Buckets
		switch r.State {
		case store.Done:
			// Everyone who has polled since the last step.
			if p.Cursor >= r.StepSeq {
				n++
			}
		case store.RolledBack:
			// The pods that were in the stage and have not yet reported
			// taking the copy of the old version.
			if inStage && p.Cursor < r.StepSeq {
				n++
			}
		default:
			// In the stage, and it has reported a cursor at or past the
			// latest step: forPod gave it the version on the way there.
			if inStage && p.Cursor >= r.StepSeq {
				n++
			}
		}
	}
	return n
}

// Handler serves the feed, the fleet list, the flag list, the rollout list,
// the config list, a config's history and /metrics. Feed answers are cached for cacheFor; 0 means every poll
// asks the database. pods is where each poll is recorded.
func Handler(s *store.Store, pods *fleet.Fleet, cacheFor time.Duration) http.Handler {
	mux := http.NewServeMux()
	cache := &feedCache{keepFor: cacheFor, entries: map[string]cachedAnswer{}}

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
		// without a pod ID (a person with curl) is served but not listed,
		// and is in no stage: it sees what every pod is given.
		bucket := fleet.Buckets
		if pod := q.Get("pod"); pod != "" {
			if len(pod) > 253 { // the longest name Kubernetes allows
				http.Error(w, "pod: longer than 253 characters", http.StatusBadRequest)
				return
			}
			// "healthy" is the agent's probe of its service. An agent that
			// was not told what to probe leaves it out, and counts as healthy.
			pods.Report(pod, tenants, after, q.Get("healthy") != "false")
			bucket = fleet.Bucket(pod)
		}
		// The key is the question: which tenants, after which cursor. The
		// tenants are sorted so that "a,b" and "b,a" share an answer.
		sorted := slices.Sorted(slices.Values(tenants))
		key := strings.Join(sorted, ",") + "|" + strconv.FormatInt(after, 10)
		changes, err := cache.get(key, func() ([]store.Change, error) {
			return s.Changes(r.Context(), tenants, after)
		})
		if err != nil {
			serverError(w, err)
			return
		}
		// What is cached is the database's answer, the same for every pod.
		// Which of it this pod gets is worked out for each request, so one
		// pod can never be handed another pod's answer.
		versions, cursor := forPod(changes, bucket, after)
		writeJSON(w, http.StatusOK, changesResponse{versions, cursor})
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
		writeJSON(w, http.StatusOK, fleetResponse{pods.List()})
	})

	// The rollouts in progress and the latest that ended, newest first, each
	// with how many pods hold its version.
	mux.HandleFunc("GET /v1/rollouts", func(w http.ResponseWriter, r *http.Request) {
		rollouts, err := s.Rollouts(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		out := []RolloutStatus{} // not nil, so it is [] in JSON
		for _, ro := range rollouts {
			live := pods.Live(ro.Tenant)
			out = append(out, RolloutStatus{ro, len(live), holding(ro, live)})
		}
		writeJSON(w, http.StatusOK, rolloutsResponse{out})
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

	// Every config at its latest version, and whether an emergency override
	// set it, for the portal.
	mux.HandleFunc("GET /v1/configs", func(w http.ResponseWriter, r *http.Request) {
		configs, err := s.Configs(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, configsResponse{configs})
	})

	// Every version of one config, newest first, each with what it changed.
	mux.HandleFunc("GET /v1/configs/{tenant}/{key}", func(w http.ResponseWriter, r *http.Request) {
		history, err := s.History(r.Context(), r.PathValue("tenant"), r.PathValue("key"))
		if err != nil {
			serverError(w, err)
			return
		}
		if len(history) == 0 {
			http.Error(w, "no such config", http.StatusNotFound)
			return
		}
		out := make([]HistoryEntry, len(history))
		for i, c := range history {
			out[i] = HistoryEntry{c.Version, c.Rollout, []string{}}
			if i+1 < len(history) {
				out[i].Changed = changed(history[i+1].Version, c.Version)
			}
		}
		writeJSON(w, http.StatusOK, historyResponse{out})
	})

	// How many units have been exposed to each variant of each experiment,
	// for the status page.
	mux.HandleFunc("GET /v1/exposures", func(w http.ResponseWriter, r *http.Request) {
		counts, err := s.ExposureCounts(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, exposuresResponse{counts})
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
