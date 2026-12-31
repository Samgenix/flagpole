package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// vectors is testvectors/vectors.json, the file the TypeScript tests also read.
type vectors struct {
	Buckets []struct {
		Key, Unit string
		Bucket    int
	}
	Flags []struct {
		Name       string
		Flag       flag
		Key, Unit  string
		Attributes map[string]string
		On         bool
	}
	Variants []struct {
		Name       string
		Experiment experiment
		Key, Unit  string
		Variant    string
	}
}

func readVectors(t *testing.T) vectors {
	t.Helper()
	data, err := os.ReadFile("../testvectors/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSharedVectors(t *testing.T) {
	v := readVectors(t)
	if len(v.Buckets) == 0 || len(v.Flags) == 0 {
		t.Fatal("the vector file has no bucket or no flag cases")
	}
	for _, c := range v.Buckets {
		if got := bucket(c.Key, c.Unit); got != c.Bucket {
			t.Errorf("bucket(%q, %q) = %d, want %d", c.Key, c.Unit, got, c.Bucket)
		}
	}
	for _, c := range v.Flags {
		if got := c.Flag.on(c.Key, c.Unit, c.Attributes); got != c.On {
			t.Errorf("%s: on = %v, want %v", c.Name, got, c.On)
		}
	}
}

// users is 100,000 made-up unit IDs.
func users() []string {
	ids := make([]string, 100000)
	for i := range ids {
		ids[i] = fmt.Sprintf("user-%d", i)
	}
	return ids
}

func at(percent float64) flag { return flag{Rollout: &percent} }

func TestTenPercentIsCloseToTenPercent(t *testing.T) {
	on := 0
	for _, u := range users() {
		if at(10).on("checkout/new_summary_page", u, nil) {
			on++
		}
	}
	// 10,000 expected. Chance alone moves this by about 100 either way; 500 is far outside that.
	if on < 9500 || on > 10500 {
		t.Errorf("%d of 100,000 users are on at 10%%, want between 9,500 and 10,500", on)
	}
	t.Logf("%d of 100,000 users are on at 10%%", on)
}

func TestTheSameUserAlwaysGetsTheSameAnswer(t *testing.T) {
	for _, u := range users()[:1000] {
		first := at(50).on("checkout/new_summary_page", u, nil)
		for range 3 {
			if at(50).on("checkout/new_summary_page", u, nil) != first {
				t.Fatalf("%s got two different answers", u)
			}
		}
	}
}

func TestRaisingTheRolloutNeverTurnsAUserOff(t *testing.T) {
	for _, u := range users() {
		if at(10).on("checkout/new_summary_page", u, nil) && !at(20).on("checkout/new_summary_page", u, nil) {
			t.Fatalf("%s is on at 10%% and off at 20%%", u)
		}
	}
}

// Two flags must not pick the same users, or every 10% test would land on the
// same people. Of the users on in one flag, about 10% should be on in the
// next. A weaker hash fails this: with FNV-1a, 0.4% of the users on in exp_39
// were on in exp_40.
func TestTwoFlagsPickDifferentUsers(t *testing.T) {
	ids := users()
	for i := range 40 {
		first, second := fmt.Sprintf("checkout/exp_%d", i), fmt.Sprintf("checkout/exp_%d", i+1)
		inFirst, inBoth := 0, 0
		for _, u := range ids {
			if at(10).on(first, u, nil) {
				inFirst++
				if at(10).on(second, u, nil) {
					inBoth++
				}
			}
		}
		// About 10,000 users are in the first flag, so chance alone moves the share by about 0.3 points.
		share := 100 * float64(inBoth) / float64(inFirst)
		if share < 8.5 || share > 11.5 {
			t.Errorf("of the users on in %s, %.1f%% are on in %s, want about 10%%", first, share, second)
		}
	}
}

func TestFlagReadsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flagpole.db")
	write(t, path, 1, "everyone", `{"rollout":100}`)
	write(t, path, 2, "nobody", `{"rollout":0,"rules":[{"attribute":"country","in":["NG"],"on":true}]}`)
	write(t, path, 3, "timeout_ms", `250`)
	write(t, path, 4, "http", `{"retries":3}`)

	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if !c.Flag("checkout", "everyone", "user-1", nil, false) {
		t.Error("a flag at 100% is off")
	}
	if c.Flag("checkout", "nobody", "user-1", nil, true) {
		t.Error("a flag at 0% is on; the default must not be used for a flag that exists")
	}
	if !c.Flag("checkout", "nobody", "user-1", map[string]string{"country": "NG"}, false) {
		t.Error("the rule for country NG did not turn the flag on")
	}
	// A config that is missing, or is not a flag, gives the caller's default.
	for _, key := range []string{"missing", "timeout_ms", "http"} {
		if !c.Flag("checkout", key, "user-1", nil, true) || c.Flag("checkout", key, "user-1", nil, false) {
			t.Errorf("Flag(%q) did not return the default", key)
		}
	}
}

// go test -bench Bucket ./client/ shows what one flag check costs.
func BenchmarkBucket(b *testing.B) {
	for b.Loop() {
		bucket("checkout/new_summary_page", "user-123456")
	}
}
