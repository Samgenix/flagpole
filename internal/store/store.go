// Package store keeps configs and their versions in Postgres, the source of truth.
package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

type Store struct {
	pool    *pgxpool.Pool
	queries atomic.Int64 // SQL statements sent so far

	// For the change stream (package api), see Changed.
	mu      sync.Mutex
	writes  int64         // writes committed by this process so far
	changed chan struct{} // closed at the next one
}

// Changed returns how many writes this store has committed, and a channel
// that is closed when the next one commits. A write is anything the change
// feed can show: a new version or a step of a rollout.
// shortcut: this process's own writes only, so with several server replicas a
// stream would miss the writes made through another; use Postgres
// LISTEN/NOTIFY before running more than one. Agents still poll, so a missed
// write arrives one poll late and is never lost.
func (s *Store) Changed() (int64, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writes, s.changed
}

// commit ends a write, and tells whoever waits on Changed once it is visible
// to readers.
func (s *Store) commit(ctx context.Context, tx pgx.Tx) error {
	err := tx.Commit(ctx)
	if err == nil {
		s.mu.Lock()
		s.writes++
		close(s.changed)
		s.changed = make(chan struct{})
		s.mu.Unlock()
	}
	return err
}

// Queries returns how many SQL statements this store has sent to Postgres.
// The count comes from the driver, so nothing can query without being counted.
func (s *Store) Queries() int64 { return s.queries.Load() }

// The two methods below make Store a pgx "tracer": the driver calls
// TraceQueryStart before every statement it sends.
func (s *Store) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	s.queries.Add(1)
	return ctx
}

func (s *Store) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Version is one immutable value of one config. Seq comes from a single
// sequence shared by all configs, so it also orders versions across configs.
type Version struct {
	Seq       int64           `json:"seq"`
	Tenant    string          `json:"tenant"`
	Key       string          `json:"key"`
	Schema    json.RawMessage `json:"schema"`
	Value     json.RawMessage `json:"value"`
	Author    string          `json:"author"`
	CreatedAt time.Time       `json:"created_at"`
}

// URL is the Postgres address: DATABASE_URL if set, otherwise the database
// from docker-compose.yml.
func URL() string {
	if u := os.Getenv("DATABASE_URL"); u != "" {
		return u
	}
	password := os.Getenv("POSTGRES_PASSWORD")
	if password == "" {
		password = "flagpole-dev" // the dev default in docker-compose.yml
	}
	return "postgres://flagpole:" + url.QueryEscape(password) + "@127.0.0.1:5433/flagpole"
}

// Open connects and creates the tables if they are missing.
func Open(ctx context.Context, url string) (*Store, error) {
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	s := &Store{changed: make(chan struct{})}
	config.ConnConfig.Tracer = s // count every statement, see Queries
	if s.pool, err = pgxpool.NewWithConfig(ctx, config); err != nil {
		return nil, err
	}
	if _, err := s.pool.Exec(ctx, schemaSQL); err != nil {
		s.pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() { s.pool.Close() }

// Put stores a new version of a config, creating the tenant and config on
// first use. The caller has already checked value against schema.
func (s *Store) Put(ctx context.Context, tenant, key string, schema, value json.RawMessage, author string) (Version, error) {
	v := Version{Tenant: tenant, Key: key, Schema: schema, Value: value, Author: author}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return v, err
	}
	defer tx.Rollback(ctx) // does nothing after a successful Commit

	// One writer at a time, held until commit, so versions become visible in
	// sequence order. Without it a writer can take number 5, be overtaken by a
	// writer that commits 6, and a reader whose cursor is already 6 never sees 5.
	// Plain reads are not blocked.
	if _, err := tx.Exec(ctx, `LOCK TABLE versions IN EXCLUSIVE MODE`); err != nil {
		return v, err
	}
	if err := insertVersion(ctx, tx, &v, ""); err != nil {
		return v, err
	}
	return v, s.commit(ctx, tx)
}

// insertVersion writes v as the next version of its config, creating the
// tenant and config on first use, and fills in v.Seq and v.CreatedAt.
// override is the reason when the version is an emergency override, and ""
// for every other version: a new version always replaces the mark.
func insertVersion(ctx context.Context, tx pgx.Tx, v *Version, override string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO tenants (name) VALUES ($1) ON CONFLICT DO NOTHING`, v.Tenant); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO configs (tenant, key, override) VALUES ($1, $2, $3)
		 ON CONFLICT (tenant, key) DO UPDATE SET override = excluded.override`, v.Tenant, v.Key, override); err != nil {
		return err
	}
	return tx.QueryRow(ctx,
		`INSERT INTO versions (tenant, key, schema, value, author) VALUES ($1, $2, $3, $4, $5)
		 RETURNING seq, created_at`,
		v.Tenant, v.Key, []byte(v.Schema), []byte(v.Value), v.Author,
	).Scan(&v.Seq, &v.CreatedAt)
}

// Change is one row of the feed before it is decided for a pod: a version,
// and where its rollout stands if it is going out in stages.
type Change struct {
	Version
	Rollout string // the rollout's state; "" for a version that went to every pod at once
	Buckets int    // while the rollout is in progress: pods whose bucket is below this get the version
	StepSeq int64  // the sequence number of the rollout's latest step; 0 without a rollout
}

// Changes returns what happened to the given tenants' configs after the
// cursor, oldest first: every version with a higher sequence number, and
// every version whose rollout has taken a step since. The answer is the same
// for every pod that asks with this cursor; which of the versions a pod is
// given is decided afterwards, per pod, in package api.
func (s *Store) Changes(ctx context.Context, tenants []string, after int64) ([]Change, error) {
	// A rollout step has its own sequence number (rollouts.step_seq). A pod
	// that joins a stage has often moved its cursor past the version itself
	// (later versions of other configs took it there), so "seq > after"
	// alone would never show it that version. The step's number does.
	// shortcut: no page size, so a reader far behind gets everything at once;
	// add a LIMIT when histories grow (new pods start from a snapshot).
	rows, err := s.pool.Query(ctx,
		`SELECT v.seq, v.tenant, v.key, v.schema, v.value, v.author, v.created_at,
		        coalesce(r.state, ''), coalesce(r.buckets, 0), coalesce(r.step_seq, 0)
		 FROM versions v LEFT JOIN rollouts r ON r.seq = v.seq
		 WHERE v.tenant = ANY($1) AND (v.seq > $2 OR r.step_seq > $2)
		 ORDER BY v.seq`,
		tenants, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	changes := []Change{}
	for rows.Next() {
		var c Change
		if err := rows.Scan(&c.Seq, &c.Tenant, &c.Key, (*[]byte)(&c.Schema), (*[]byte)(&c.Value), &c.Author, &c.CreatedAt,
			&c.Rollout, &c.Buckets, &c.StepSeq); err != nil {
			return nil, err
		}
		changes = append(changes, c)
	}
	return changes, rows.Err()
}

// Snapshot returns the latest version of every config that every pod should
// hold, grouped by tenant, and the cursor to continue from. Both come from
// one statement, so they describe the same instant: nothing at or below the
// cursor is missing.
//
// A version that is still rolling out is left out: a snapshot is the same
// file for every pod, and only the feed knows which pods are in the stage.
// The cursor then stops just before the oldest such version, so a new pod's
// first poll asks the feed about it.
func (s *Store) Snapshot(ctx context.Context) (map[string][]Version, int64, error) {
	// DISTINCT ON keeps the first row of each (tenant, key) group, and the
	// ORDER BY makes that the one with the highest seq.
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT ON (tenant, key) seq, tenant, key, schema, value, author, created_at,
		        coalesce((SELECT min(seq) - 1 FROM rollouts WHERE state IN ('active', 'paused')),
		                 (SELECT max(seq) FROM versions))
		 FROM versions v
		 WHERE NOT EXISTS (SELECT 1 FROM rollouts r WHERE r.seq = v.seq AND r.state IN ('active', 'paused'))
		 ORDER BY tenant, key, seq DESC`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	byTenant := map[string][]Version{}
	var cursor int64 // stays 0 when there are no versions at all
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.Seq, &v.Tenant, &v.Key, (*[]byte)(&v.Schema), (*[]byte)(&v.Value), &v.Author, &v.CreatedAt, &cursor); err != nil {
			return nil, 0, err
		}
		byTenant[v.Tenant] = append(byTenant[v.Tenant], v)
	}
	return byTenant, cursor, rows.Err()
}

// Flags returns the latest version of every config that is currently a flag
// or an experiment, sorted by tenant and key. The status page shows it.
func (s *Store) Flags(ctx context.Context) ([]Version, error) {
	// The inner query picks the latest version of each config, as Snapshot
	// does; the type is checked after that, so a config that used to be a
	// flag and no longer is one is left out.
	// shortcut: reads the latest version of every config on each call; add an
	// index on the type, or cache the answer, when there are many configs.
	rows, err := s.pool.Query(ctx,
		`SELECT seq, tenant, key, schema, value, author, created_at FROM (
		   SELECT DISTINCT ON (tenant, key) * FROM versions ORDER BY tenant, key, seq DESC
		 ) AS latest
		 WHERE schema->>'type' IN ('flag', 'experiment') ORDER BY tenant, key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	flags := []Version{} // not nil, so it is [] in JSON
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.Seq, &v.Tenant, &v.Key, (*[]byte)(&v.Schema), (*[]byte)(&v.Value), &v.Author, &v.CreatedAt); err != nil {
			return nil, err
		}
		flags = append(flags, v)
	}
	return flags, rows.Err()
}

// ConfigState is a config at its latest version.
type ConfigState struct {
	Version
	Override string `json:"override"` // the reason, while the value comes from an emergency override; "" otherwise
}

// Configs returns the latest version of every config, sorted by tenant and
// key, and whether it is overridden. The portal shows it.
func (s *Store) Configs(ctx context.Context) ([]ConfigState, error) {
	// shortcut: reads the latest version of every config on each call, like
	// Flags; cache the answer when there are many configs.
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT ON (v.tenant, v.key) v.seq, v.tenant, v.key, v.schema, v.value, v.author, v.created_at, c.override
		 FROM versions v JOIN configs c ON c.tenant = v.tenant AND c.key = v.key
		 ORDER BY v.tenant, v.key, v.seq DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	configs := []ConfigState{} // not nil, so it is [] in JSON
	for rows.Next() {
		var c ConfigState
		if err := rows.Scan(&c.Seq, &c.Tenant, &c.Key, (*[]byte)(&c.Schema), (*[]byte)(&c.Value), &c.Author, &c.CreatedAt, &c.Override); err != nil {
			return nil, err
		}
		configs = append(configs, c)
	}
	return configs, rows.Err()
}

// History returns every version of one config, newest first, each with the
// state of its rollout as in Change ("" when it went to every pod at once).
// A config that does not exist has no versions.
func (s *Store) History(ctx context.Context, tenant, key string) ([]Change, error) {
	// shortcut: the whole history at once; page it when configs have hundreds of versions.
	rows, err := s.pool.Query(ctx,
		`SELECT v.seq, v.tenant, v.key, v.schema, v.value, v.author, v.created_at, coalesce(r.state, '')
		 FROM versions v LEFT JOIN rollouts r ON r.seq = v.seq
		 WHERE v.tenant = $1 AND v.key = $2 ORDER BY v.seq DESC`, tenant, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	history := []Change{}
	for rows.Next() {
		var c Change
		if err := rows.Scan(&c.Seq, &c.Tenant, &c.Key, (*[]byte)(&c.Schema), (*[]byte)(&c.Value), &c.Author, &c.CreatedAt, &c.Rollout); err != nil {
			return nil, err
		}
		history = append(history, c)
	}
	return history, rows.Err()
}
