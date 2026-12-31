package api

import (
	"sort"
	"sync"
	"time"
)

// PodReport is what the server last heard from one agent. An agent does not
// send a separate report: its poll of the change feed carries its pod ID and
// the cursor it holds, and the server writes down when that poll arrived.
type PodReport struct {
	Pod      string    `json:"pod"`
	Tenants  []string  `json:"tenants"`
	Cursor   int64     `json:"cursor"`    // the last version this pod has stored
	LastSeen time.Time `json:"last_seen"` // when its latest poll arrived, by the server's clock
	Stale    bool      `json:"stale"`     // true when it has missed several polls
}

// fleet holds the last report of each pod in memory. Nothing is lost that
// matters when the server restarts: every running agent reports again within
// one poll.
// shortcut: one server's memory, so with several server replicas each would
// list only the pods that polled it; move to a shared store before running more than one.
type fleet struct {
	staleAfter  time.Duration // no poll for this long: the pod is shown as stale
	forgetAfter time.Duration // no poll for this long: the pod is dropped from the list

	mu   sync.Mutex
	pods map[string]PodReport
}

func (f *fleet) report(pod string, tenants []string, cursor int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pods[pod] = PodReport{Pod: pod, Tenants: tenants, Cursor: cursor, LastSeen: time.Now().UTC()}
}

// list returns every pod heard from recently, sorted by pod ID.
func (f *fleet) list() []PodReport {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := []PodReport{} // not nil, so it is [] in JSON
	for id, p := range f.pods {
		silent := time.Since(p.LastSeen)
		if silent > f.forgetAfter {
			// A pod that was replaced never polls again; without this the
			// list would grow with every deploy.
			delete(f.pods, id)
			continue
		}
		p.Stale = silent > f.staleAfter
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pod < out[j].Pod })
	return out
}
