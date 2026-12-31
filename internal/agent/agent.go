// Package agent is the sidecar: it copies config versions from the server's
// change feed into a local store, by default a SQLite file that the service
// container reads. It polls
// the feed; in push mode the server's stream also tells it when to.
package agent

import (
	"bufio"
	"compress/gzip"
	"context"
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

// streamSilence is how long a stream may say nothing before the agent takes
// the connection for dead. The server repeats its line every 15 seconds
// (api.StreamBeat), so this is three missed lines.
const streamSilence = 45 * time.Second

// Fetch calls the change feed once. It returns the versions after the given
// cursor, oldest first, and the cursor to pass next time. The request doubles
// as this pod's report to the server: it carries the pod ID, and "after" is
// the cursor the pod holds. health is "true" or "false", what the agent's
// probe of its service said, or "" when there was no probe.
func Fetch(ctx context.Context, server, pod string, tenants []string, after int64, health string) ([]Version, int64, error) {
	return fetch(ctx, server, pod, tenants, after, health, -1)
}

// fetch is Fetch for an agent in push mode: change is the latest number the
// stream gave it, which makes the server answer from after that write (see
// /v1/stream in package api). -1 sends none.
func fetch(ctx context.Context, server, pod string, tenants []string, after int64, health string, change int64) ([]Version, int64, error) {
	q := url.Values{"tenants": {strings.Join(tenants, ",")}, "after": {strconv.FormatInt(after, 10)}}
	if change >= 0 {
		q.Set("change", strconv.FormatInt(change, 10))
	}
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
	DB       Store         // from Open (SQLite, the default) or OpenPebble
	Interval time.Duration // PollInterval in production; tests use a shorter one
	// Stream is push delivery: the agent also keeps the server's stream open
	// and syncs as soon as a line says something changed. It still polls
	// every Interval, which is its report to the server and what delivers
	// changes whenever the stream is down.
	Stream bool

	silence   time.Duration // streamSilence, unless a test sets a shorter one
	streaming atomic.Bool   // the stream is open and has sent a line
	change    atomic.Int64  // the number on the stream's latest line; -1 before the first

	ready    atomic.Bool               // set once by Run, read by /readyz
	lastSync atomic.Pointer[time.Time] // when a sync last succeeded; nil before the first
	lastErr  atomic.Pointer[string]    // why the most recent sync failed; nil if it worked
	dropped  atomic.Int64              // exposure events not published, see publish
}

// Status is what /status reports: how fresh this pod's configs are, without
// reading the logs.
type Status struct {
	Ready     bool       `json:"ready"`
	Streaming bool       `json:"streaming"`  // push mode, and the stream is open right now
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
		cursor, err := a.DB.Cursor(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		st := Status{Ready: a.ready.Load(), Streaming: a.streaming.Load(), Cursor: cursor, LastSync: a.lastSync.Load(), ExposuresDropped: a.dropped.Load()}
		if e := a.lastErr.Load(); e != nil {
			st.LastError = *e
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("POST /v1/exposures", a.exposures)
	return mux
}

// Run is the poll loop: sync at once, then about every a.Interval, and in
// push mode also whenever the stream says something changed, until ctx is
// cancelled. It returns nil when that happens.
func (a *Agent) Run(ctx context.Context) error {
	// The stream runs beside the loop and only ever shortens its wait. If it
	// is down, or was never asked for, nothing arrives here and the loop is
	// the plain poll loop.
	wake := make(chan struct{}, 1)
	a.change.Store(-1)
	if a.Stream {
		go a.listen(ctx, wake)
	}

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

		// Jitter: the wait is between 90% and 110% of the interval. The pods
		// of a deployment start together; with an exact interval every agent
		// in the fleet would hit the server in the same instant, every time.
		// Sleep until the timer fires, the stream says something changed, or
		// we are told to stop, whichever is first.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(a.jittered()):
		case <-wake:
		}
	}
}

// jittered returns a wait between 90% and 110% of the poll interval.
func (a *Agent) jittered() time.Duration {
	return a.Interval*9/10 + rand.N(a.Interval/5)
}

// listen keeps the server's stream open for as long as the agent runs. When
// the stream ends, for whatever reason, it waits about one poll interval and
// opens it again; the poll loop delivers changes in the meantime.
func (a *Agent) listen(ctx context.Context, wake chan<- struct{}) {
	for {
		err := a.stream(ctx, wake)
		a.streaming.Store(false)
		if ctx.Err() != nil {
			return
		}
		log.Printf("change stream ended, polling until it is back: %v", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(a.jittered()):
		}
	}
}

// stream opens the stream once and reads it until it ends. Each line is a
// number that goes up with every write on the server. A number other than
// the one before wakes the poll loop; the first line of a stream always
// does, so whatever was written while no stream was open is fetched at once.
func (a *Agent) stream(ctx context.Context, wake chan<- struct{}) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Cancelling the request is how a read is given a deadline: the timer is
	// set back at every line, and if it ever fires the read below fails.
	quiet := a.silence
	if quiet == 0 {
		quiet = streamSilence
	}
	silence := time.AfterFunc(quiet, cancel)
	defer silence.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Server+"/v1/stream", nil)
	if err != nil {
		return err
	}
	// Not the polls' client: that one gives up on a response after 5 seconds.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	last := int64(-1)
	lines := bufio.NewScanner(resp.Body)
	for lines.Scan() {
		silence.Reset(quiet)
		var line struct {
			Change int64 `json:"change"`
		}
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
			return fmt.Errorf("line %q: %w", lines.Text(), err)
		}
		a.streaming.Store(true)
		a.change.Store(line.Change)
		if line.Change != last {
			last = line.Change
			select {
			case wake <- struct{}{}:
			default: // a wake-up is already waiting; one sync covers both
			}
		}
	}
	if err := lines.Err(); err != nil {
		return err
	}
	return errors.New("the server closed it")
}

// sync is one round: read the stored cursor, ask the server for what came
// after it, and store the answer together with the new cursor. It returns how
// many versions it stored.
func (a *Agent) sync(ctx context.Context) (int, error) {
	cursor, err := a.DB.Cursor(ctx)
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
	versions, next, err := fetch(ctx, a.Server, a.Pod, a.Tenants, cursor, health, a.change.Load())
	if err != nil {
		return 0, err
	}
	return len(versions), a.DB.Apply(ctx, versions, next)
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
	cursor, err := a.DB.Cursor(ctx)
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
	return "snapshot", a.DB.Apply(ctx, versions, oldest)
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
