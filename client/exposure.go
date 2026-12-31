package client

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"
)

const (
	// exposureQueue is how many exposure events wait for the sender. When the
	// agent is slow or gone the queue fills and new events are dropped.
	exposureQueue = 1000
	// exposureBatch is the most events sent to the agent in one request.
	exposureBatch = 100
	// maxSeen is how many (experiment, unit) pairs the client remembers
	// having reported.
	maxSeen = 100_000
)

// exposure is one event as the agent expects it (agent.Exposure).
type exposure struct {
	Experiment string    `json:"experiment"` // "<tenant>/<key>"
	Variant    string    `json:"variant"`
	Unit       string    `json:"unit"`
	Time       time.Time `json:"time"`
}

// exposures reports assignments to the agent. A Client opened without an
// agent has none.
type exposures struct {
	url   string        // the agent's /v1/exposures
	queue chan exposure // from Variant to the sender

	mu   sync.Mutex
	seen map[[2]string]struct{} // {experiment, unit} pairs already queued
}

// A request slower than this is given up and its events are lost.
var agentClient = &http.Client{Timeout: 2 * time.Second}

// record queues an exposure event the first time this process assigns a unit
// in an experiment. It never waits: a set lookup, then a send that gives up
// at once if the queue is full.
func (x *exposures) record(experiment, variant, unit string) {
	if x == nil || unit == "" {
		return
	}
	pair := [2]string{experiment, unit}
	x.mu.Lock()
	_, seen := x.seen[pair]
	if !seen {
		// shortcut: at the limit the set is emptied, so units are reported
		// once more; the consumer stores each pair once anyway. Upgrade to a
		// least-recently-used cache if the repeats ever cost too much.
		if len(x.seen) >= maxSeen {
			clear(x.seen)
		}
		x.seen[pair] = struct{}{}
	}
	x.mu.Unlock()
	if seen {
		return
	}
	select {
	case x.queue <- exposure{Experiment: experiment, Variant: variant, Unit: unit, Time: time.Now().UTC()}:
	default: // queue full: drop the event, never hold up the caller
	}
}

// send runs in its own goroutine until stop is closed: it takes events off
// the queue and posts them to the agent, up to exposureBatch at a time.
// Events still queued at the end are lost.
func (x *exposures) send(stop <-chan struct{}) {
	for {
		var batch []exposure
		select {
		case <-stop:
			return
		case e := <-x.queue:
			batch = append(batch, e)
		}
	more: // whatever else is waiting, without waiting for more
		for len(batch) < exposureBatch {
			select {
			case e := <-x.queue:
				batch = append(batch, e)
			default:
				break more
			}
		}
		body, _ := json.Marshal(batch) // strings and times: cannot fail
		resp, err := agentClient.Post(x.url, "application/json", bytes.NewReader(body))
		if err != nil {
			// Exposures may be lost; a product request may not wait for them.
			log.Printf("flagpole client: %d exposure events lost: %v", len(batch), err)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			log.Printf("flagpole client: %d exposure events lost: the agent answered %s", len(batch), resp.Status)
		}
	}
}
