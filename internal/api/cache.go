package api

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/Samgenix/flagpole/internal/store"
)

// feedCache keeps the database's answer to a feed request for a short time. The
// agents of a deployment subscribe to the same tenants and mostly hold the
// same cursor, so they ask the same question; all of them asking within the
// window share one database query.
//
// What is kept is the answer before it is decided per pod (api.go, forPod):
// during a staged rollout two pods with the same cursor get different
// versions, and a cache of finished answers would hand one pod the other's.
//
// A cached answer can be up to keepFor old, so a new version reaches a pod at
// most one window plus one poll after it was written.
type feedCache struct {
	keepFor time.Duration // 0 turns the cache off

	requests, hits atomic.Int64 // for /metrics

	mu      sync.Mutex
	entries map[string]cachedAnswer // by tenant set and cursor
}

type cachedAnswer struct {
	changes []store.Change
	expires time.Time
}

// get returns the answer for key. It calls load, which asks the database,
// only when it has no fresh answer.
func (c *feedCache) get(key string, load func() ([]store.Change, error)) ([]store.Change, error) {
	c.requests.Add(1)
	if c.keepFor == 0 {
		return load()
	}

	// The lock is held while load runs. Requests that arrive together wait
	// here, and all but the first find the answer the first one stored.
	// shortcut: one lock for all keys, so a slow query for one tenant set
	// delays polls for the others; use a lock per key if that shows up.
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && time.Now().Before(e.expires) {
		c.hits.Add(1)
		return e.changes, nil
	}
	changes, err := load()
	if err != nil {
		return nil, err // an error is not remembered: the next request tries again
	}
	// Cursors only move forward, so old keys are never asked for again.
	// Drop the expired ones here or the map would grow with every version.
	now := time.Now()
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
		}
	}
	c.entries[key] = cachedAnswer{changes, now.Add(c.keepFor)}
	return changes, nil
}
