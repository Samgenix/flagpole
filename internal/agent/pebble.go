package agent

import (
	"context"
	"encoding/binary"
	"encoding/json"

	"github.com/cockroachdb/pebble/v2"
)

// Pebble is the Store in a Pebble directory: a pure-Go key-value store of
// the RocksDB kind (a log-structured merge tree). It is here to be measured
// against SQLite (bench/stores.go, decision 48), not to be deployed: Pebble
// locks its directory, so the client libraries, which are other processes,
// cannot open it while the agent runs.
//
// Layout: one entry per config, key "c" tenant 0x00 key, value = seq (8
// bytes) + length of the schema + schema + value; and the cursor under "s".
type Pebble struct{ db *pebble.DB }

var cursorKey = []byte("s")

func configKey(tenant, key string) []byte {
	return append(append(append([]byte("c"), tenant...), 0), key...)
}

// OpenPebble opens (or creates) the store in the directory dir.
func OpenPebble(dir string) (*Pebble, error) {
	db, err := pebble.Open(dir, &pebble.Options{Logger: quiet{}})
	if err != nil {
		return nil, err
	}
	return &Pebble{db}, nil
}

// quiet drops Pebble's routine messages (one per file it replays or opens)
// and passes its errors on.
type quiet struct{}

func (quiet) Infof(string, ...any) {}
func (quiet) Errorf(format string, args ...any) {
	pebble.DefaultLogger.Errorf(format, args...)
}
func (quiet) Fatalf(format string, args ...any) {
	pebble.DefaultLogger.Fatalf(format, args...)
}

// Apply is one batch, which Pebble commits as a whole, synced to disk.
func (p *Pebble) Apply(_ context.Context, versions []Version, cursor int64) error {
	// Indexed, so a read inside the loop sees the batch's own earlier writes.
	b := p.db.NewIndexedBatch()
	defer b.Close()
	for _, v := range versions {
		k := configKey(v.Tenant, v.Key)
		// Keep the newest version if a batch is ever applied twice.
		old, closer, err := b.Get(k)
		if err == nil {
			stale := int64(binary.BigEndian.Uint64(old)) >= v.Seq
			closer.Close()
			if stale {
				continue
			}
		} else if err != pebble.ErrNotFound {
			return err
		}
		val := binary.BigEndian.AppendUint64(nil, uint64(v.Seq))
		val = binary.AppendUvarint(val, uint64(len(v.Schema)))
		val = append(append(val, v.Schema...), v.Value...)
		if err := b.Set(k, val, nil); err != nil {
			return err
		}
	}
	if err := b.Set(cursorKey, binary.BigEndian.AppendUint64(nil, uint64(cursor)), nil); err != nil {
		return err
	}
	return b.Commit(pebble.Sync)
}

func (p *Pebble) Cursor(context.Context) (int64, error) {
	v, closer, err := p.db.Get(cursorKey)
	if err == pebble.ErrNotFound {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer closer.Close()
	return int64(binary.BigEndian.Uint64(v)), nil
}

func (p *Pebble) Value(_ context.Context, tenant, key string) (json.RawMessage, error) {
	v, closer, err := p.db.Get(configKey(tenant, key))
	if err == pebble.ErrNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	schema, n := binary.Uvarint(v[8:])
	// A copy: v is only valid until closer.Close.
	return append(json.RawMessage(nil), v[8+n+int(schema):]...), nil
}

func (p *Pebble) Close() error { return p.db.Close() }
