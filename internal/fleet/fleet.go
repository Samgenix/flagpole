// Package fleet is what the server knows about the pods that poll it: the
// last report of each, and the bucket that decides how early a pod takes
// part in a staged rollout.
package fleet

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"sort"
	"sync"
	"time"
)

// Buckets is how many slices the pods are cut into. A rollout stage of 1% is
// the pods in the first 100 of them.
const Buckets = 10000

// Bucket places a pod in one of the 10,000 buckets, from its name alone. The
// same name always gives the same bucket, so the server stores nothing per
// pod, and a pod that is in a stage is still in it at every later, larger
// stage. It is the calculation the clients use to place a user in a flag
// (client/flag.go): the first four bytes of SHA-256, as a number, modulo 10,000.
//
// Only the name is hashed, not the config being rolled out, so the same pods
// go first for every config. One apply that changes three configs then gives
// its first pods all three, never a mix.
func Bucket(pod string) int {
	sum := sha256.Sum256([]byte(pod))
	return int(binary.BigEndian.Uint32(sum[:4]) % Buckets)
}

// PodReport is what the server last heard from one agent. An agent does not
// send a separate report: its poll of the change feed carries its pod ID and
// the cursor it holds, and the server writes down when that poll arrived.
type PodReport struct {
	Pod      string    `json:"pod"`
	Tenants  []string  `json:"tenants"`
	Cursor   int64     `json:"cursor"`    // the last change this pod has stored
	LastSeen time.Time `json:"last_seen"` // when its latest poll arrived, by the server's clock
	Stale    bool      `json:"stale"`     // true when it has missed several polls
}

// Fleet holds the last report of each pod in memory. Nothing is lost that
// matters when the server restarts: every running agent reports again within
// one poll.
// shortcut: one server's memory, so with several server replicas each would
// list only the pods that polled it; move to a shared store before running more than one.
type Fleet struct {
	StaleAfter  time.Duration // no poll for this long: the pod is shown as stale
	ForgetAfter time.Duration // no poll for this long: the pod is dropped from the list

	mu   sync.Mutex
	pods map[string]PodReport
}

// New returns an empty fleet. Agents poll every 10 seconds, so 30 seconds of
// silence is three missed polls.
func New() *Fleet {
	return &Fleet{StaleAfter: 30 * time.Second, ForgetAfter: 10 * time.Minute, pods: map[string]PodReport{}}
}

// Report records one poll.
func (f *Fleet) Report(pod string, tenants []string, cursor int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pods[pod] = PodReport{Pod: pod, Tenants: tenants, Cursor: cursor, LastSeen: time.Now().UTC()}
}

// List returns every pod heard from recently, sorted by pod ID.
func (f *Fleet) List() []PodReport {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := []PodReport{} // not nil, so it is [] in JSON
	for id, p := range f.pods {
		silent := time.Since(p.LastSeen)
		if silent > f.ForgetAfter {
			// A pod that was replaced never polls again; without this the
			// list would grow with every deploy.
			delete(f.pods, id)
			continue
		}
		p.Stale = silent > f.StaleAfter
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pod < out[j].Pod })
	return out
}

// Live returns the pods that subscribe to tenant and are still polling.
// These are the pods a rollout of one of the tenant's configs can reach.
func (f *Fleet) Live(tenant string) []PodReport {
	var live []PodReport
	for _, p := range f.List() {
		if !p.Stale && slices.Contains(p.Tenants, tenant) {
			live = append(live, p)
		}
	}
	return live
}
