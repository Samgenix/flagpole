// Package api is the server's HTTP interface: writing a config version,
// reading the change feed, and listing the pods that poll it.
package api

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Samgenix/flagpole/internal/schema"
	"github.com/Samgenix/flagpole/internal/store"
)

type putRequest struct {
	Schema json.RawMessage `json:"schema"`
	Value  json.RawMessage `json:"value"`
	Author string          `json:"author"`
}

type changesResponse struct {
	Versions []store.Version `json:"versions"`
	Cursor   int64           `json:"cursor"` // pass as after= on the next call
}

type fleetResponse struct {
	Pods []PodReport `json:"pods"`
}

func Handler(s *store.Store) http.Handler {
	mux := http.NewServeMux()
	// Agents poll every 10 seconds, so 30 seconds of silence is three missed polls.
	pods := &fleet{staleAfter: 30 * time.Second, forgetAfter: 10 * time.Minute, pods: map[string]PodReport{}}

	mux.HandleFunc("PUT /v1/configs/{tenant}/{key}", func(w http.ResponseWriter, r *http.Request) {
		var req putRequest
		body := http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB is far more than a config needs
		if err := json.NewDecoder(body).Decode(&req); err != nil {
			http.Error(w, "body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.Author == "" {
			http.Error(w, "author: missing", http.StatusBadRequest)
			return
		}
		if err := schema.Validate(req.Schema, req.Value); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		v, err := s.Put(r.Context(), r.PathValue("tenant"), r.PathValue("key"), req.Schema, req.Value, req.Author)
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, v)
	})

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
		versions, cursor, err := s.Changes(r.Context(), tenants, after)
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, changesResponse{versions, cursor})
	})

	mux.HandleFunc("GET /v1/fleet", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, fleetResponse{pods.list()})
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
