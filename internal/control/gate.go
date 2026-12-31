package control

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
)

// HealthReports is how many reports in a row decide a stage, either way:
// that many healthy ones from every pod in the stage move the rollout on,
// that many failed ones from any pod in the stage take it back. Agents poll
// every 10 seconds, so a stage is judged on at least 20 seconds of the
// service running with the new version, and one slow answer from a health
// endpoint changes nothing.
const HealthReports = 3

// gatePerson is the name the audit log and the version history show for
// what the gate did. It is not a person and has no token.
const gatePerson = "health-gate"

// What the gate can decide about one rollout.
const (
	wait     = "wait"
	moveOn   = "advance"
	takeBack = "roll back"
)

// RunGate is the health gate: every interval it looks at each rollout in
// progress and at what the pods have reported, and advances or rolls back by
// itself. It returns when ctx is cancelled.
//
// The gate holds no state of its own. The rollouts are rows in the database
// and the reports are the fleet list the feed keeps, so a gate that starts
// again (a server restart) carries on from what is there.
func RunGate(ctx context.Context, s *store.Store, pods *fleet.Fleet, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// An error is logged and the next tick tries again; it never ends the loop.
			if err := checkRollouts(ctx, s, pods); err != nil && ctx.Err() == nil {
				log.Printf("health gate: %v", err)
			}
		}
	}
}

// checkRollouts is one look: judge every rollout in progress and act on the verdict.
func checkRollouts(ctx context.Context, s *store.Store, pods *fleet.Fleet) error {
	rollouts, err := s.Rollouts(ctx)
	if err != nil {
		return err
	}
	for _, r := range rollouts {
		if r.State != store.Active && r.State != store.Paused {
			continue // ended: nothing left to decide
		}
		verdict, why := judge(r, pods.Live(r.Tenant))
		switch verdict {
		case moveOn:
			// The same write as a person's advance.
			err = advance(ctx, s, pods, r, gatePerson, "gate")
		case takeBack:
			// The same write as a person's rollback: a new version that
			// copies the old one, for every pod at its next poll.
			_, err = s.Rollback(ctx, r.Tenant, r.Key, 0, gatePerson, "gate", "rolled back by the health gate: "+why)
			if err == nil {
				log.Printf("health gate: rolled back %s/%s version %d: %s", r.Tenant, r.Key, r.Seq, why)
			}
		}
		// A person got there first (advanced, paused or rolled back between
		// our read and our write). Their change stands; look again next tick.
		if errors.Is(err, store.ErrRolloutChanged) || errors.Is(err, store.ErrNoRollout) {
			err = nil
		}
		if err != nil {
			return fmt.Errorf("%s/%s: %w", r.Tenant, r.Key, err)
		}
	}
	return nil
}

// judge decides what to do with one rollout from the latest report of each
// live pod that subscribes to its tenant.
func judge(r store.Rollout, live []fleet.PodReport) (verdict, why string) {
	inStage, proven := 0, 0
	for _, p := range live {
		if fleet.Bucket(p.Pod) >= r.Buckets {
			// Not in the stage, so it does not hold the new version, and
			// its health says nothing about it.
			continue
		}
		inStage++
		if p.Cursor < r.StepSeq {
			// In the stage but it has not polled since the latest step, so
			// its counts are about what it held before.
			continue
		}
		// From here on the counts are about the new version: they started
		// from 0 when the pod's cursor moved to this step (fleet.Report).
		if p.Failed >= HealthReports {
			return takeBack, fmt.Sprintf("%s failed %d health checks in a row", p.Pod, p.Failed)
		}
		if p.Healthy >= HealthReports {
			proven++
		}
	}
	// Advance only when every pod in the stage has proven itself, and only
	// an active rollout: a paused one waits for a person, though the check
	// above still protects it. A stage with no pod in it has proven nothing.
	if r.State == store.Active && inStage > 0 && proven == inStage {
		return moveOn, ""
	}
	return wait, ""
}
