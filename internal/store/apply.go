package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Config is what a tenant's directory says one config should be.
type Config struct {
	Schema json.RawMessage `json:"schema"`
	Value  json.RawMessage `json:"value"`
}

// AuditEntry is one row of the audit log: who tried to change which tenant,
// when, through which path, and what happened.
type AuditEntry struct {
	ID      int64     `json:"id"`
	At      time.Time `json:"at"`
	Person  string    `json:"person"`
	Tenant  string    `json:"tenant"`
	Path    string    `json:"path"`
	Outcome string    `json:"outcome"` // "accepted" or "rejected"
	Detail  string    `json:"detail"`
}

// ErrNotOwner is returned by Apply when the person may not change the tenant.
var ErrNotOwner = errors.New("not an owner of this tenant")

// Apply makes a tenant match what its directory says, as one transaction:
// either all of it happens or none. It checks that person is an owner, stores
// the owners list, and writes a new version of each config whose schema or
// value differs from its latest version. It returns the versions it wrote;
// applying the same content again writes none. The caller has already checked
// every name and every value against its schema.
func (s *Store) Apply(ctx context.Context, tenant, person string, owners []string, configs map[string]Config) ([]Version, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) // does nothing after a successful Commit

	// The same lock as Put, taken first: versions stay in commit order, and
	// two applies to one tenant cannot both read the old owners.
	if _, err := tx.Exec(ctx, `LOCK TABLE versions IN EXCLUSIVE MODE`); err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `SELECT person FROM owners WHERE tenant = $1 ORDER BY person`, tenant)
	if err != nil {
		return nil, err
	}
	current, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	// The stored owners decide, not the list in the request: otherwise anyone
	// could add their own name and apply. Only a tenant nobody owns yet
	// belongs to the people its first owners list names.
	allowed := current
	if len(current) == 0 {
		allowed = owners
	}
	if !slices.Contains(allowed, person) {
		return nil, ErrNotOwner
	}

	var detail []string // what changed, for the audit log
	wanted := slices.Sorted(slices.Values(owners))
	if !slices.Equal(current, wanted) {
		if _, err := tx.Exec(ctx, `INSERT INTO tenants (name) VALUES ($1) ON CONFLICT DO NOTHING`, tenant); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM owners WHERE tenant = $1`, tenant); err != nil {
			return nil, err
		}
		for _, o := range wanted {
			if _, err := tx.Exec(ctx, `INSERT INTO owners (tenant, person) VALUES ($1, $2)`, tenant, o); err != nil {
				return nil, err
			}
		}
		detail = append(detail, "owners: "+strings.Join(wanted, ", "))
	}

	applied := []Version{}                                  // not nil, so it is [] in JSON
	for _, key := range slices.Sorted(maps.Keys(configs)) { // sorted, so version numbers follow key order
		c := configs[key]
		// jsonb equality ignores key order and spacing, so only a real
		// difference counts as a change.
		var same bool
		err := tx.QueryRow(ctx,
			`SELECT schema = $3::jsonb AND value = $4::jsonb FROM versions
			 WHERE tenant = $1 AND key = $2 ORDER BY seq DESC LIMIT 1`,
			tenant, key, []byte(c.Schema), []byte(c.Value)).Scan(&same)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) { // no rows: the config is new
			return nil, err
		}
		if same {
			continue
		}
		v := Version{Tenant: tenant, Key: key, Schema: c.Schema, Value: c.Value, Author: person}
		if err := insertVersion(ctx, tx, &v); err != nil {
			return nil, err
		}
		applied = append(applied, v)
		detail = append(detail, fmt.Sprintf("%s: version %d", key, v.Seq))
	}

	// The audit row commits with the change it describes. An apply that
	// changed nothing is not a change and is not logged.
	if len(detail) > 0 {
		if err := audit(ctx, tx, person, tenant, "accepted", strings.Join(detail, "; ")); err != nil {
			return nil, err
		}
	}
	return applied, tx.Commit(ctx)
}

// RecordRejection adds a rejected change to the audit log.
func (s *Store) RecordRejection(ctx context.Context, person, tenant, reason string) error {
	return audit(ctx, s.pool, person, tenant, "rejected", reason)
}

// audit inserts one audit row. db is the pool, or a transaction when the row
// must commit together with a change.
func audit(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, person, tenant, outcome, detail string) error {
	_, err := db.Exec(ctx,
		`INSERT INTO audit_log (person, tenant, path, outcome, detail) VALUES ($1, $2, 'apply', $3, $4)`,
		person, tenant, outcome, detail)
	return err
}

// AuditLog returns a tenant's audit entries, oldest first.
func (s *Store) AuditLog(ctx context.Context, tenant string) ([]AuditEntry, error) {
	// shortcut: returns the whole history of the tenant; add paging when a log grows long.
	rows, err := s.pool.Query(ctx,
		`SELECT id, at, person, tenant, path, outcome, detail FROM audit_log WHERE tenant = $1 ORDER BY id`, tenant)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AuditEntry])
}

// SetTokenHash stores the hash of a person's token, replacing any earlier one.
func (s *Store) SetTokenHash(ctx context.Context, person string, hash []byte) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO tokens (person, token_hash) VALUES ($1, $2)
		 ON CONFLICT (person) DO UPDATE SET token_hash = excluded.token_hash`, person, hash)
	return err
}

// TokenHash returns the stored hash of a person's token, or nil when the
// person has none.
func (s *Store) TokenHash(ctx context.Context, person string) ([]byte, error) {
	var hash []byte
	err := s.pool.QueryRow(ctx, `SELECT token_hash FROM tokens WHERE person = $1`, person).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return hash, err
}
