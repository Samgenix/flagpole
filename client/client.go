// Package client reads the configs that the flagpole agent keeps in a SQLite
// file beside the service. Values are held in memory, so a getter is a map
// lookup with no disk or network access, and are loaded again when the agent
// changes the file.
package client

import (
	"database/sql"
	"encoding/json"
	"log"
	"sync"
	"time"

	_ "modernc.org/sqlite" // the same pure-Go driver the agent uses
)

// RefreshInterval is how often the client checks whether the file changed.
const RefreshInterval = time.Second

type Client struct {
	db   *sql.DB
	stop chan struct{} // closed by Close
	done chan struct{} // closed when the refresh loop has ended

	mu     sync.RWMutex
	values map[[2]string]json.RawMessage // {tenant, key} -> the value as JSON
}

// Open reads every config in the agent's file and starts watching it for
// changes. It fails if the file is not there yet; in a pod the agent creates
// it before the service container starts.
func Open(path string) (*Client, error) {
	return open(path, RefreshInterval)
}

func open(path string, every time.Duration) (*Client, error) {
	// mode=ro: the client never writes. busy_timeout: wait for a lock, do not fail at once.
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	// SQLite counts changes per connection (see changed), so keep exactly one.
	db.SetMaxOpenConns(1)

	c := &Client{db: db, stop: make(chan struct{}), done: make(chan struct{})}
	version, err := c.load()
	if err != nil {
		db.Close()
		return nil, err
	}
	go c.refresh(version, every)
	return c, nil
}

// Close stops watching the file. The getters keep answering from memory.
func (c *Client) Close() error {
	close(c.stop)
	<-c.done
	return c.db.Close()
}

// load replaces the in-memory values with the file's contents and returns the
// file's change counter as it was just before reading.
func (c *Client) load() (int64, error) {
	// PRAGMA data_version is a number SQLite changes whenever another
	// connection (here: the agent) commits a write to the file.
	var version int64
	if err := c.db.QueryRow(`PRAGMA data_version`).Scan(&version); err != nil {
		return 0, err
	}
	rows, err := c.db.Query(`SELECT tenant, key, value FROM configs`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	values := map[[2]string]json.RawMessage{}
	for rows.Next() {
		var tenant, key, value string
		if err := rows.Scan(&tenant, &key, &value); err != nil {
			return 0, err
		}
		values[[2]string{tenant, key}] = json.RawMessage(value)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	c.mu.Lock()
	c.values = values
	c.mu.Unlock()
	return version, nil
}

// refresh loads the file again each time its change counter moves.
func (c *Client) refresh(seen int64, every time.Duration) {
	defer close(c.done)
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-ticker.C:
		}
		var now int64
		err := c.db.QueryRow(`PRAGMA data_version`).Scan(&now)
		if err == nil && now != seen {
			seen, err = c.load()
		}
		if err != nil {
			// The values in memory are still the last good ones; try again next tick.
			log.Printf("flagpole client: reading the file failed, keeping the cached values: %v", err)
		}
	}
}

// get returns the config decoded as T, or def when the config is missing or
// is not a T.
func get[T any](c *Client, tenant, key string, def T) T {
	c.mu.RLock()
	raw, ok := c.values[[2]string{tenant, key}]
	c.mu.RUnlock()

	var v T
	if !ok || json.Unmarshal(raw, &v) != nil {
		return def
	}
	return v
}

// Bool returns a boolean config, or def if it is missing or not a boolean.
func (c *Client) Bool(tenant, key string, def bool) bool { return get(c, tenant, key, def) }

// Number returns a number config, or def if it is missing or not a number.
func (c *Client) Number(tenant, key string, def float64) float64 { return get(c, tenant, key, def) }

// String returns a string config, or def if it is missing or not a string.
func (c *Client) String(tenant, key string, def string) string { return get(c, tenant, key, def) }

// JSON returns a config of any type as raw JSON for the caller to decode, or
// def if it is missing.
func (c *Client) JSON(tenant, key string, def json.RawMessage) json.RawMessage {
	return get(c, tenant, key, def)
}
