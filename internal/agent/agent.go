// Package agent is the sidecar: it copies config versions from the server's
// change feed into a SQLite file that the service container reads.
package agent

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// PollInterval is how often the agent asks the server for changes.
const PollInterval = 10 * time.Second

// Version is the part of a feed entry the agent stores. It is declared here
// and not imported from the store package so the agent binary does not carry
// the Postgres driver.
type Version struct {
	Seq    int64           `json:"seq"`
	Tenant string          `json:"tenant"`
	Key    string          `json:"key"`
	Schema json.RawMessage `json:"schema"`
	Value  json.RawMessage `json:"value"`
}

// A request slower than this counts as a failed poll.
var client = &http.Client{Timeout: 5 * time.Second}

// Fetch calls the change feed once. It returns the versions after the given
// cursor, oldest first, and the cursor to pass next time. The request doubles
// as this pod's report to the server: it carries the pod ID, and "after" is
// the cursor the pod holds. health is "true" or "false", what the agent's
// probe of its service said, or "" when there was no probe.
func Fetch(ctx context.Context, server, pod string, tenants []string, after int64, health string) ([]Version, int64, error) {
	q := url.Values{"tenants": {strings.Join(tenants, ",")}, "after": {strconv.FormatInt(after, 10)}}
	if pod != "" {
		q.Set("pod", pod)
	}
	if health != "" {
		q.Set("healthy", health)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/v1/changes?"+q.Encode(), nil)
	if err != nil {
		return nil, after, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, after, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return nil, after, fmt.Errorf("change feed: status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out struct {
		Versions []Version `json:"versions"`
		Cursor   int64     `json:"cursor"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, after, fmt.Errorf("change feed: %w", err)
	}
	return out.Versions, out.Cursor, nil
}

// Agent is one running sidecar.
type Agent struct {
	Server  string   // base URL of the flagpole server, e.g. http://127.0.0.1:8080
	Pod     string   // this pod's name, shown on the status page; "" sends no report
	Tenants []string // tenants whose configs this pod needs
	// Snapshots is the URL of the folder of snapshot files, for example
	// http://minio:9000/flagpole. A new pod loads them before its first poll.
	// "" loads none.
	Snapshots string
	// Health is the URL of the service container's health endpoint, for
	// example http://127.0.0.1:8000/healthz. The agent asks it before each
	// poll and sends the answer along. "" probes nothing.
	Health string
	// Kafka publishes the exposure events the service sends to
	// /v1/exposures, from NewProducer. nil drops them all.
	Kafka    *kgo.Client
	DB       *sql.DB       // from Open
	Interval time.Duration // PollInterval in production; tests use a shorter one

	ready    atomic.Bool               // set once by Run, read by /readyz
	lastSync atomic.Pointer[time.Time] // when a sync last succeeded; nil before the first
	lastErr  atomic.Pointer[string]    // why the most recent sync failed; nil if it worked
	dropped  atomic.Int64              // exposure events not published, see publish
}

// Status is what /status reports: how fresh this pod's configs are, without
// reading the logs.
type Status struct {
	Ready     bool       `json:"ready"`
	Cursor    int64      `json:"cursor"`     // last version sequence number in the file
	LastSync  *time.Time `json:"last_sync"`  // null until the first successful sync
	LastError string     `json:"last_error"` // of the most recent sync; "" if it worked
	// Exposure events this agent accepted and did not publish, since it started.
	ExposuresDropped int64 `json:"exposures_dropped"`
}

// Handler serves /readyz: 200 once the file holds configs to serve (from an
// earlier run, a snapshot or the first sync), 503 before.
// Kubernetes starts the service container only after it answers 200.
// It also serves /status, for a person or a dashboard, and takes exposure
// events from the service at /v1/exposures.
func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if !a.ready.Load() {
			http.Error(w, "no configs yet: no snapshot loaded and no successful sync", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		cursor, err := Cursor(r.Context(), a.DB)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		st := Status{Ready: a.ready.Load(), Cursor: cursor, LastSync: a.lastSync.Load(), ExposuresDropped: a.dropped.Load()}
		if e := a.lastErr.Load(); e != nil {
			st.LastError = *e
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("POST /v1/exposures", a.exposures)
	return mux
}

// Run is the poll loop: sync at once, then about every a.Interval, until ctx
// is cancelled. It returns nil when that happens.
func (a *Agent) Run(ctx context.Context) error {
	// Before the first poll: can the file be served already? Then the pod is
	// ready whether or not the server answers.
	start := time.Now()
	// One log line when the pod becomes ready, saying where its configs came
	// from. The failure tests and the start-time benchmark read it.
	ready := func(from string) {
		if !a.ready.Swap(true) {
			slog.Info("ready", "from", from, "ms", float64(time.Since(start).Microseconds())/1000)
		}
	}
	if from, err := a.preload(ctx); err != nil {
		log.Printf("starting with an empty file, so not ready until the server answers: %v", err)
	} else {
		ready(from)
	}

	for {
		// Sync first and wait second, so a new pod is ready without waiting
		// a whole interval.
		if changed, err := a.sync(ctx); err == nil {
			// Ready, if the preload did not already say so. Never set back to false:
			// while the server is down the file still holds the last values.
			ready("server")
			now := time.Now().UTC()
			a.lastSync.Store(&now)
			a.lastErr.Store(nil)
			if changed > 0 {
				// A poll tells the server the cursor this pod held before it.
				// After storing new versions, poll again at once so the server
				// (and the status page) learn the new cursor now, not an
				// interval later. That poll brings nothing, so the loop then waits.
				continue
			}
		} else if ctx.Err() == nil {
			// A failed sync changed nothing in the file. Log it and try again
			// at the next tick; it never ends the loop.
			log.Printf("sync failed, keeping the local copy: %v", err)
			msg := err.Error()
			a.lastErr.Store(&msg)
		}

		// Jitter: wait between 90% and 110% of the interval. The pods of a
		// deployment start together; with an exact interval every agent in
		// the fleet would hit the server in the same instant, every time.
		wait := a.Interval*9/10 + rand.N(a.Interval/5)

		// Sleep until the timer fires or we are told to stop, whichever is first.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// sync is one round: read the stored cursor, ask the server for what came
// after it, and store the answer together with the new cursor. It returns how
// many versions it stored.
func (a *Agent) sync(ctx context.Context) (int, error) {
	cursor, err := Cursor(ctx, a.DB)
	if err != nil {
		return 0, err
	}
	// Probe first, poll second: the poll then says "I hold this cursor, and
	// with it my service is healthy (or not)". The server needs the two
	// together to judge a version that is being rolled out.
	health := ""
	if a.Health != "" {
		health = strconv.FormatBool(a.probe(ctx))
	}
	versions, next, err := Fetch(ctx, a.Server, a.Pod, a.Tenants, cursor, health)
	if err != nil {
		return 0, err
	}
	return len(versions), Apply(ctx, a.DB, versions, next)
}

// probe asks the service's health endpoint once. Healthy means it answered
// 200 within two seconds; no answer, a slow answer and any other status all
// mean not healthy. One failed probe decides nothing: the server acts only on
// several failed reports in a row.
func (a *Agent) probe(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Health, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// preload makes sure the file holds configs before the first poll. A file
// left by an earlier run of the agent is used as it is. A new, empty file is
// filled from the snapshots. It returns an error when the file is still
// empty afterwards, and otherwise which of the two it was.
func (a *Agent) preload(ctx context.Context) (from string, err error) {
	cursor, err := Cursor(ctx, a.DB)
	if err != nil || cursor > 0 {
		return "local file", err
	}
	if a.Snapshots == "" {
		return "", errors.New("no snapshot location given")
	}
	// All tenants or nothing: with only some loaded, the service would start
	// with part of its configs missing.
	var versions []Version
	oldest := int64(math.MaxInt64)
	for _, tenant := range a.Tenants {
		snap, err := fetchSnapshot(ctx, a.Snapshots, tenant)
		if err != nil {
			return "", fmt.Errorf("snapshot of %s: %w", tenant, err)
		}
		versions = append(versions, snap.Versions...)
		// Snapshots can be from different moments. Continuing from the oldest
		// cursor misses nothing; versions fetched twice are skipped by Apply.
		oldest = min(oldest, snap.Cursor)
	}
	return "snapshot", Apply(ctx, a.DB, versions, oldest)
}

// fetchSnapshot downloads and unpacks one tenant's snapshot: a plain GET, no
// credentials, like the change feed.
func fetchSnapshot(ctx context.Context, base, tenant string) (snapshotFile, error) {
	var snap snapshotFile
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+url.PathEscape(tenant)+".json.gz", nil)
	if err != nil {
		return snap, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return snap, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return snap, fmt.Errorf("status %d", resp.StatusCode)
	}
	unzipped, err := gzip.NewReader(resp.Body)
	if err != nil {
		return snap, err
	}
	// A limit on the unpacked size, so a damaged file cannot use up the pod's memory.
	err = json.NewDecoder(io.LimitReader(unzipped, 64<<20)).Decode(&snap)
	return snap, err
}

// snapshotFile is the content of <tenant>.json.gz as the server writes it
// (internal/snapshot): the latest version of each config, and the feed
// cursor at that moment.
type snapshotFile struct {
	Cursor   int64     `json:"cursor"`
	Versions []Version `json:"versions"`
}
