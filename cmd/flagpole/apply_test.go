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
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// runApply runs "flagpole apply -server url dir" with the given token.
func runApply(t *testing.T, url, token, dir string) (code int, stdout, stderr string) {
	t.Helper()
	t.Setenv("FLAGPOLE_TOKEN", token)
	var out, errOut bytes.Buffer
	code = run([]string{"apply", "-server", url, dir}, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestApply(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	srv := httptest.NewServer(control.Handler(s, fleet.New()))
	defer srv.Close()
	// testdata/good has one tenant, checkout, owned by alice.
	alice, err := control.NewToken(ctx, s, "alice")
	if err != nil {
		t.Fatal(err)
	}
	mallory, err := control.NewToken(ctx, s, "mallory")
	if err != nil {
		t.Fatal(err)
	}
	stored := func() int {
		vs, err := s.Changes(ctx, []string{"checkout"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return len(vs)
	}

	// An invalid directory is never sent.
	if code, _, _ := runApply(t, srv.URL, alice, "testdata/wrong_type"); code != 1 || stored() != 0 {
		t.Fatalf("invalid directory: exit %d with %d versions stored; want exit 1 and nothing stored", code, stored())
	}

	code, stdout, stderr := runApply(t, srv.URL, alice, "testdata/good")
	if code != 0 || !strings.Contains(stdout, "checkout: 2 applied, 0 unchanged") || stored() != 2 {
		t.Fatalf("first apply: exit %d, stdout %q, stderr %q, %d versions stored", code, stdout, stderr, stored())
	}
	code, stdout, _ = runApply(t, srv.URL, alice, "testdata/good")
	if code != 0 || !strings.Contains(stdout, "checkout: 0 applied, 2 unchanged") || stored() != 2 {
		t.Fatalf("second apply: exit %d, stdout %q, %d versions stored; want no new versions", code, stdout, stored())
	}

	// A copy of the directory with one value changed, applied by a non-owner.
	changed := t.TempDir()
	if err := os.CopyFS(changed, os.DirFS("testdata/good")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(changed, "checkout", "timeout_ms.yaml"), []byte("schema:\n  type: number\nvalue: 300\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runApply(t, srv.URL, mallory, changed)
	if code != 1 || !strings.Contains(stderr, "checkout") || !strings.Contains(stderr, "not an owner") || stored() != 2 {
		t.Fatalf("non-owner: exit %d, stderr %q, %d versions stored; want exit 1 and no new version", code, stderr, stored())
	}
	if strings.Contains(stderr, mallory) {
		t.Error("the error output contains the token")
	}
	if code, stdout, _ := runApply(t, srv.URL, alice, changed); code != 0 || !strings.Contains(stdout, "1 applied, 1 unchanged") || stored() != 3 {
		t.Fatalf("owner's change: exit %d, stdout %q, %d versions stored; want one new version", code, stdout, stored())
	}

	if code, _, stderr := runApply(t, srv.URL, "", "testdata/good"); code != 2 || !strings.Contains(stderr, "FLAGPOLE_TOKEN") {
		t.Errorf("no token: exit %d, stderr %q; want exit 2 naming FLAGPOLE_TOKEN", code, stderr)
	}
}
