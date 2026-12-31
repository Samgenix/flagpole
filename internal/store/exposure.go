package store

import (
	"context"
	"time"
)

// Exposure says that a unit, usually a user, was assigned a variant of an
// experiment. It is the JSON the agent publishes to Kafka.
type Exposure struct {
	Experiment string    `json:"experiment"` // "<tenant>/<key>"
	Variant    string    `json:"variant"`
	Unit       string    `json:"unit"`
	Time       time.Time `json:"time"` // when the service made the assignment
}

// AddExposures stores a batch of events in one statement: all of it is
// stored or none of it. An event whose (experiment, unit) pair is already in
// the table, or appeared earlier in the same batch, is ignored, so storing
// the same batch twice changes nothing.
func (s *Store) AddExposures(ctx context.Context, events []Exposure) error {
	// One array per column; unnest turns them back into rows.
	experiments, units, variants := make([]string, len(events)), make([]string, len(events)), make([]string, len(events))
	times := make([]time.Time, len(events))
	for i, e := range events {
		experiments[i], units[i], variants[i], times[i] = e.Experiment, e.Unit, e.Variant, e.Time
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO exposures (experiment, unit_id, variant, exposed_at)
		 SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::timestamptz[])
		 ON CONFLICT (experiment, unit_id) DO NOTHING`,
		experiments, units, variants, times)
	return err
}

// ExposureCount is how many units have been exposed to one variant.
type ExposureCount struct {
	Experiment string `json:"experiment"`
	Variant    string `json:"variant"`
	Units      int64  `json:"units"`
}

// ExposureCounts returns the number of units per variant of every experiment
// that has exposures, sorted by experiment and variant. The status page shows it.
func (s *Store) ExposureCounts(ctx context.Context) ([]ExposureCount, error) {
	// shortcut: counts the whole table on each call; keep a table of counts,
	// updated by the consumer, when there are millions of rows.
	rows, err := s.pool.Query(ctx,
		`SELECT experiment, variant, count(*) FROM exposures GROUP BY experiment, variant ORDER BY experiment, variant`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := []ExposureCount{} // not nil, so it is [] in JSON
	for rows.Next() {
		var c ExposureCount
		if err := rows.Scan(&c.Experiment, &c.Variant, &c.Units); err != nil {
			return nil, err
		}
		counts = append(counts, c)
	}
	return counts, rows.Err()
}
