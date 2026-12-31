package agent

import (
	"context"
	"database/sql"
	"encoding/json"

	_ "modernc.org/sqlite" // pure Go, so the agent image needs no C compiler
)

// The whole file layout. Clients read it with plain SQL:
//
//	SELECT value FROM configs WHERE tenant = ? AND key = ?
//
// configs holds the latest version of each config; schema and value are JSON
// text. sync_state has exactly one row, the cursor the agent has reached.
const layout = `
CREATE TABLE IF NOT EXISTS configs (
	tenant TEXT    NOT NULL,
	key    TEXT    NOT NULL,
	seq    INTEGER NOT NULL,
	schema TEXT    NOT NULL,
	value  TEXT    NOT NULL,
	PRIMARY KEY (tenant, key)
);
CREATE TABLE IF NOT EXISTS sync_state (
	id     INTEGER PRIMARY KEY CHECK (id = 1),
	cursor INTEGER NOT NULL
);
INSERT OR IGNORE INTO sync_state (id, cursor) VALUES (1, 0);
`

// Store is everything the agent asks of its local store. SQLite is the one
// the client libraries read and the default; Pebble (pebble.go) is the second
// one, kept for the comparison in bench/stores.go.
type Store interface {
	// Apply writes a batch of versions (oldest first, as the feed returns
	// them) and the new cursor in one atomic write: a reader sees all of it
	// or none of it, and a crash cannot leave the cursor ahead of the data.
	// A version older than the one already stored is skipped, so applying a
	// batch twice is harmless.
	Apply(ctx context.Context, versions []Version, cursor int64) error
	// Cursor returns the cursor stored by the last Apply, or 0 for a new store.
	Cursor(ctx context.Context) (int64, error)
	// Value returns a config's latest value, or nil when it is not stored.
	Value(ctx context.Context, tenant, key string) (json.RawMessage, error)
	Close() error
}

// SQLite is the Store in a SQLite file. The connection is embedded so tests
// can also read the file the way a client does, with plain SQL.
type SQLite struct{ *sql.DB }

// Open opens (or creates) the SQLite file in write-ahead-log mode, which lets
// other processes read while the agent writes. The mode is stored in the file,
// so readers do not have to ask for it.
func Open(path string) (SQLite, error) {
	// busy_timeout: wait up to 5s for a lock instead of failing at once.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return SQLite{}, err
	}
	if _, err := db.Exec(layout); err != nil {
		db.Close()
		return SQLite{}, err
	}
	return SQLite{db}, nil
}

// Apply is one transaction.
func (db SQLite) Apply(ctx context.Context, versions []Version, cursor int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // does nothing after a successful Commit

	for _, v := range versions {
		// The WHERE keeps the newest version if a batch is ever applied twice.
		_, err := tx.ExecContext(ctx,
			`INSERT INTO configs (tenant, key, seq, schema, value) VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT (tenant, key) DO UPDATE
			 SET seq = excluded.seq, schema = excluded.schema, value = excluded.value
			 WHERE excluded.seq > configs.seq`,
			v.Tenant, v.Key, v.Seq, string(v.Schema), string(v.Value))
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sync_state SET cursor = ?`, cursor); err != nil {
		return err
	}
	return tx.Commit()
}

func (db SQLite) Cursor(ctx context.Context) (int64, error) {
	var cursor int64
	err := db.QueryRowContext(ctx, `SELECT cursor FROM sync_state`).Scan(&cursor)
	return cursor, err
}

func (db SQLite) Value(ctx context.Context, tenant, key string) (json.RawMessage, error) {
	var value string
	err := db.QueryRowContext(ctx, `SELECT value FROM configs WHERE tenant = ? AND key = ?`, tenant, key).Scan(&value)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return json.RawMessage(value), err
}
