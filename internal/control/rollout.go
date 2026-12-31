package control

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/schema"
	"github.com/Samgenix/flagpole/internal/store"
)

// Stages are the percentages of pods a change passes through on its way to
// all of them.
var Stages = []int{1, 10, 50, 100}

// stageBuckets turns a stage's percentage into the bucket threshold the feed
// compares each pod against. current is the rollout's threshold so far (0 for
// a new rollout); pods are the live pods that subscribe to the tenant.
func stageBuckets(percent, current int, pods []fleet.PodReport) int {
	// 10,000 buckets, so 1% is the first 100 of them. Never below the
	// current threshold: a pod that has the new version keeps it.
	buckets := max(current, percent*fleet.Buckets/100)
	// With a handful of pods, the first 1% of the buckets usually holds no
	// pod at all, and a stage nobody is in would test nothing. So a stage
	// reaches at least as far as the live pod with the lowest bucket.
	if len(pods) > 0 {
		lowest := fleet.Buckets
		for _, p := range pods {
			lowest = min(lowest, fleet.Bucket(p.Pod))
		}
		buckets = max(buckets, lowest+1)
	}
	return buckets
}

// advance moves a rollout to its next stage, or ends it as done when it
// already covers every pod. It is one write; each pod follows at its next poll.
func advance(ctx context.Context, s *store.Store, pods *fleet.Fleet, r store.Rollout, person, path string) error {
	i := slices.Index(Stages, r.Percent)
	if i == len(Stages)-1 {
		return s.Step(ctx, r, store.Stage{Percent: r.Percent, Buckets: r.Buckets}, store.Done, person, path)
	}
	next := Stages[i+1]
	// Advancing a paused rollout also resumes it.
	return s.Step(ctx, r, store.Stage{Percent: next, Buckets: stageBuckets(next, r.Buckets, pods.Live(r.Tenant))}, store.Active, person, path)
}

type rolloutResponse struct {
	Rollout *store.Rollout `json:"rollout,omitempty"` // after advance or pause, when it is still in progress
	Version *store.Version `json:"version,omitempty"` // after rollback: the new version that copies the old one
}

// rolloutAction handles POST /v1/tenants/{tenant}/configs/{key}/{action},
// where action is advance, pause or rollback. person has a valid token.
func rolloutAction(w http.ResponseWriter, r *http.Request, s *store.Store, pods *fleet.Fleet, person string) {
	tenant, key, action := r.PathValue("tenant"), r.PathValue("key"), r.PathValue("action")
	if schema.CheckName(tenant) != nil || schema.CheckName(key) != nil || !slices.Contains([]string{"advance", "pause", "rollback"}, action) {
		http.NotFound(w, r)
		return
	}
	reject := func(status int, reason string) {
		if err := s.RecordRejection(r.Context(), person, tenant, action, reason); err != nil {
			serverError(w, err)
			return
		}
		http.Error(w, reason, status)
	}
	// The same rule as for a change: only the tenant's stored owners.
	owner, err := s.IsOwner(r.Context(), tenant, person)
	if err != nil {
		serverError(w, err)
		return
	}
	if !owner {
		reject(http.StatusForbidden, person+" is not an owner of "+tenant)
		return
	}

	var out rolloutResponse
	switch action {
	case "rollback":
		// ?to=<version> names any earlier version. Without it, the rollout
		// in progress is undone.
		var to int64
		if t := r.URL.Query().Get("to"); t != "" {
			if to, err = strconv.ParseInt(t, 10, 64); err != nil || to <= 0 {
				reject(http.StatusBadRequest, "to: want the number of an earlier version of this config")
				return
			}
		}
		// A rollback goes to every pod at once, not in stages: it restores
		// a value the pods have run before, and it is wanted in a hurry.
		var v store.Version
		v, err = s.Rollback(r.Context(), tenant, key, to, person, "rollback", "rolled back by "+person)
		out.Version = &v
	default:
		var ro store.Rollout
		ro, err = s.Rollout(r.Context(), tenant, key)
		if err == nil && action == "advance" {
			err = advance(r.Context(), s, pods, ro, person, "advance")
		} else if err == nil {
			// Pausing changes the state and nothing else.
			err = s.Step(r.Context(), ro, store.Stage{Percent: ro.Percent, Buckets: ro.Buckets}, store.Paused, person, "pause")
		}
		if err == nil {
			// Read it back for the reply. After the last advance it is done
			// and no longer in progress; the reply then has no rollout.
			ro, err = s.Rollout(r.Context(), tenant, key)
			if err == nil {
				out.Rollout = &ro
			} else if errors.Is(err, store.ErrNoRollout) {
				err = nil
			}
		}
	}

	switch {
	case err == nil:
		writeJSON(w, out)
	case errors.Is(err, store.ErrNoVersion):
		reject(http.StatusNotFound, key+": "+err.Error())
	case errors.Is(err, store.ErrNoRollout), errors.Is(err, store.ErrRolloutChanged):
		// The request is well formed; the state it needs is not there.
		reject(http.StatusConflict, key+": "+err.Error())
	default:
		serverError(w, err)
	}
}
