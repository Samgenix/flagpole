package control

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
)

// The agents in these tests poll every 50 ms and the gate looks every 20 ms,
// so a rollout that takes minutes on a real fleet takes about a second here.
const (
	gatePoll  = 50 * time.Millisecond
	gateEvery = 20 * time.Millisecond
)

// startGate runs the health gate against the fixture's server until the test ends.
func (f *fixture) startGate() {
	gateCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { RunGate(gateCtx, f.s, f.pods, gateEvery); close(done) }()
	f.t.Cleanup(func() { cancel(); <-done })
}

// allHold reports whether every agent's file holds the value.
func allHold(t *testing.T, files map[string]*sql.DB, want string) func() bool {
	return func() bool {
		for _, db := range files {
			if v, _ := fileValue(t, db); v != want {
				return false
			}
		}
		return true
	}
}

// gateEntries counts the audit entries the gate wrote for checkout.
func (f *fixture) gateEntries() int {
	n := 0
	for _, e := range f.audit("checkout") {
		if e.Path == "gate" && e.Person == gatePerson && e.Outcome == "accepted" {
			n++
		}
	}
	return n
}

// The task's main case: a config that passes validation but breaks the
// service. The pods of the first stage report unhealthy, and the server takes
// the change back by itself before any other pod has seen it.
func TestABadConfigStopsAtTheFirstStageAndIsRolledBack(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout(250))

	// A timeout of 0 is a valid number, and no request can finish in it.
	var sawBad sync.Map // the pods whose service ever read the bad value
	files := f.startAgents(8, gatePoll, func(pod, value string) bool {
		if value == "0" {
			sawBad.Store(pod, true)
			return false
		}
		return true
	})
	eventually(t, 5*time.Second, "every agent holds the first version", allHold(t, files, "250"))
	f.startGate()

	_, bad, _ := f.apply("checkout", alice, timeout(0))
	firstStage := f.rollout().Buckets
	started := time.Now()
	eventually(t, 10*time.Second, "the gate rolls the bad version back", func() bool {
		return f.rollout().State == store.RolledBack
	})
	t.Logf("rolled back %v after the apply (poll interval %v, %d failed reports in a row needed)",
		time.Since(started).Round(time.Millisecond), gatePoll, HealthReports)

	r := f.rollout()
	if r.Percent != 1 || r.Buckets != firstStage {
		t.Errorf("rollout ended at %d%% with threshold %d, want it never to have left the first stage (1%%, %d)", r.Percent, r.Buckets, firstStage)
	}
	// Every pod is back on the old value, as a newer version than the bad one.
	eventually(t, 5*time.Second, "every agent holds the copy of the old version", func() bool {
		for _, db := range files {
			if v, seq := fileValue(t, db); v != "250" || seq <= bad.Applied[0].Seq {
				return false
			}
		}
		return true
	})
	reached := 0
	sawBad.Range(func(pod, _ any) bool {
		reached++
		if fleet.Bucket(pod.(string)) >= firstStage {
			t.Errorf("%s read the bad value but is not in the first stage", pod)
		}
		return true
	})
	if reached == 0 || reached == len(files) {
		t.Errorf("the bad value reached %d of %d pods, want some and not all", reached, len(files))
	}
	t.Logf("the bad value reached %d of %d pods", reached, len(files))

	// The record says who did it: the gate, not a person.
	vs := f.versions("checkout")
	if last := vs[len(vs)-1]; len(vs) != 3 || string(last.Value) != "250" || last.Author != gatePerson {
		t.Errorf("stored versions: %+v; want a third version by %s that copies the first", vs, gatePerson)
	}
	if f.gateEntries() != 1 {
		t.Errorf("the gate wrote %d audit entries, want 1 (the rollback): %+v", f.gateEntries(), f.audit("checkout"))
	}
}

// The other half: while every pod in the stage keeps reporting healthy, the
// gate moves the rollout on, stage by stage, and nobody has to type advance.
func TestAHealthyRolloutReachesEveryPodByItself(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout(250))
	files := f.startAgents(8, gatePoll, func(pod, value string) bool { return true })
	eventually(t, 5*time.Second, "every agent holds the first version", allHold(t, files, "250"))
	f.startGate()

	f.apply("checkout", alice, timeout(300))
	started := time.Now()
	eventually(t, 20*time.Second, "the rollout is done", func() bool { return f.rollout().State == store.Done })
	t.Logf("done %v after the apply (poll interval %v, %d healthy reports in a row needed at each stage)",
		time.Since(started).Round(time.Millisecond), gatePoll, HealthReports)
	eventually(t, 5*time.Second, "every agent holds the new version", allHold(t, files, "300"))

	if vs := f.versions("checkout"); len(vs) != 2 {
		t.Errorf("stored versions: %+v; want two, with no rollback", vs)
	}
	// 1% to 10%, to 50%, to 100%, and done.
	if n := f.gateEntries(); n != len(Stages) {
		t.Errorf("the gate wrote %d audit entries, want %d: %+v", n, len(Stages), f.audit("checkout"))
	}
}

// One bad answer from a health endpoint is not a broken config: a service
// can be slow for a moment. Each pod here fails exactly one probe after it
// has the new value, and the rollout must still finish.
func TestOneFailedProbeAloneDoesNotRollBack(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout(250))

	var mu sync.Mutex
	failed := map[string]bool{} // the pods that have had their one failure
	files := f.startAgents(8, gatePoll, func(pod, value string) bool {
		mu.Lock()
		defer mu.Unlock()
		if value == "300" && !failed[pod] {
			failed[pod] = true
			return false
		}
		return true
	})
	eventually(t, 5*time.Second, "every agent holds the first version", allHold(t, files, "250"))
	f.startGate()

	f.apply("checkout", alice, timeout(300))
	eventually(t, 20*time.Second, "the rollout is done", func() bool { return f.rollout().State == store.Done })
	eventually(t, 5*time.Second, "every agent holds the new version", allHold(t, files, "300"))
	// Checked only after every pod has had time to probe with the new value.
	eventually(t, 5*time.Second, "every pod has failed its one probe", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(failed) == len(files)
	})
	if vs := f.versions("checkout"); len(vs) != 2 {
		t.Errorf("stored versions: %+v; want two, with no rollback", vs)
	}
}

// Pausing means "a person decides from here". The gate leaves a paused
// rollout at its stage however healthy the pods are.
func TestTheGateDoesNotAdvanceAPausedRollout(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout(250))
	files := f.startAgents(8, gatePoll, func(pod, value string) bool { return true })
	eventually(t, 5*time.Second, "every agent holds the first version", allHold(t, files, "250"))

	f.apply("checkout", alice, timeout(300))
	f.mustAct("pause", alice)
	paused := f.rollout()
	f.startGate()

	// Wait until the gate has what it would need to advance: every pod in
	// the stage holds the version and has reported healthy often enough.
	eventually(t, 5*time.Second, "the pods in the stage have reported healthy", func() bool {
		in := 0
		for _, p := range f.pods.Live("checkout") {
			if fleet.Bucket(p.Pod) >= paused.Buckets {
				continue
			}
			if p.Cursor < paused.StepSeq || p.Healthy < HealthReports {
				return false
			}
			in++
		}
		return in > 0
	})
	time.Sleep(5 * gateEvery) // several looks by the gate
	if r := f.rollout(); r.State != store.Paused || r.Percent != 1 || r.StepSeq != paused.StepSeq {
		t.Errorf("rollout = %+v, want it still paused at 1%%", r)
	}
}
