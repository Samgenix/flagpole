package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The states of a rollout. While it is active or paused, only the pods in
// its stage get the version. Done: every pod gets it. Rolled back: no pod
// gets it any more, and a newer version has put the old value back.
const (
	Active     = "active"
	Paused     = "paused" // like active, but nothing advances it except a person
	Done       = "done"
	RolledBack = "rolled_back"
)

// Rollout is one version on its way to the pods in stages.
type Rollout struct {
	Seq       int64     `json:"seq"`      // the version being rolled out
	PrevSeq   int64     `json:"prev_seq"` // the version it replaces
	Tenant    string    `json:"tenant"`
	Key       string    `json:"key"`
	Percent   int       `json:"percent"`  // the stage: 1, 10, 50 or 100
	Buckets   int       `json:"buckets"`  // pods whose bucket is below this are in the stage
	State     string    `json:"state"`    // Active, Paused, Done or RolledBack
	StepSeq   int64     `json:"step_seq"` // sequence number of its latest step
	Detail    string    `json:"detail"`   // the last thing that happened to it, in words
	StartedAt time.Time `json:"started_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

var (
	// ErrNoRollout: the config has no rollout in progress.
	ErrNoRollout = errors.New("no rollout of this config is in progress")
	// ErrRolloutChanged: someone else changed the rollout first.
	ErrRolloutChanged = errors.New("the rollout was changed by someone else just now; look at it again")
	// ErrNoVersion: the config has no version with that number.
	ErrNoVersion = errors.New("this config has no such version")
)

const rolloutColumns = `seq, prev_seq, tenant, key, percent, buckets, state, step_seq, detail, started_at, updated_at`

// Rollout returns the rollout in progress for one config, or ErrNoRollout.
func (s *Store) Rollout(ctx context.Context, tenant, key string) (Rollout, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+rolloutColumns+` FROM rollouts WHERE tenant = $1 AND key = $2 AND state IN ('active', 'paused')`,
		tenant, key)
	if err != nil {
		return Rollout{}, err
	}
	r, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Rollout])
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNoRollout
	}
	return r, err
}

// Rollouts returns the rollouts that changed most recently, newest first:
// every one in progress, and the latest that have ended.
func (s *Store) Rollouts(ctx context.Context) ([]Rollout, error) {
	// shortcut: 20 rows, those in progress first, which holds every rollout
	// in progress while fewer than 20 run at once; page it when there are more.
	rows, err := s.pool.Query(ctx,
		`SELECT `+rolloutColumns+` FROM rollouts ORDER BY state IN ('active', 'paused') DESC, step_seq DESC LIMIT 20`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Rollout])
}

// Step moves a rollout in progress to a stage and a state, as one write:
// advancing it, pausing it or ending it as done. r is the rollout as the
// caller read it; if it has changed since, nothing is written and the answer
// is ErrRolloutChanged. path and person go to the audit log.
func (s *Store) Step(ctx context.Context, r Rollout, to Stage, state, person, path string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) // does nothing after a successful Commit

	// A step takes the next number of the version sequence, and the feed's
	// cursor is only safe if those numbers become visible in order. So a
	// step waits its turn behind the same lock as a config write.
	if _, err := tx.Exec(ctx, `LOCK TABLE versions IN EXCLUSIVE MODE`); err != nil {
		return err
	}
	detail := fmt.Sprintf("%d%% of pods, %s, by %s", to.Percent, state, person)
	// "AND step_seq = $6": only if nobody has changed the row since r was
	// read. Two advances sent at once move the rollout one stage, not two.
	tag, err := tx.Exec(ctx,
		`UPDATE rollouts SET percent = $1, buckets = $2, state = $3, detail = $4,
		        step_seq = nextval('version_seq'), updated_at = now()
		 WHERE seq = $5 AND step_seq = $6 AND state IN ('active', 'paused')`,
		to.Percent, to.Buckets, state, detail, r.Seq, r.StepSeq)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrRolloutChanged
	}
	if err := audit(ctx, tx, person, r.Tenant, path, "accepted", fmt.Sprintf("%s: version %d at %s", r.Key, r.Seq, detail)); err != nil {
		return err
	}
	return s.commit(ctx, tx)
}

// Rollback makes an earlier version of a config the current one again, by
// writing a new version that copies it. Nothing is deleted or changed, so
// the history still shows what happened, and the feed delivers the copy to
// every pod like any other new version.
//
// to names the version to return to. With to = 0 the config must have a
// rollout in progress, and the answer is the version that rollout was
// replacing. Either way a rollout in progress ends as rolled back, and its
// version is given to no pod from then on.
func (s *Store) Rollback(ctx context.Context, tenant, key string, to int64, person, path, why string) (Version, error) {
	v := Version{Tenant: tenant, Key: key, Author: person}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return v, err
	}
	defer tx.Rollback(ctx) // does nothing after a successful Commit

	// The same lock as every write: the copy is a new version.
	if _, err := tx.Exec(ctx, `LOCK TABLE versions IN EXCLUSIVE MODE`); err != nil {
		return v, err
	}

	// The rollout in progress, if there is one. withdrawn stays 0 without one.
	var withdrawn, replaced int64
	err = tx.QueryRow(ctx,
		`SELECT seq, prev_seq FROM rollouts WHERE tenant = $1 AND key = $2 AND state IN ('active', 'paused')`,
		tenant, key).Scan(&withdrawn, &replaced)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return v, err
	}
	if to == 0 {
		if withdrawn == 0 {
			return v, ErrNoRollout
		}
		to = replaced
	}

	// tenant and key are part of the WHERE, so an owner of one tenant cannot
	// copy a version out of another.
	err = tx.QueryRow(ctx, `SELECT schema, value FROM versions WHERE seq = $1 AND tenant = $2 AND key = $3`,
		to, tenant, key).Scan((*[]byte)(&v.Schema), (*[]byte)(&v.Value))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNoVersion
	}
	if err != nil {
		return v, err
	}
	if err := insertVersion(ctx, tx, &v, ""); err != nil {
		return v, err
	}

	detail := fmt.Sprintf("%s: version %d restores version %d", key, v.Seq, to)
	if withdrawn != 0 {
		// The copy's number is also the rollout's last step: a pod whose
		// cursor is below it still has to hear that the version is withdrawn.
		if _, err := tx.Exec(ctx,
			`UPDATE rollouts SET state = 'rolled_back', detail = $1, step_seq = $2, updated_at = now() WHERE seq = $3`,
			why, v.Seq, withdrawn); err != nil {
			return v, err
		}
		detail += fmt.Sprintf(" and withdraws version %d (%s)", withdrawn, why)
	}
	if err := audit(ctx, tx, person, tenant, path, "accepted", detail); err != nil {
		return v, err
	}
	return v, s.commit(ctx, tx)
}

// IsOwner reports whether person is one of the tenant's stored owners.
func (s *Store) IsOwner(ctx context.Context, tenant, person string) (bool, error) {
	var owner bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM owners WHERE tenant = $1 AND person = $2)`, tenant, person).Scan(&owner)
	return owner, err
}
