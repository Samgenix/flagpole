// Package store keeps configs and their versions in Postgres, the source of truth.
package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/url"
	"os"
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
	s := &Store{}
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
	if err := insertVersion(ctx, tx, &v); err != nil {
		return v, err
	}
	return v, tx.Commit(ctx)
}

// insertVersion writes v as the next version of its config, creating the
// tenant and config on first use, and fills in v.Seq and v.CreatedAt.
func insertVersion(ctx context.Context, tx pgx.Tx, v *Version) error {
	if _, err := tx.Exec(ctx, `INSERT INTO tenants (name) VALUES ($1) ON CONFLICT DO NOTHING`, v.Tenant); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO configs (tenant, key) VALUES ($1, $2) ON CONFLICT DO NOTHING`, v.Tenant, v.Key); err != nil {
		return err
	}
	return tx.QueryRow(ctx,
		`INSERT INTO versions (tenant, key, schema, value, author) VALUES ($1, $2, $3, $4, $5)
		 RETURNING seq, created_at`,
		v.Tenant, v.Key, []byte(v.Schema), []byte(v.Value), v.Author,
	).Scan(&v.Seq, &v.CreatedAt)
}

// Changes returns every version of the given tenants' configs with a sequence
// number above after, oldest first, and the cursor to pass next time: the last
// sequence number returned, or after itself when nothing changed.
func (s *Store) Changes(ctx context.Context, tenants []string, after int64) ([]Version, int64, error) {
	// shortcut: no page size, so a reader far behind gets everything at once;
	// add a LIMIT when histories grow (new pods start from a snapshot in T9).
	rows, err := s.pool.Query(ctx,
		`SELECT seq, tenant, key, schema, value, author, created_at
		 FROM versions WHERE tenant = ANY($1) AND seq > $2 ORDER BY seq`,
		tenants, after)
	if err != nil {
		return nil, after, err
	}
	defer rows.Close()

	versions := []Version{} // not nil, so it is [] in JSON
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.Seq, &v.Tenant, &v.Key, (*[]byte)(&v.Schema), (*[]byte)(&v.Value), &v.Author, &v.CreatedAt); err != nil {
			return nil, after, err
		}
		versions = append(versions, v)
		after = v.Seq
	}
	return versions, after, rows.Err()
}

// Snapshot returns the latest version of every config, grouped by tenant, and
// the newest sequence number of all. Both come from one statement, so they
// describe the same instant: nothing at or below the cursor is missing.
func (s *Store) Snapshot(ctx context.Context) (map[string][]Version, int64, error) {
	// DISTINCT ON keeps the first row of each (tenant, key) group, and the
	// ORDER BY makes that the one with the highest seq.
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT ON (tenant, key) seq, tenant, key, schema, value, author, created_at,
		        (SELECT max(seq) FROM versions)
		 FROM versions ORDER BY tenant, key, seq DESC`)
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
