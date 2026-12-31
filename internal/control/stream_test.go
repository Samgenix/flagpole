package control

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
)

// streamAgents makes startAgents start its agents in push mode. `make test`
// runs this package a second time with FLAGPOLE_TEST_STREAM set, so every
// rollout and health gate test here also runs with streaming agents.
var streamAgents = os.Getenv("FLAGPOLE_TEST_STREAM") != ""

// A staged rollout in push mode, with an hour between polls so that only the
// stream can deliver: each step reaches the pods in its stage and no others,
// while their streams stay open, and a rollback reaches every pod.
func TestWithTheStreamEachStepReachesOnlyThePodsInItsStage(t *testing.T) {
	defer func(was bool) { streamAgents = was }(streamAgents)
	streamAgents = true
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout(250))
	files := f.startAgents(8, time.Hour, nil)
	eventually(t, 5*time.Second, "every agent holds the first version", allHold(t, files, "250"))

	// split waits until exactly the agents in the rollout's stage hold the
	// new value and the others the old one, and returns how many are in.
	split := func(what string) int {
		t.Helper()
		r := f.rollout()
		in := 0
		for name := range files {
			if fleet.Bucket(name) < r.Buckets {
				in++
			}
		}
		eventually(t, 2*time.Second, what, func() bool {
			for name, db := range files {
				want := "250"
				if fleet.Bucket(name) < r.Buckets {
					want = "300"
				}
				if v, _ := fileValue(t, db); v != want {
					return false
				}
			}
			return true
		})
		return in
	}

	_, second, _ := f.apply("checkout", alice, timeout(300))
	first := split("at 1% only the agents in the stage hold the new version")
	f.mustAct("advance", alice) // 10%
	f.mustAct("advance", alice) // 50%
	half := split("at 50% only the agents in the stage hold the new version")
	if first == 0 || half <= first || half == len(files) {
		t.Fatalf("%d of %d agents in the first stage and %d at 50%%; this test needs the stage to grow and not reach everyone", first, len(files), half)
	}
	// Time for a pod outside the stage to be given the version, if the
	// stream could do that.
	time.Sleep(200 * time.Millisecond)
	split("still only the agents in the stage")

	if code, raw := f.act("rollback", alice); code != http.StatusOK {
		t.Fatalf("rollback: status %d, body %s", code, raw)
	}
	eventually(t, 2*time.Second, "every agent holds the copy of the old version", func() bool {
		for _, db := range files {
			if v, seq := fileValue(t, db); v != "250" || seq <= second.Applied[0].Seq {
				return false
			}
		}
		return true
	})
}

// Every write wakes every streaming agent at the same moment. A hundred of
// them, each a real agent with its own file, an hour between polls and a
// server that asks the database for every request, must all hold each change
// within five seconds. On the benchmark's 25-pod cluster some changes took
// longer than that; this is the same code without the cluster.
func TestAHundredAgentsWokenAtOnceAllGetTheChange(t *testing.T) {
	defer func(was bool) { streamAgents = was }(streamAgents)
	streamAgents = true
	f := start(t)
	put := func(value string) {
		t.Helper()
		if _, err := f.s.Put(ctx, "checkout", "timeout_ms", json.RawMessage(`{"type":"number"}`), json.RawMessage(value), "test"); err != nil {
			t.Fatal(err)
		}
	}
	put("1")
	files := f.startAgents(100, time.Hour, nil)
	eventually(t, 20*time.Second, "every agent holds the first version", allHold(t, files, "1"))
	slowest := time.Duration(0)
	for i := 2; i <= 11; i++ {
		put(strconv.Itoa(i))
		sent := time.Now()
		eventually(t, 5*time.Second, "all 100 agents hold the change", allHold(t, files, strconv.Itoa(i)))
		slowest = max(slowest, time.Since(sent))
	}
	t.Logf("10 changes, 100 agents: the slowest reached every agent in %v", slowest.Round(time.Millisecond))
}
