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

// ErrRolloutInProgress is returned by Apply for a change to a config whose
// last change is still rolling out.
var ErrRolloutInProgress = errors.New("a rollout of this config is in progress; advance it to the end or roll it back first")

// ErrVersionChanged is returned by Apply for an override of a config that
// got a newer version after the caller looked at it.
var ErrVersionChanged = errors.New("this config was changed by someone else just now; look at it again")

// Override makes Apply an emergency override: one person changing one
// config's value outside Git. The owners list is left as it is, the audit
// entry's path is "override" and carries the reason, and the config is
// marked as overridden until a later version or apply replaces the mark.
type Override struct {
	Reason string
	From   int64 // the version whose schema the caller checked the value against
}

// Stage is how far a rollout has got: its percentage, and the bucket
// threshold that stands for it. Pods whose bucket is below Buckets get the
// new version. The zero Stage means "no stages".
type Stage struct {
	Percent int
	Buckets int
}

// Apply makes a tenant match what its directory says, as one transaction:
// either all of it happens or none. It checks that person is an owner, stores
// the owners list, and writes a new version of each config whose schema or
// value differs from its latest version. It returns the versions it wrote;
// applying the same content again writes none. The caller has already checked
// every name and every value against its schema.
//
// A new version of a config that already had one starts a rollout at first,
// and is delivered only to the pods in that stage; staged lists those
// versions. The first version of a config replaces nothing, so there is
// nothing to protect or to go back to, and it goes to every pod at once.
// The zero Stage delivers every version at once.
//
// o is nil except for an emergency override; see Override.
func (s *Store) Apply(ctx context.Context, tenant, person string, owners []string, configs map[string]Config, first Stage, o *Override) (applied []Version, staged []int64, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx) // does nothing after a successful Commit

	// The same lock as Put, taken first: versions stay in commit order, and
	// two applies to one tenant cannot both read the old owners.
	if _, err := tx.Exec(ctx, `LOCK TABLE versions IN EXCLUSIVE MODE`); err != nil {
		return nil, nil, err
	}

	rows, err := tx.Query(ctx, `SELECT person FROM owners WHERE tenant = $1 ORDER BY person`, tenant)
	if err != nil {
		return nil, nil, err
	}
	current, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	// The stored owners decide, not the list in the request: otherwise anyone
	// could add their own name and apply. Only a tenant nobody owns yet
	// belongs to the people its first owners list names.
	allowed := current
	if len(current) == 0 {
		allowed = owners
	}
	if !slices.Contains(allowed, person) {
		return nil, nil, ErrNotOwner
	}

	path, reason := "apply", ""
	if o != nil {
		path, reason = "override", o.Reason
	}
	var detail []string // what changed, for the audit log
	wanted := slices.Sorted(slices.Values(owners))
	// An override names no owners and changes none.
	if o == nil && !slices.Equal(current, wanted) {
		if _, err := tx.Exec(ctx, `INSERT INTO tenants (name) VALUES ($1) ON CONFLICT DO NOTHING`, tenant); err != nil {
			return nil, nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM owners WHERE tenant = $1`, tenant); err != nil {
			return nil, nil, err
		}
		for _, o := range wanted {
			if _, err := tx.Exec(ctx, `INSERT INTO owners (tenant, person) VALUES ($1, $2)`, tenant, o); err != nil {
				return nil, nil, err
			}
		}
		detail = append(detail, "owners: "+strings.Join(wanted, ", "))
	}

	applied, staged = []Version{}, []int64{}                // not nil, so they are [] in JSON
	for _, key := range slices.Sorted(maps.Keys(configs)) { // sorted, so version numbers follow key order
		c := configs[key]
		// jsonb equality ignores key order and spacing, so only a real
		// difference counts as a change.
		var same bool
		var prev int64 // the config's latest version; stays 0 for a new config
		err := tx.QueryRow(ctx,
			`SELECT seq, schema = $3::jsonb AND value = $4::jsonb FROM versions
			 WHERE tenant = $1 AND key = $2 ORDER BY seq DESC LIMIT 1`,
			tenant, key, []byte(c.Schema), []byte(c.Value)).Scan(&prev, &same)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) { // no rows: the config is new
			return nil, nil, err
		}
		if o != nil && prev != o.From {
			return nil, nil, fmt.Errorf("config %q: %w", key, ErrVersionChanged)
		}
		if same {
			// Git now says what the override said: the mark goes, and no
			// new version is needed.
			tag, err := tx.Exec(ctx, `UPDATE configs SET override = '' WHERE tenant = $1 AND key = $2 AND override <> ''`, tenant, key)
			if err != nil {
				return nil, nil, err
			}
			if tag.RowsAffected() > 0 {
				detail = append(detail, fmt.Sprintf("%s: agrees with the override in version %d, which is no longer marked", key, prev))
			}
			continue
		}
		// One rollout per config at a time: a second one on top would have
		// to be ordered against the first, and rolling the first back would
		// silently undo the second.
		var busy bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM rollouts WHERE tenant = $1 AND key = $2 AND state IN ('active', 'paused'))`,
			tenant, key).Scan(&busy); err != nil {
			return nil, nil, err
		}
		if busy {
			return nil, nil, fmt.Errorf("config %q: %w", key, ErrRolloutInProgress)
		}
		v := Version{Tenant: tenant, Key: key, Schema: c.Schema, Value: c.Value, Author: person}
		if err := insertVersion(ctx, tx, &v, reason); err != nil {
			return nil, nil, err
		}
		applied = append(applied, v)
		if o != nil {
			detail = append(detail, fmt.Sprintf("%s: version %d overrides version %d for every pod at once (%s)", key, v.Seq, prev, reason))
			continue
		}
		if prev == 0 || first == (Stage{}) {
			detail = append(detail, fmt.Sprintf("%s: version %d", key, v.Seq))
			continue
		}
		// The rollout's first step is the version itself, so its step
		// number is the version's own sequence number.
		if _, err := tx.Exec(ctx,
			`INSERT INTO rollouts (seq, prev_seq, tenant, key, percent, buckets, state, step_seq, detail)
			 VALUES ($1, $2, $3, $4, $5, $6, 'active', $1, $7)`,
			v.Seq, prev, tenant, key, first.Percent, first.Buckets, "started by "+person); err != nil {
			return nil, nil, err
		}
		staged = append(staged, v.Seq)
		detail = append(detail, fmt.Sprintf("%s: version %d, rolling out from %d%% of pods", key, v.Seq, first.Percent))
	}

	// The audit row commits with the change it describes. An apply that
	// changed nothing is not a change and is not logged.
	if len(detail) > 0 {
		if err := audit(ctx, tx, person, tenant, path, "accepted", strings.Join(detail, "; ")); err != nil {
			return nil, nil, err
		}
	}
	return applied, staged, s.commit(ctx, tx)
}

// RecordRejection adds a rejected change to the audit log. path is how it
// arrived: "apply", "override", "advance", "pause" or "rollback".
func (s *Store) RecordRejection(ctx context.Context, person, tenant, path, reason string) error {
	return audit(ctx, s.pool, person, tenant, path, "rejected", reason)
}

// audit inserts one audit row. db is the pool, or a transaction when the row
// must commit together with a change.
func audit(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, person, tenant, path, outcome, detail string) error {
	_, err := db.Exec(ctx,
		`INSERT INTO audit_log (person, tenant, path, outcome, detail) VALUES ($1, $2, $3, $4, $5)`,
		person, tenant, path, outcome, detail)
	return err
}

// AuditLog returns a tenant's audit entries, oldest first; every tenant's
// when tenant is "".
func (s *Store) AuditLog(ctx context.Context, tenant string) ([]AuditEntry, error) {
	// shortcut: returns the whole history; add paging when a log grows long.
	rows, err := s.pool.Query(ctx,
		`SELECT id, at, person, tenant, path, outcome, detail FROM audit_log WHERE $1 = '' OR tenant = $1 ORDER BY id`, tenant)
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
