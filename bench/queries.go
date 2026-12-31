package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Samgenix/flagpole/internal/agent"
	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
)

// QueriesResult is bench/results/queries.json.
type QueriesResult struct {
	Meta    Meta         `json:"meta"`
	Method  string       `json:"method"`
	History int          `json:"history_versions"` // versions stored before the first run
	Runs    []QueriesRun `json:"runs"`
}

type QueriesRun struct {
	Agents  int   `json:"agents"`   // simulated agents, not pods
	Cache   bool  `json:"cache"`    // the 2-second feed cache
	Cursor  bool  `json:"cursor"`   // false: every poll asks from the beginning
	Changes bool  `json:"changing"` // true: a config changed every 10 seconds during the run
	Seconds int   `json:"seconds"`
	Polls   int64 `json:"polls"`
	Queries int64 `json:"db_queries"` // statements the server sent to Postgres for those polls
	// The two results.
	QueriesPerPoll  float64 `json:"db_queries_per_poll"`
	VersionsPerPoll float64 `json:"versions_returned_per_poll"`
}

// queries counts the SQL statements a poll costs, with and without the feed
// cache and the cursor. The server side is the real handler on a real
// Postgres, in this process and with nothing else using the database, so the
// store's statement counter counts only polls and the benchmark's own writes.
func queries(args []string) {
	flags := flag.NewFlagSet("queries", flag.ExitOnError)
	seconds := flags.Int("seconds", 60, "length of each run")
	flags.Parse(args)
	ctx := context.Background()

	// A Postgres schema of its own, dropped at the end, as the tests do.
	admin, err := pgx.Connect(ctx, store.URL())
	if err != nil {
		log.Fatalf("connect to Postgres (is `make up` running?): %v", err)
	}
	defer admin.Close(ctx)
	schema := fmt.Sprintf("bench_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		log.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	s, err := store.Open(ctx, store.URL()+"?search_path="+schema)
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()

	put := func(key string, value int) {
		if _, err := s.Put(ctx, "bench", key, json.RawMessage(`{"type":"number"}`), json.RawMessage(fmt.Sprint(value)), "bench"); err != nil {
			log.Fatal(err)
		}
	}
	// A history to poll: 20 configs with 5 versions each.
	const history = 100
	for i := range history {
		put(fmt.Sprintf("config_%02d", i%20), i)
	}
	// What one write costs in statements, to take the writes out of the count.
	q0 := s.Queries()
	put("config_00", -1)
	perWrite := s.Queries() - q0

	result := QueriesResult{Meta: meta(), History: history + 1, Method: "The server's feed handler (internal/api) runs in the benchmark's process against the Postgres from `make up`, in a schema of its own. " +
		"Each simulated agent is a loop that calls the agent's own Fetch function over HTTP and waits as the agent does: 10 seconds, moved by up to 10% either way, after a random first wait of up to 10 seconds. " +
		"They are loops in one process, not pods. " +
		"db_queries is the change in the store's count of SQL statements over the run, less the statements of the benchmark's own writes. " +
		"With the cursor an agent starts at the newest version and passes on the cursor it is given; without it, it asks from 0 every time. " +
		"In a changing run one config gets a new version every 10 seconds."}

	for _, changing := range []bool{false, true} {
		for _, agents := range []int{10, 50, 200} {
			for _, cache := range []bool{false, true} {
				for _, cursor := range []bool{true, false} {
					keep := time.Duration(0)
					if cache {
						keep = 2 * time.Second // the server's default, -feed-cache
					}
					srv := httptest.NewServer(api.Handler(s, fleet.New(), keep))
					_, head, err := agent.Fetch(ctx, srv.URL, "", []string{"bench"}, 0, "")
					if err != nil {
						log.Fatal(err)
					}

					var polls, versions, writes atomic.Int64
					runCtx, stop := context.WithTimeout(ctx, time.Duration(*seconds)*time.Second)
					before := s.Queries()
					var wg sync.WaitGroup
					for i := range agents {
						wg.Go(func() {
							after := int64(0)
							if cursor {
								after = head
							}
							wait := rand.N(agent.PollInterval)
							for {
								select {
								case <-runCtx.Done():
									return
								case <-time.After(wait):
								}
								got, next, err := agent.Fetch(runCtx, srv.URL, fmt.Sprintf("sim-%d", i), []string{"bench"}, after, "")
								if err != nil {
									if runCtx.Err() == nil {
										log.Fatal(err)
									}
									return
								}
								polls.Add(1)
								versions.Add(int64(len(got)))
								if cursor {
									after = next
								}
								// The agent's own wait (internal/agent, Run).
								wait = agent.PollInterval*9/10 + rand.N(agent.PollInterval/5)
							}
						})
					}
					if changing {
						wg.Go(func() {
							for n := 0; ; n++ {
								select {
								case <-runCtx.Done():
									return
								case <-time.After(10 * time.Second):
									put("config_00", n)
									writes.Add(1)
								}
							}
						})
					}
					wg.Wait()
					stop()
					srv.Close()

					r := QueriesRun{Agents: agents, Cache: cache, Cursor: cursor, Changes: changing, Seconds: *seconds,
						Polls: polls.Load(), Queries: s.Queries() - before - writes.Load()*perWrite}
					r.QueriesPerPoll = round(float64(r.Queries)/float64(r.Polls), 3)
					r.VersionsPerPoll = round(float64(versions.Load())/float64(r.Polls), 2)
					log.Printf("%+v", r)
					result.Runs = append(result.Runs, r)
				}
			}
		}
	}
	save("queries.json", result)
}
