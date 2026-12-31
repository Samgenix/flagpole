package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

// The table is read by other tools with plain SQL, so this test reads it
// that way: the four columns the spec promises, one row per pair.
func TestExposuresAreStoredOncePerExperimentAndUnit(t *testing.T) {
	s, url := storetest.OpenURL(t)
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	batch := []store.Exposure{
		{Experiment: "demo/button_color", Variant: "blue", Unit: "user-1", Time: at},
		{Experiment: "demo/button_color", Variant: "green", Unit: "user-2", Time: at.Add(time.Second)},
		// The same pair again inside one batch, with another variant: ignored.
		{Experiment: "demo/button_color", Variant: "green", Unit: "user-1", Time: at.Add(time.Minute)},
	}
	for range 2 { // the whole batch twice, as after a redelivery
		if err := s.AddExposures(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddExposures(ctx, nil); err != nil {
		t.Fatalf("an empty batch: %v", err)
	}

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT experiment, variant, unit_id, exposed_at FROM exposures ORDER BY unit_id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var experiment, variant, unit string
		var exposedAt time.Time
		if err := rows.Scan(&experiment, &variant, &unit, &exposedAt); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprint(experiment, " ", variant, " ", unit, " ", exposedAt.UTC().Format(time.RFC3339)))
	}
	want := []string{
		"demo/button_color blue user-1 2026-12-31T12:00:00Z",
		"demo/button_color green user-2 2026-12-31T12:00:01Z",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}

	counts, err := s.ExposureCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(counts) != "[{demo/button_color blue 1} {demo/button_color green 1}]" {
		t.Fatalf("counts = %v", counts)
	}
}
