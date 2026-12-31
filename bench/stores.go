package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cockroachdb/pebble/v2"

	"github.com/Samgenix/flagpole/internal/agent"
)

// StoresResult is bench/results/stores.json.
type StoresResult struct {
	Meta    Meta       `json:"meta"`
	Method  string     `json:"method"`
	Configs int        `json:"configs"` // configs in the store for every step after the load
	Stores  []StoreRun `json:"stores"`
}

type StoreRun struct {
	Store string `json:"store"`
	Note  string `json:"note"`
	// One entry per batch size. The largest is the load of a new store.
	Apply []ApplyRun `json:"apply"`
	// Value() on a store that is open, and Open + Value() on one that is closed.
	WarmReadMicros []float64 `json:"warm_read_microseconds"`
	WarmReadStats  Stats     `json:"warm_read_stats"`
	ColdReadMs     []float64 `json:"cold_open_and_read_ms"`
	ColdReadStats  Stats     `json:"cold_open_and_read_stats"`
	// Every file of the store, with the store closed.
	BytesAfterLoad int64        `json:"bytes_on_disk_after_load"`
	BytesAtEnd     int64        `json:"bytes_on_disk_at_end"`
	CrossProcess   CrossProcess `json:"second_process"`
}

type ApplyRun struct {
	Versions int       `json:"versions_per_batch"`
	Ms       []float64 `json:"ms"` // one per batch
	Stats    Stats     `json:"stats"`
}

// CrossProcess is what happened when a second process opened the store
// read-only while this one had it open and went on writing.
type CrossProcess struct {
	Works bool   `json:"works"`
	Error string `json:"error,omitempty"` // what the second process was told, when it does not
	// Microseconds from Apply returning in the writer to the reader, which
	// asks in a loop, first seeing that write. 0 when it saw it sooner.
	LagMicros []float64 `json:"lag_microseconds,omitempty"`
	LagStats  *Stats    `json:"lag_stats,omitempty"`
}

const storesMethod = "One process, one store at a time, each in a new temporary directory on the laptop's own disk. " +
	"Stores are opened with the agent's own code (agent.Open, agent.OpenPebble) and written with its Apply, so every batch is one atomic, synced write of the versions and the cursor. " +
	"Load: a new store is given all configs in one batch; this is repeated on a new store each time and the last one is kept. " +
	"The smaller batches then change configs picked at random in that store. " +
	"Warm read: Value() for a random config on the open store. Cold read: the store is closed, then Open and one Value() are timed together; the operating system still has the files cached. " +
	"Size: the bytes of every file in the store's directory after Close, once after the load and once after all the writes. " +
	"Second process: while this process holds the store open, the benchmark starts itself again as a reader that opens the same path read-only (SQLite as the Go client does, Pebble with ReadOnly). " +
	"If that works, this process writes single versions 20 ms apart and the reader, asking for the cursor in a loop, prints when it first sees each. " +
	"The lag is raw visibility in the store; a real client asks once a second, which adds up to a second (decision 17). " +
	"The row 'sqlite, full fsync' is SQLite with PRAGMA fullfsync=1: on macOS, Go's file sync, which Pebble uses, asks the disk to flush (F_FULLFSYNC) and SQLite's default does not, so this row is the like-for-like write comparison on this machine. " +
	"Each config is about 120 bytes of tenant, key, schema and value. No other benchmark was running; other programs on the laptop were."

type storeKind struct {
	name, note string
	open       func(path string) (agent.Store, error)
}

var storeKinds = []storeKind{
	{"sqlite", "the default: write-ahead log, SQLite's default sync", func(path string) (agent.Store, error) { return agent.Open(path) }},
	{"sqlite, full fsync", "SQLite with PRAGMA fullfsync=1, to match what Pebble's sync does on macOS", func(path string) (agent.Store, error) {
		s, err := agent.Open(path)
		if err != nil {
			return nil, err
		}
		// The pragma belongs to a connection, so keep exactly one.
		s.SetMaxOpenConns(1)
		_, err = s.Exec(`PRAGMA fullfsync = 1`)
		return s, err
	}},
	{"pebble", "Pebble v2, default options, every batch committed with Sync", func(path string) (agent.Store, error) { return agent.OpenPebble(path) }},
}

func stores(args []string) {
	flags := flag.NewFlagSet("stores", flag.ExitOnError)
	configs := flags.Int("configs", 10000, "configs in the store; also the size of the load batch")
	loads := flags.Int("loads", 10, "times the load is repeated, each on a new store")
	hundreds := flags.Int("hundreds", 50, "batches of 100 versions")
	singles := flags.Int("singles", 200, "batches of 1 version")
	reads := flags.Int("reads", 2000, "warm reads")
	opens := flags.Int("opens", 30, "cold reads")
	writes := flags.Int("writes", 50, "writes the second process watches for")
	reader := flags.String("reader", "", "internal: run as the second process for this store")
	path := flags.String("path", "", "internal: the store the second process opens")
	until := flags.Int64("until", 0, "internal: the cursor at which the second process stops")
	flags.Parse(args)
	if *reader != "" {
		secondProcess(*reader, *path, *until)
		return
	}

	res := StoresResult{Meta: meta(), Method: storesMethod, Configs: *configs}
	for _, kind := range storeKinds {
		log.Printf("%s", kind.name)
		res.Stores = append(res.Stores, measureStore(kind, *configs, *loads, *hundreds, *singles, *reads, *opens, *writes))
	}
	save("stores.json", res)
}

func measureStore(kind storeKind, configs, loads, hundreds, singles, reads, opens, writes int) StoreRun {
	ctx := context.Background()
	run := StoreRun{Store: kind.name, Note: kind.note}
	rng := rand.New(rand.NewPCG(1, 2)) // the same "random" configs for every store
	seq := int64(0)
	batch := func(n int, pick func(i int) int) []agent.Version {
		vs := make([]agent.Version, n)
		for i := range vs {
			seq++
			vs[i] = agent.Version{Seq: seq, Tenant: "checkout", Key: fmt.Sprintf("config-%05d", pick(i)),
				Schema: json.RawMessage(`{"type":"flag"}`),
				Value:  json.RawMessage(fmt.Sprintf(`{"enabled":true,"percent":%d,"rules":[{"attribute":"country","in":["KE","US","DE"]}]}`, seq%101))}
		}
		return vs
	}
	must := func(err error) {
		if err != nil {
			log.Fatalf("%s: %v", kind.name, err)
		}
	}
	timed := func(f func()) time.Duration {
		start := time.Now()
		f()
		return time.Since(start)
	}
	ms := func(d time.Duration) float64 { return round(float64(d.Nanoseconds())/1e6, 4) }

	// The load, each time on a new store. The last one is kept.
	var dir, path string
	var db agent.Store
	load := ApplyRun{Versions: configs}
	for i := range loads {
		var err error
		dir, err = os.MkdirTemp("", "flagpole-stores-")
		must(err)
		defer os.RemoveAll(dir)
		path = filepath.Join(dir, "flagpole.db")
		db, err = kind.open(path)
		must(err)
		seq = 0
		vs := batch(configs, func(i int) int { return i })
		load.Ms = append(load.Ms, ms(timed(func() { must(db.Apply(ctx, vs, seq)) })))
		must(db.Close())
		if i < loads-1 {
			os.RemoveAll(dir)
		}
	}
	run.BytesAfterLoad = dirBytes(dir)

	var err error
	db, err = kind.open(path)
	must(err)
	random := func(int) int { return rng.IntN(configs) }
	hundred, single := ApplyRun{Versions: 100}, ApplyRun{Versions: 1}
	for range hundreds {
		vs := batch(100, random)
		hundred.Ms = append(hundred.Ms, ms(timed(func() { must(db.Apply(ctx, vs, seq)) })))
	}
	for range singles {
		vs := batch(1, random)
		single.Ms = append(single.Ms, ms(timed(func() { must(db.Apply(ctx, vs, seq)) })))
	}
	for _, a := range []*ApplyRun{&single, &hundred, &load} {
		a.Stats = stats(a.Ms)
		run.Apply = append(run.Apply, *a)
	}

	for range reads {
		key := fmt.Sprintf("config-%05d", rng.IntN(configs))
		var v json.RawMessage
		d := timed(func() { v, err = db.Value(ctx, "checkout", key) })
		must(err)
		if len(v) == 0 {
			log.Fatalf("%s: %s is missing", kind.name, key)
		}
		run.WarmReadMicros = append(run.WarmReadMicros, round(float64(d.Nanoseconds())/1e3, 2))
	}
	run.WarmReadStats = stats(run.WarmReadMicros)

	run.CrossProcess = crossProcess(kind.name, path, db, writes, func() ([]agent.Version, int64) { vs := batch(1, random); return vs, seq })
	must(db.Close())
	run.BytesAtEnd = dirBytes(dir)

	for range opens {
		key := fmt.Sprintf("config-%05d", rng.IntN(configs))
		d := timed(func() {
			db, err = kind.open(path)
			must(err)
			_, err = db.Value(ctx, "checkout", key)
		})
		must(err)
		must(db.Close())
		run.ColdReadMs = append(run.ColdReadMs, ms(d))
	}
	run.ColdReadStats = stats(run.ColdReadMs)
	return run
}

func dirBytes(dir string) (total int64) {
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

// crossProcess starts the reader while db is open here, and if the reader
// gets in, times how long each write takes to show up there.
func crossProcess(name, path string, db agent.Store, writes int, next func() ([]agent.Version, int64)) CrossProcess {
	ctx := context.Background()
	self, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	start, err := db.Cursor(ctx)
	if err != nil {
		log.Fatal(err)
	}
	until := start + int64(writes)
	cmd := exec.Command(self, "stores", "-reader", strings.TrimSuffix(strings.Fields(name)[0], ","), "-path", path, "-until", fmt.Sprint(until))
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		log.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	defer cmd.Wait()
	lines := bufio.NewScanner(pipe)
	if !lines.Scan() {
		log.Fatalf("%s: the second process said nothing", name)
	}
	if first := lines.Text(); first != "open" {
		return CrossProcess{Error: strings.TrimPrefix(first, "error: ")}
	}

	done := map[int64]int64{} // cursor -> when Apply returned, in nanoseconds
	for range writes {
		vs, cursor := next()
		if err := db.Apply(ctx, vs, cursor); err != nil {
			log.Fatalf("%s: writing while a second process reads: %v", name, err)
		}
		done[cursor] = time.Now().UnixNano()
		time.Sleep(20 * time.Millisecond)
	}
	res := CrossProcess{Works: true}
	for lines.Scan() {
		var cursor, seen int64
		if _, err := fmt.Sscan(lines.Text(), &cursor, &seen); err != nil {
			log.Fatalf("%s: second process: %q", name, lines.Text())
		}
		if at, ok := done[cursor]; ok {
			res.LagMicros = append(res.LagMicros, round(max(0, float64(seen-at)/1e3), 1))
		}
	}
	if len(res.LagMicros) != writes {
		log.Fatalf("%s: the second process saw %d of %d writes", name, len(res.LagMicros), writes)
	}
	st := stats(res.LagMicros)
	res.LagStats = &st
	return res
}

// secondProcess is the reader. It prints "open" or "error: ...", then one
// line per new cursor it sees: the cursor and the time in nanoseconds.
func secondProcess(store, path string, until int64) {
	var cursor func() (int64, error)
	switch store {
	case "sqlite":
		// The Go client's own way of opening the file (client/client.go).
		db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
		if err == nil {
			err = db.Ping()
		}
		if err != nil {
			fmt.Println("error:", err)
			return
		}
		defer db.Close()
		cursor = func() (int64, error) { return agent.SQLite{DB: db}.Cursor(context.Background()) }
	case "pebble":
		db, err := pebble.Open(path, &pebble.Options{ReadOnly: true})
		if err != nil {
			fmt.Println("error:", err)
			return
		}
		defer db.Close()
		cursor = func() (int64, error) {
			return 0, fmt.Errorf("not reached: Pebble let a second process in; write this reader")
		}
	default:
		log.Fatalf("unknown store %q", store)
	}
	last, err := cursor()
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println("open")
	for deadline := time.Now().Add(time.Minute); last < until && time.Now().Before(deadline); {
		c, err := cursor()
		if err != nil {
			log.Fatal(err)
		}
		if c != last {
			last = c
			fmt.Println(c, time.Now().UnixNano())
		}
	}
}
