package client

import (
	"path/filepath"
	"testing"
)

func split(weights ...float64) experiment {
	names := []string{"control", "treatment", "third"}
	var e experiment
	for i, w := range weights {
		e.Variants = append(e.Variants, variant{Name: names[i], Weight: w})
	}
	return e
}

func TestSharedVariantVectors(t *testing.T) {
	v := readVectors(t)
	if len(v.Variants) == 0 {
		t.Fatal("the vector file has no variant cases")
	}
	for _, c := range v.Variants {
		if got, ok := c.Experiment.assign(c.Key, c.Unit); got != c.Variant || !ok {
			t.Errorf("%s: variant = %q, want %q", c.Name, got, c.Variant)
		}
	}
}

func TestVariantSharesMatchTheWeights(t *testing.T) {
	e := split(50, 30, 20)
	count := map[string]int{}
	for _, u := range users() {
		name, _ := e.assign("checkout/button_color", u)
		count[name]++
	}
	for _, v := range e.Variants {
		share := float64(count[v.Name]) / 1000 // of 100,000 users, as a percentage
		if share < v.Weight-1 || share > v.Weight+1 {
			t.Errorf("%s has %.2f%% of the users, want %v%% give or take 1", v.Name, share, v.Weight)
		}
		t.Logf("%s: weight %v%%, got %.2f%%", v.Name, v.Weight, share)
	}
}

// Variants own the buckets in the order they are listed. Going from 50/50 to
// 60/40 moves the line between them from bucket 5000 to 6000: the users in
// between change variant, and nobody else does.
func TestChangingTheWeightsMovesOnlyTheUsersInBetween(t *testing.T) {
	before, after := split(50, 50), split(60, 40)
	moved := 0
	for _, u := range users() {
		was, _ := before.assign("checkout/button_color", u)
		is, _ := after.assign("checkout/button_color", u)
		if was == "control" && is != "control" {
			t.Fatalf("%s left control although control grew", u)
		}
		if was != is {
			moved++
		}
	}
	if moved < 9000 || moved > 11000 {
		t.Errorf("%d of 100,000 users changed variant, want about 10,000", moved)
	}
	t.Logf("%d of 100,000 users changed variant", moved)
}

func TestVariantReadsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flagpole.db")
	write(t, path, 1, "button_color", `{"variants":[{"name":"blue","weight":0},{"name":"green","weight":100}]}`)
	write(t, path, 2, "new_ui", `{"rollout":100}`)
	write(t, path, 3, "timeout_ms", `250`)

	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if got := c.Variant("checkout", "button_color", "user-1", "none"); got != "green" {
		t.Errorf("Variant = %q, want green, the only variant with any weight", got)
	}
	// A config that is missing, or is not an experiment, gives the caller's default.
	for _, key := range []string{"missing", "new_ui", "timeout_ms"} {
		if got := c.Variant("checkout", key, "user-1", "none"); got != "none" {
			t.Errorf("Variant(%q) = %q, want the default", key, got)
		}
	}
	// And an experiment is not a flag.
	if !c.Flag("checkout", "button_color", "user-1", nil, true) {
		t.Error("an experiment read as a flag did not return the default")
	}
}
