package client

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
)

// buckets is how many slices the units of one flag are cut into. With
// 10,000, one bucket is 0.01% of the units, the smallest step a rollout can take.
const buckets = 10000

// bucket places a unit (a user ID, say) in one of the 10,000 buckets of one
// flag. key is "<tenant>/<flag key>". The TypeScript client has the same
// function, and testvectors/vectors.json holds answers both must give.
func bucket(key, unit string) int {
	// The same text always hashes to the same bytes, in every pod and every
	// language, so no assignment is stored anywhere. The key is part of the
	// text so that a unit gets an unrelated bucket in each flag; a key cannot
	// contain ":", so two different (key, unit) pairs never make the same text.
	sum := sha256.Sum256([]byte(key + ":" + unit))
	// SHA-256 spreads its inputs evenly over its output, so any four bytes
	// of it are an evenly spread number from 0 to 2^32-1. Take the first
	// four, highest byte first (the order is arbitrary, but both languages
	// must use the same one).
	n := binary.BigEndian.Uint32(sum[:4])
	// The remainder is 0 to 9,999. 2^32 is not a multiple of 10,000, so the
	// first 7,296 buckets each get one more of the 4.29 billion numbers than
	// the rest: a difference of 1 part in 429,496, too small to matter.
	return int(n % buckets)
}

// flag is the value of a config whose schema type is "flag".
type flag struct {
	// Rollout is the percentage of units that get the flag, 0 to 100. It is
	// a pointer so that a config that is not a flag (no rollout) can be told
	// from a flag at 0.
	Rollout *float64 `json:"rollout"`
	Rules   []rule   `json:"rules"`
}

// rule decides the flag for the units whose attribute has one of the listed
// values, whatever the rollout says: on for an allow-list, off for a block-list.
type rule struct {
	Attribute string   `json:"attribute"`
	In        []string `json:"in"`
	On        bool     `json:"on"`
}

// on decides the flag for one unit: the first rule that matches decides;
// with no match, the unit is on when its bucket is below the rollout.
func (f flag) on(key, unit string, attributes map[string]string) bool {
	for _, r := range f.Rules {
		if value, given := attributes[r.Attribute]; given && slices.Contains(r.In, value) {
			return r.On
		}
	}
	// One percent is 100 buckets, so 10% is buckets 0 to 999. Raising the
	// rollout only adds buckets at the top, so a unit that is on stays on.
	return float64(bucket(key, unit)) < *f.Rollout*100
}

// Flag reports whether a flag is on for a unit, usually a user ID. attributes
// are facts about the unit that the flag's rules may name, such as
// {"country": "NG"}; nil is fine. The answer is worked out in this process
// from the synced config, with no network call. def is returned when the
// config is missing or is not a flag.
func (c *Client) Flag(tenant, key, unit string, attributes map[string]string, def bool) bool {
	// shortcut: the flag's JSON is decoded on every call, as the other getters
	// do; decode once per file load if a profile ever shows this.
	f := get(c, tenant, key, flag{})
	if f.Rollout == nil {
		return def
	}
	return f.on(tenant+"/"+key, unit, attributes)
}
