package main

import "testing"

func TestStatsUsesNearestRank(t *testing.T) {
	var samples []float64
	for i := 40; i >= 1; i-- { // 1..40, out of order
		samples = append(samples, float64(i))
	}
	got := stats(samples)
	want := Stats{N: 40, Min: 1, P50: 20, P90: 36, P99: 40, Max: 40}
	if got != want {
		t.Fatalf("stats = %+v, want %+v", got, want)
	}
	if stats(nil) != (Stats{}) {
		t.Fatal("stats of nothing should be zero")
	}
}
