package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Samgenix/flagpole/internal/control"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// flagpole runs the command with the given arguments and token.
func flagpole(t *testing.T, token string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Setenv("FLAGPOLE_TOKEN", token)
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// withTimeout returns a copy of testdata/good with checkout/timeout_ms set to ms.
func withTimeout(t *testing.T, ms string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/good")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "checkout", "timeout_ms.yaml"), []byte("schema:\n  type: number\nvalue: "+ms+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAdvancePauseAndRollback(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	srv := httptest.NewServer(control.Handler(s, fleet.New()))
	defer srv.Close()
	alice, err := control.NewToken(ctx, s, "alice")
	if err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		r, err := s.Rollout(ctx, "checkout", "timeout_ms")
		if err == store.ErrNoRollout {
			return "none"
		}
		if err != nil {
			t.Fatal(err)
		}
		return r.State
	}
	expect := func(what string, wantCode int, wantOut string, args ...string) {
		t.Helper()
		code, stdout, stderr := flagpole(t, alice, args...)
		if code != wantCode || !strings.Contains(stdout+stderr, wantOut) {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q; want exit %d and %q", what, code, stdout, stderr, wantCode, wantOut)
		}
	}

	// New configs go to every pod at once; a change to one starts at 1%.
	expect("first apply", 0, "2 applied", "apply", "-server", srv.URL, "testdata/good")
	expect("a change", 0, "going to 1% of pods first", "apply", "-server", srv.URL, withTimeout(t, "300"))

	expect("advance", 0, "checkout/timeout_ms: version 3 is now at 10% of pods", "advance", "-server", srv.URL, "checkout", "timeout_ms")
	expect("pause", 0, "paused at 10% of pods", "pause", "-server", srv.URL, "checkout", "timeout_ms")
	if got := state(); got != store.Paused {
		t.Fatalf("after pause the rollout is %s", got)
	}
	// Version 6, not 4: the advance and the pause each took a number from
	// the same sequence as versions, which is what lets a pod's cursor
	// cover rollout steps too.
	expect("rollback", 0, "version 6 restores the value from before the rollout", "rollback", "-server", srv.URL, "checkout", "timeout_ms")
	if got := state(); got != "none" {
		t.Fatalf("after rollback the rollout is %s, want none in progress", got)
	}

	// With nothing rolling out, advance has nothing to act on, and rollback
	// needs to be told which version.
	expect("advance with no rollout", 1, "no rollout", "advance", "-server", srv.URL, "checkout", "timeout_ms")
	expect("rollback with no rollout", 1, "no rollout", "rollback", "-server", srv.URL, "checkout", "timeout_ms")
	expect("rollback to a version", 0, "version 7 restores version 3", "rollback", "-server", srv.URL, "-to", "3", "checkout", "timeout_ms")

	// -immediate skips the stages.
	expect("immediate apply", 0, "timeout_ms is now version 8\n", "apply", "-server", srv.URL, "-immediate", withTimeout(t, "400"))
	if got := state(); got != "none" {
		t.Fatalf("an immediate apply left a rollout %s", got)
	}

	// Advancing to the end.
	expect("a second change", 0, "going to 1% of pods first", "apply", "-server", srv.URL, withTimeout(t, "500"))
	for _, want := range []string{"10% of pods", "50% of pods", "100% of pods", "reached every pod; the rollout is done"} {
		expect("advance", 0, want, "advance", "-server", srv.URL, "checkout", "timeout_ms")
	}

	expect("usage", 2, "usage:", "advance", "checkout")
	expect("usage", 2, "usage:", "rollback", "-to", "three", "checkout", "timeout_ms")
}
