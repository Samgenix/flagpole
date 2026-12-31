package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/agent"
	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
)

// timeout is a request that sets checkout/timeout_ms, owned by alice.
func timeout(ms int) string {
	return fmt.Sprintf(`{"owners":["alice"],"configs":{"timeout_ms":{"schema":{"type":"number"},"value":%d}}}`, ms)
}

// simPod stands in for one agent: it remembers its cursor and the value of
// timeout_ms it was last given, which is what a real agent keeps in its file.
type simPod struct {
	name   string
	cursor int64
	value  string
}

func simPods(n int) []*simPod {
	pods := make([]*simPod, n)
	for i := range pods {
		pods[i] = &simPod{name: fmt.Sprintf("pod-%d", i)}
	}
	return pods
}

// pollAll has every pod poll the feed once, with the function real agents use.
func (f *fixture) pollAll(pods []*simPod) {
	f.t.Helper()
	for _, p := range pods {
		versions, next, err := agent.Fetch(ctx, f.url, p.name, []string{"checkout"}, p.cursor, "")
		if err != nil {
			f.t.Fatal(err)
		}
		for _, v := range versions {
			p.value = string(v.Value)
		}
		p.cursor = next
	}
}

// holding returns the names of the pods whose value is the given one.
func holding(pods []*simPod, value string) map[string]bool {
	names := map[string]bool{}
	for _, p := range pods {
		if p.value == value {
			names[p.name] = true
		}
	}
	return names
}

// rollouts returns GET /v1/rollouts, newest first.
func (f *fixture) rollouts() []api.RolloutStatus {
	f.t.Helper()
	code, raw := f.do("GET", "/v1/rollouts", "", "")
	var out struct {
		Rollouts []api.RolloutStatus `json:"rollouts"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || code != http.StatusOK {
		f.t.Fatalf("GET /v1/rollouts: status %d, body %s, %v", code, raw, err)
	}
	return out.Rollouts
}

// rollout returns the newest rollout, which the test has just started.
func (f *fixture) rollout() api.RolloutStatus {
	f.t.Helper()
	all := f.rollouts()
	if len(all) == 0 {
		f.t.Fatal("no rollout was started")
	}
	return all[0]
}

// act sends advance, pause or rollback for checkout/timeout_ms.
func (f *fixture) act(action, token string) (int, string) {
	f.t.Helper()
	return f.do("POST", "/v1/tenants/checkout/configs/timeout_ms/"+action, token, "")
}

func (f *fixture) mustAct(action, token string) {
	f.t.Helper()
	if code, raw := f.act(action, token); code != http.StatusOK {
		f.t.Fatalf("%s: status %d, body %s", action, code, raw)
	}
}

// The acceptance test of T14: a change goes to about 1%, 10%, 50% and then
// all of 1,000 pods, and a pod that has the new value never loses it.
func TestEachStageAddsPodsAndNeverTakesOneAway(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	pods := simPods(1000)

	// The first version of a config has nothing to replace, so it goes to every pod at once.
	f.apply("checkout", alice, timeout(250))
	f.pollAll(pods)
	if got := len(holding(pods, "250")); got != len(pods) {
		t.Fatalf("%d of %d pods hold the first version, want all", got, len(pods))
	}
	if got := f.rollouts(); len(got) != 0 {
		t.Fatalf("the first version of a config started a rollout: %+v", got)
	}

	// A change to it starts at the first stage.
	if code, out, raw := f.apply("checkout", alice, timeout(300)); code != http.StatusOK || len(out.Staged) != 1 {
		t.Fatalf("staged apply: status %d, body %s; want one staged version", code, raw)
	}
	had := map[string]bool{}
	for _, stage := range []struct{ percent, atLeast, atMost int }{
		{1, 1, 30}, {10, 70, 130}, {50, 450, 550}, {100, 1000, 1000},
	} {
		if r := f.rollout(); r.Percent != stage.percent || r.State != store.Active {
			t.Fatalf("rollout = %d%% %s, want %d%% active", r.Percent, r.State, stage.percent)
		}
		f.pollAll(pods)
		has := holding(pods, "300")
		t.Logf("at %d%%: %d of %d pods hold the new version", stage.percent, len(has), len(pods))
		if len(has) < stage.atLeast || len(has) > stage.atMost {
			t.Errorf("at %d%%: %d of %d pods hold the new version, want %d to %d", stage.percent, len(has), len(pods), stage.atLeast, stage.atMost)
		}
		if got := len(holding(pods, "250")); got != len(pods)-len(has) {
			t.Errorf("at %d%%: %d pods hold the old version, want the other %d", stage.percent, got, len(pods)-len(has))
		}
		for name := range had {
			if !has[name] {
				t.Fatalf("at %d%%: %s had the new version at the stage before and lost it", stage.percent, name)
			}
		}
		// The server's own count, from what the pods reported, agrees once
		// they have polled again holding their new cursor.
		f.pollAll(pods)
		if r := f.rollout(); r.Holding != len(has) || r.Pods != len(pods) {
			t.Errorf("at %d%%: the server counts %d of %d pods on the new version, want %d of %d", stage.percent, r.Holding, r.Pods, len(has), len(pods))
		}
		had = has
		f.mustAct("advance", alice)
	}
	// Advancing from 100% ends the rollout.
	if r := f.rollout(); r.State != store.Done {
		t.Fatalf("after the last advance the rollout is %s, want done", r.State)
	}
	if code, raw := f.act("advance", alice); code != http.StatusConflict {
		t.Errorf("advancing a finished rollout: status %d, body %s; want 409", code, raw)
	}
}

// 1% of five pods is no pod at all. A stage that nobody is in tests nothing,
// so the first stage reaches as far as the pod with the lowest bucket.
func TestWithAFewPodsTheFirstStageStillHasOne(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	pods := simPods(5)
	f.apply("checkout", alice, timeout(250))
	f.pollAll(pods) // the server now knows these five pods

	lowest := pods[0].name
	for _, p := range pods {
		if fleet.Bucket(p.name) < fleet.Bucket(lowest) {
			lowest = p.name
		}
	}
	if fleet.Bucket(lowest) < 100 {
		t.Fatalf("%s is inside the first 1%% anyway; this test needs pods that are not", lowest)
	}

	f.apply("checkout", alice, timeout(300))
	f.pollAll(pods)
	if has := holding(pods, "300"); len(has) != 1 || !has[lowest] {
		t.Fatalf("at the first stage %v hold the new version, want only %s (the lowest bucket, %d)", has, lowest, fleet.Bucket(lowest))
	}
	if r := f.rollout(); r.Percent != 1 || r.Buckets != fleet.Bucket(lowest)+1 {
		t.Errorf("rollout = %d%% with threshold %d, want 1%% widened to %d", r.Percent, r.Buckets, fleet.Bucket(lowest)+1)
	}
}

// fileValue reads timeout_ms from an agent's SQLite file, as a client would.
func fileValue(t *testing.T, db *sql.DB) (value string, seq int64) {
	t.Helper()
	err := db.QueryRow(`SELECT value, seq FROM configs WHERE tenant = 'checkout' AND key = 'timeout_ms'`).Scan(&value, &seq)
	if err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	return value, seq
}

// eventually waits until ok returns true, or fails after within.
func eventually(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("not within %v: %s", within, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// startAgents runs n real agents against the fixture's server, each with its
// own SQLite file, polling every interval.
//
// With healthy set, each agent also has a service to probe: a small HTTP
// server whose health endpoint asks healthy, giving it the pod's name and the
// value of timeout_ms in the pod's file. That is the demo service in
// miniature: it reads its config from the file and reports whether it can
// work with it.
func (f *fixture) startAgents(n int, interval time.Duration, healthy func(pod, value string) bool) map[string]*sql.DB {
	f.t.Helper()
	files := map[string]*sql.DB{}
	for i := range n {
		name := fmt.Sprintf("agent-%d", i)
		db, err := agent.Open(filepath.Join(f.t.TempDir(), "flagpole.db"))
		if err != nil {
			f.t.Fatal(err)
		}
		a := &agent.Agent{Server: f.url, Pod: name, Tenants: []string{"checkout"}, DB: db, Interval: interval, Stream: streamAgents}
		if healthy != nil {
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if value, _ := fileValue(f.t, db.DB); !healthy(name, value) {
					http.Error(w, "cannot work with this config", http.StatusInternalServerError)
				}
			}))
			// Close waits for a probe still being answered, so it must come
			// before the file is closed; cleanups run last-registered first.
			defer f.t.Cleanup(service.Close)
			a.Health = service.URL
		}
		done := make(chan struct{})
		runCtx, cancel := context.WithCancel(ctx)
		go func() { a.Run(runCtx); close(done) }()
		f.t.Cleanup(func() { cancel(); <-done; db.Close() })
		files[name] = db.DB
	}
	return files
}

// With real agents writing real files: a rollback returns every pod to the
// old value within one poll, as a new version that copies the old one.
func TestARollbackReturnsEveryPodToTheOldValueWithinOnePoll(t *testing.T) {
	const interval = 100 * time.Millisecond
	f := start(t)
	alice := f.token("alice")
	_, first, _ := f.apply("checkout", alice, timeout(250))
	files := f.startAgents(8, interval, nil)
	allHold := func(want string) func() bool {
		return func() bool {
			for _, db := range files {
				if v, _ := fileValue(t, db); v != want {
					return false
				}
			}
			return true
		}
	}
	eventually(t, 5*time.Second, "every agent holds the first version", allHold("250"))

	_, second, _ := f.apply("checkout", alice, timeout(300))
	f.mustAct("advance", alice) // 10%
	f.mustAct("advance", alice) // 50%
	r := f.rollout()
	inStage := func(name string) bool { return fleet.Bucket(name) < r.Buckets }
	in := 0
	for name := range files {
		if inStage(name) {
			in++
		}
	}
	if in == 0 || in == len(files) {
		t.Fatalf("%d of %d agents are in the 50%% stage; this test needs some in and some out", in, len(files))
	}
	eventually(t, 5*time.Second, "the agents in the stage hold the new version and the others the old one", func() bool {
		for name, db := range files {
			want := "250"
			if inStage(name) {
				want = "300"
			}
			if v, _ := fileValue(t, db); v != want {
				return false
			}
		}
		return true
	})
	t.Logf("at 50%%: %d of %d agents hold the new version", in, len(files))

	if code, raw := f.act("rollback", alice); code != http.StatusOK {
		t.Fatalf("rollback: status %d, body %s", code, raw)
	}
	rolledBack := time.Now()
	// The old value comes back as a new version, so history only ever grows.
	// Every agent takes it: the ones in the stage to replace the withdrawn
	// version, the others without any change to the value they serve.
	// "Within one poll": two intervals leave room for jitter and a slow machine.
	eventually(t, 2*interval+time.Second, "every agent holds the copy of the old version", func() bool {
		for _, db := range files {
			if v, seq := fileValue(t, db); v != "250" || seq <= second.Applied[0].Seq {
				return false
			}
		}
		return true
	})
	t.Logf("every agent was back on the old value %v after the rollback (poll interval %v)", time.Since(rolledBack).Round(time.Millisecond), interval)

	vs := f.versions("checkout")
	if len(vs) != 3 || string(vs[2].Value) != "250" || vs[2].Author != "alice" {
		t.Fatalf("stored versions: %+v; want a third version by alice that copies the first", vs)
	}
	if r := f.rollout(); r.State != store.RolledBack || r.PrevSeq != first.Applied[0].Seq {
		t.Errorf("rollout = %+v, want rolled_back with the first version as its previous one", r)
	}
	log := f.audit("checkout")
	if last := log[len(log)-1]; last.Path != "rollback" || last.Person != "alice" || last.Outcome != "accepted" {
		t.Errorf("last audit entry = %+v, want an accepted rollback by alice", last)
	}
	// A new pod that asks for everything is not given the withdrawn version last.
	fresh := simPods(1)
	f.pollAll(fresh)
	if fresh[0].value != "250" {
		t.Errorf("a new pod ends up with %s, want 250", fresh[0].value)
	}
}

// The spec's "manual rollback to any earlier version" is the same write: a
// new version that copies the one named.
func TestRollbackToAnyEarlierVersion(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	pods := simPods(3)
	_, first, _ := f.apply("checkout", alice, timeout(250))
	for _, ms := range []int{300, 350} {
		f.apply("checkout", alice, strings.Replace(timeout(ms), `{"owners"`, `{"immediate":true,"owners"`, 1))
	}
	f.pollAll(pods)
	if got := len(holding(pods, "350")); got != 3 {
		t.Fatalf("%d of 3 pods hold 350 after two immediate changes, want all", got)
	}
	if got := f.rollouts(); len(got) != 0 {
		t.Fatalf("an immediate change started a rollout: %+v", got)
	}

	path := fmt.Sprintf("/v1/tenants/checkout/configs/timeout_ms/rollback?to=%d", first.Applied[0].Seq)
	if code, raw := f.do("POST", path, alice, ""); code != http.StatusOK {
		t.Fatalf("rollback to the first version: status %d, body %s", code, raw)
	}
	f.pollAll(pods)
	if got := len(holding(pods, "250")); got != 3 {
		t.Errorf("%d of 3 pods hold 250 after the rollback, want all", got)
	}
	if vs := f.versions("checkout"); len(vs) != 4 {
		t.Errorf("%d versions stored, want 4: the rollback adds one and removes none", len(vs))
	}

	for _, tt := range []struct {
		name, query string
		want        int
	}{
		{"a version that does not exist", "?to=999999", http.StatusNotFound},
		{"something that is not a version", "?to=first", http.StatusBadRequest},
		{"no version named and no rollout in progress", "", http.StatusConflict},
	} {
		if code, raw := f.do("POST", "/v1/tenants/checkout/configs/timeout_ms/rollback"+tt.query, alice, ""); code != tt.want {
			t.Errorf("rollback to %s: status %d, body %s; want %d", tt.name, code, raw, tt.want)
		}
	}
}

func TestAPausedRolloutKeepsItsStageUntilItIsAdvanced(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	pods := simPods(200)
	f.apply("checkout", alice, timeout(250))
	f.pollAll(pods)
	f.apply("checkout", alice, timeout(300))
	f.pollAll(pods)
	before := holding(pods, "300")

	f.mustAct("pause", alice)
	if r := f.rollout(); r.State != store.Paused || r.Percent != 1 {
		t.Fatalf("after pause: %d%% %s, want 1%% paused", r.Percent, r.State)
	}
	f.pollAll(pods)
	if after := holding(pods, "300"); len(after) != len(before) {
		t.Errorf("pausing changed who holds the new version: %d pods before, %d after", len(before), len(after))
	}

	f.mustAct("advance", alice)
	if r := f.rollout(); r.State != store.Active || r.Percent != 10 {
		t.Fatalf("after advancing a paused rollout: %d%% %s, want 10%% active", r.Percent, r.State)
	}
}

func TestOnlyAnOwnerMayAdvancePauseOrRollBack(t *testing.T) {
	f := start(t)
	alice, mallory := f.token("alice"), f.token("mallory")
	f.apply("checkout", alice, timeout(250))
	f.apply("checkout", alice, timeout(300))

	for _, action := range []string{"advance", "pause", "rollback"} {
		if code, _ := f.act(action, ""); code != http.StatusUnauthorized {
			t.Errorf("%s without a token: status %d, want 401", action, code)
		}
		if code, raw := f.act(action, mallory); code != http.StatusForbidden {
			t.Errorf("%s by a non-owner: status %d, body %s; want 403", action, code, raw)
		}
		log := f.audit("checkout")
		if last := log[len(log)-1]; last.Person != "mallory" || last.Path != action || last.Outcome != "rejected" {
			t.Errorf("last audit entry after %s by a non-owner = %+v, want it rejected and logged", action, last)
		}
	}
	if r := f.rollout(); r.State != store.Active || r.Percent != 1 {
		t.Errorf("the rollout is %d%% %s after three refused requests, want it untouched at 1%% active", r.Percent, r.State)
	}
	if code, raw := f.do("POST", "/v1/tenants/checkout/configs/timeout_ms/delete", alice, ""); code != http.StatusNotFound {
		t.Errorf("an action that does not exist: status %d, body %s; want 404", code, raw)
	}
}

// Two rollouts of one config at once would need an order between them, and a
// rollback of the first would undo the second. So the second is refused.
func TestAChangeToAConfigThatIsStillRollingOutIsRefused(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout(250))
	f.apply("checkout", alice, timeout(300))

	code, _, raw := f.apply("checkout", alice, timeout(350))
	if code != http.StatusConflict || !strings.Contains(raw, "timeout_ms") {
		t.Fatalf("a change during a rollout: status %d, body %s; want 409 naming timeout_ms", code, raw)
	}
	if vs := f.versions("checkout"); len(vs) != 2 {
		t.Errorf("%d versions stored, want 2: the refused change wrote nothing", len(vs))
	}
	// Applying what is already rolling out changes nothing and is not an error.
	if code, out, raw := f.apply("checkout", alice, timeout(300)); code != http.StatusOK || out.Unchanged != 1 {
		t.Errorf("the same change again: status %d, body %s; want 200 with one unchanged", code, raw)
	}
}
