package client

import "math"

// experiment is the value of a config whose schema type is "experiment":
// named variants, each with the percentage of units it should get. The
// weights add up to 100.
type experiment struct {
	Variants []variant `json:"variants"`
}

type variant struct {
	Name   string  `json:"name"`
	Weight float64 `json:"weight"`
}

// assign picks the variant for one unit. The variants share out the 10,000
// buckets in the order they are listed: with weights 50 and 50, the first
// owns buckets 0 to 4,999 and the second 5,000 to 9,999. The unit's bucket
// comes from the same hash as a flag's, so nothing is stored per unit. ok is
// false when the weights do not cover the unit's bucket, which the validator
// prevents.
func (e experiment) assign(key, unit string) (name string, ok bool) {
	b := bucket(key, unit)
	end := 0 // one past the last bucket of the variant being looked at
	for _, v := range e.Variants {
		// Whole buckets, counted as integers: adding up fractions could
		// round differently in Go and JavaScript, and one user would then
		// get two answers.
		end += int(math.Round(v.Weight * 100))
		if b < end {
			return v.Name, true
		}
	}
	return "", false
}

// Variant returns the name of the experiment variant a unit, usually a user
// ID, is assigned to. The same unit always gets the same variant while the
// experiment's weights stay the same. def is returned when the config is
// missing or is not an experiment. A client from OpenWithAgent also reports
// the unit's first assignment as an exposure event.
func (c *Client) Variant(tenant, key, unit, def string) string {
	e := get(c, tenant, key, experiment{})
	if name, ok := e.assign(tenant+"/"+key, unit); ok {
		c.exposures.record(tenant+"/"+key, name, unit)
		return name
	}
	return def
}
