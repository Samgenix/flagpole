// Package agent is the sidecar: it copies config versions from the server's
// change feed into a SQLite file that the service container reads.
package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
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
// cursor, oldest first, and the cursor to pass next time.
func Fetch(ctx context.Context, server string, tenants []string, after int64) ([]Version, int64, error) {
	q := url.Values{"tenants": {strings.Join(tenants, ",")}, "after": {strconv.FormatInt(after, 10)}}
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
	Server   string        // base URL of the flagpole server, e.g. http://127.0.0.1:8080
	Tenants  []string      // tenants whose configs this pod needs
	DB       *sql.DB       // from Open
	Interval time.Duration // PollInterval in production; tests use a shorter one

	ready atomic.Bool // set once by Run, read by /readyz
}

// Handler serves /readyz: 200 once the first sync has succeeded, 503 before.
// Kubernetes starts the service container only after it answers 200.
func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if !a.ready.Load() {
			http.Error(w, "no successful sync yet", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok\n")
	})
	return mux
}

// Run is the poll loop. It is written by hand by the repository owner; the
// tests in run_test.go say when it is right. What it must do:
//
//   - Sync once as soon as it starts, so a new pod does not wait a whole
//     interval before its service container may start.
//   - After that, sync once every a.Interval, with jitter: each wait is
//     a.Interval moved by a small random amount. Jitter exists because the
//     pods of a deployment start together; without it every agent in the
//     fleet would hit the server in the same instant, every interval, for as
//     long as the pods live. The tests expect a change to arrive within two
//     intervals, so a single wait must stay well under that.
//   - One sync is: read the stored cursor (Cursor), ask the server for what
//     came after it (Fetch), and store the answer together with the new
//     cursor (Apply).
//   - After the first sync that succeeds, mark the agent ready (a.ready).
//     It stays ready from then on, also while the server is unreachable.
//   - A sync that fails is logged and tried again at the next tick. It never
//     ends the loop and never touches the data already in the file, so the
//     service keeps reading the last values it had.
//   - When ctx is cancelled, return nil promptly, also in the middle of a
//     wait.
func (a *Agent) Run(ctx context.Context) error {
	return errors.New("agent: Run is not implemented")
}
