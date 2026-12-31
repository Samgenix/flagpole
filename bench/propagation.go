package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
)

// PropagationResult is bench/results/propagation.json, and with both modes
// measured, bench/results/push-vs-pull.json.
type PropagationResult struct {
	Meta    Meta              `json:"meta"`
	Method  string            `json:"method"`
	Stopped string            `json:"stopped"` // why the largest fleet size is the largest
	Sizes   []PropagationSize `json:"sizes"`
}

type PropagationSize struct {
	Mode    string    `json:"mode,omitempty"` // "pull" or "push"; absent in the V1 file, which is pull
	Pods    int       `json:"pods"`           // Go demo pods, each with its own agent
	Changes int       `json:"changes"`        // how many changes were timed
	Seconds []float64 `json:"seconds"`        // one per change, in the order they were made
	Stats   Stats     `json:"stats"`
	// The same changes timed from just before the change was sent, so with
	// the server's own time to check and store it. Only with -costs.
	FromSend      []float64 `json:"seconds_from_send,omitempty"`
	FromSendStats *Stats    `json:"stats_from_send,omitempty"`
	// Memory the Docker VM had left once this many pods were running.
	MemAvailableMB int   `json:"docker_mem_available_mb"`
	Cost           *Cost `json:"cost,omitempty"` // only with -costs
}

// Cost is what the server did for a fleet in one mode, read from its
// /metrics before and after two minutes: one with no change, and one with
// costChanges changes, ten seconds apart, the last of them 20 seconds before
// the minute ends so that its delivery in pull mode falls inside the minute.
type Cost struct {
	IdleStatements   int64 `json:"sql_statements_idle_minute"`
	IdleRequests     int64 `json:"feed_requests_idle_minute"`
	BusyStatements   int64 `json:"sql_statements_minute_with_changes"`
	BusyRequests     int64 `json:"feed_requests_minute_with_changes"`
	ChangesInMinute  int   `json:"changes_in_that_minute"`
	StreamsOpen      int   `json:"streams_open"`
	ConnectionsOpen  int   `json:"connections_open"` // median of 12 readings in the idle minute; one of them is the benchmark's own
	ConnectionsRange []int `json:"connections_open_lowest_highest"`
	// (minute with changes - idle minute) / changes.
	StatementsPerChange float64 `json:"sql_statements_per_change"`
	RequestsPerChange   float64 `json:"feed_requests_per_change"`
}

const costChanges = 5

// propagation times how long a change takes to reach every pod, at several
// fleet sizes. It scales the demo Deployment itself and stops raising the
// size before the Docker VM runs out of memory.
func propagation(args []string) {
	flags := flag.NewFlagSet("propagation", flag.ExitOnError)
	cluster := flags.String("cluster", "flagpole-bench", "kind cluster to use")
	server := flags.String("server", "http://127.0.0.1:28081", "the server's address on this machine")
	sizes := flags.String("sizes", "5,10,25,50", "fleet sizes to measure, smallest first")
	changes := flags.Int("changes", 40, "changes to time at each size")
	reserve := flags.Int("reserve-mb", 1500, "do not grow the fleet if that would leave the Docker VM less available memory than this")
	modes := flags.String("modes", "pull", "pull, or pull,push to measure both: all sizes with agents that poll, then all sizes again with every agent started with -stream")
	costs := flags.Bool("costs", false, "at each size also count the server's SQL statements, feed requests and open connections (two more minutes per size)")
	file := flags.String("out", "propagation.json", "result file in bench/results")
	every := flags.Duration("every", 100*time.Millisecond, "how often the fleet list is read while a change is timed")
	flags.Parse(args)

	k := func(a ...string) string {
		return run("kubectl", append([]string{"--context", "kind-" + *cluster, "-n", "flagpole"}, a...)...)
	}
	// The memory the Docker VM has left, as its kernel reports it. The kind
	// node is a container in that VM and sees the VM's /proc/meminfo.
	memAvailable := func() int {
		m := regexp.MustCompile(`MemAvailable:\s+(\d+) kB`).FindStringSubmatch(run("docker", "exec", *cluster+"-control-plane", "cat", "/proc/meminfo"))
		kb, _ := strconv.Atoi(m[1])
		return kb / 1024
	}

	change := changer(k, *server)
	// holding returns how many pods are polling, and how many of them have
	// reported a cursor of at least seq: their agent has stored that version.
	holding := func(seq int64) (live, have int) {
		resp, err := http.Get(*server + "/v1/fleet")
		if err != nil {
			log.Fatal(err)
		}
		defer resp.Body.Close()
		var list struct {
			Pods []fleet.PodReport `json:"pods"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
			log.Fatal(err)
		}
		for _, p := range list.Pods {
			if !p.Stale {
				live++
				if p.Cursor >= seq {
					have++
				}
			}
		}
		return live, have
	}
	// waitAll waits until exactly pods pods are polling and all hold seq.
	waitAll := func(pods int, seq int64, limit time.Duration) bool {
		for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(*every) {
			if live, have := holding(seq); live == pods && have == pods {
				return true
			}
		}
		return false
	}

	// counters reads the server's /metrics.
	counters := func() map[string]int64 {
		resp, err := http.Get(*server + "/metrics")
		if err != nil {
			log.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		m := map[string]int64{}
		for _, line := range strings.Split(string(body), "\n") {
			if name, value, ok := strings.Cut(line, " "); ok && !strings.HasPrefix(line, "#") {
				m[name], _ = strconv.ParseInt(value, 10, 64)
			}
		}
		return m
	}

	result := PropagationResult{Meta: meta(), Method: "A change is a new value of demo/greeting sent to all pods at once. " +
		"The clock starts when the server's answer to the change arrives and stops when the server's fleet list, read every " + every.String() + ", " +
		"first shows every pod reporting a cursor at or past the new version, which an agent does right after writing the version to its SQLite file. " +
		"Both times are taken on the machine that runs the benchmark. Between changes the benchmark waits a random 0 to 10 seconds. " +
		"The fleet is Go demo pods only (the Node demo is scaled to zero), on a one-node kind cluster. " +
		"Not included: the up to 1 second a client library takes to notice that the file changed. " +
		"The first attempt, logged in propagation-attempt-1.log, kept 800 MB free and went on from 25 to 50 pods; the Docker VM, whose swap was already full, stopped answering and that run was ended by hand. " +
		"The reserve has been 1,500 MB since."}
	if *modes != "pull" {
		result.Method += " Modes: every size is measured with agents that only poll, then the fleet goes back to 5 pods, every agent is restarted with -stream, and every size is measured again. The portal is scaled to zero for the whole run, to leave its memory to the fleet. " +
			"In push mode a pod can hold the change before the server's answer has reached the benchmark, so seconds can be 0, and no time under the reading interval can be told from another."
	}
	if *costs {
		result.Method += " seconds_from_send times the same changes from just before the request was sent, so it also holds the server checking the token and storing the version. " +
			"Cost: after the timed changes the fleet is left alone for 15 seconds, then the server's /metrics is read before and after one minute with no change, " +
			"and before and after one minute with " + strconv.Itoa(costChanges) + " changes ten seconds apart, the last one 20 seconds before the minute ends. Per change is the difference between the two minutes divided by " + strconv.Itoa(costChanges) + ". " +
			"SQL statements are everything the server sent to Postgres in that minute: the feed, the health gate's look every 2 seconds, the snapshot writer every 10 seconds, and in the second minute the writes themselves. Those are the same in both modes. " +
			"Open connections are TCP connections the server process holds, counted in its own accept loop and read 12 times in the idle minute; one is the benchmark's."
	}
	// Only the Go demo pods are the fleet, so the count is exact.
	k("scale", "deployment/demo-node", "--replicas=0")
	if *modes != "pull" {
		// The portal is not on the path that is timed, and on this machine
		// its memory decides whether the largest fleet fits under the reserve.
		k("scale", "deployment/web", "--replicas=0")
	}

	current, perPodMB := 0, 25 // a first guess at a pod's memory; replaced by what is measured
	seq := change("bench-start")
	for _, mode := range strings.Split(*modes, ",") {
		if mode == "push" {
			// Back to the smallest fleet first, so the restart below never runs
			// more pods than the largest size measured.
			first, _, _ := strings.Cut(*sizes, ",")
			log.Printf("restarting the agents with -stream at %s pods", first)
			k("scale", "deployment/demo", "--replicas="+first)
			k("patch", "deployment", "demo", "--type=json", "-p", `[{"op":"add","path":"/spec/template/spec/initContainers/0/args/-","value":"-stream"}]`)
			k("rollout", "status", "deployment/demo", "--timeout=900s")
			current, _ = strconv.Atoi(first)
			if !waitAll(current, seq, 3*time.Minute) || counters()["flagpole_streams_open"] != int64(current) {
				log.Fatalf("after the restart the server holds %d streams open, want %d", counters()["flagpole_streams_open"], current)
			}
		} else if mode != "pull" {
			log.Fatalf("unknown mode %q", mode)
		}
		for _, field := range strings.Split(*sizes, ",") {
			size, err := strconv.Atoi(field)
			if err != nil {
				log.Fatal(err)
			}
			if free, need := memAvailable(), (size-current)*perPodMB; free-need < *reserve {
				result.Stopped = fmt.Sprintf("did not go to %d pods: the Docker VM had %d MB of memory available, %d more pods were expected to take about %d MB, and the benchmark keeps %d MB free",
					size, free, size-current, need, *reserve)
				log.Print(result.Stopped)
				break
			}
			before := memAvailable()
			log.Printf("scaling to %d pods", size)
			k("scale", "deployment/demo", "--replicas="+strconv.Itoa(size))
			k("rollout", "status", "deployment/demo", "--timeout=900s")
			// Pods of the size before that are gone drop out of "polling" after 30s.
			if !waitAll(size, seq, 3*time.Minute) {
				live, have := holding(seq)
				log.Fatalf("at %d pods the fleet list shows %d polling and %d up to date", size, live, have)
			}
			if added := size - current; added > 0 {
				perPodMB = max(perPodMB, (before-memAvailable())/added)
			}
			current = size

			s := PropagationSize{Pods: size, MemAvailableMB: memAvailable()}
			if *modes != "pull" {
				s.Mode = mode
			}
			for i := range *changes {
				time.Sleep(rand.N(10 * time.Second))
				sent := time.Now()
				seq = change(fmt.Sprintf("bench-%s-%d-%d", mode, size, i))
				start := time.Now()
				if !waitAll(size, seq, time.Minute) {
					log.Fatalf("at %d pods, change %d did not reach every pod within a minute", size, i)
				}
				s.Seconds = append(s.Seconds, round(time.Since(start).Seconds(), 3))
				s.FromSend = append(s.FromSend, round(time.Since(sent).Seconds(), 3))
			}
			s.Changes, s.Stats = len(s.Seconds), stats(s.Seconds)
			log.Printf("%s, %d pods: %+v", mode, size, s.Stats)
			if *costs {
				fromSend := stats(s.FromSend)
				s.FromSendStats = &fromSend
				time.Sleep(15 * time.Second) // the last change's polls are over
				c := Cost{ChangesInMinute: costChanges}
				var conns []int
				before := counters()
				for range 12 {
					time.Sleep(5 * time.Second)
					conns = append(conns, int(counters()["flagpole_connections_open"]))
				}
				idle := counters()
				for i := range 6 { // six waits of ten seconds, a change before each but the last
					if i < costChanges {
						seq = change(fmt.Sprintf("bench-%s-%d-cost-%d", mode, size, i))
					}
					time.Sleep(10 * time.Second)
				}
				busy := counters()
				if !waitAll(size, seq, time.Minute) {
					log.Fatalf("at %d pods, the last change of the cost minute did not reach every pod", size)
				}
				slices.Sort(conns)
				c.StreamsOpen = int(idle["flagpole_streams_open"])
				c.ConnectionsOpen, c.ConnectionsRange = conns[len(conns)/2], []int{conns[0], conns[len(conns)-1]}
				c.IdleStatements = idle["flagpole_db_queries_total"] - before["flagpole_db_queries_total"]
				c.IdleRequests = idle["flagpole_feed_requests_total"] - before["flagpole_feed_requests_total"]
				c.BusyStatements = busy["flagpole_db_queries_total"] - idle["flagpole_db_queries_total"]
				c.BusyRequests = busy["flagpole_feed_requests_total"] - idle["flagpole_feed_requests_total"]
				c.StatementsPerChange = round(float64(c.BusyStatements-c.IdleStatements)/costChanges, 1)
				c.RequestsPerChange = round(float64(c.BusyRequests-c.IdleRequests)/costChanges, 1)
				s.Cost = &c
				log.Printf("%s, %d pods: %+v", mode, size, c)
			} else {
				s.FromSend = nil
			}
			result.Sizes = append(result.Sizes, s)
			save(*file, result) // after every size, so a later failure loses nothing
		}
	}
	if result.Stopped == "" {
		result.Stopped = "every requested size was measured; a one-node kind cluster runs at most 110 pods, and about 15 of them are the cluster's own and the platform's"
	}
	save(*file, result)
	k("scale", "deployment/demo", "--replicas=5")
}

// changer returns a function that makes one change: a new value for
// demo/greeting, sent to all pods at once, as `flagpole apply -immediate`
// sends it. The function returns the new version's number. k runs kubectl.
func changer(k func(...string) string, server string) func(value string) int64 {
	token := k("exec", "deploy/server", "--", "/app", "-new-token", "bench")
	return func(value string) int64 {
		body, _ := json.Marshal(map[string]any{
			"owners":    []string{"bench"},
			"configs":   map[string]any{"greeting": map[string]any{"schema": map[string]string{"type": "string"}, "value": value}},
			"immediate": true,
		})
		req, _ := http.NewRequest(http.MethodPut, server+"/v1/tenants/demo", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			log.Fatal(err)
		}
		defer resp.Body.Close()
		var reply struct {
			Applied []struct {
				Seq int64 `json:"seq"`
			} `json:"applied"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil || resp.StatusCode != http.StatusOK || len(reply.Applied) != 1 {
			log.Fatalf("change refused: status %d, %v", resp.StatusCode, err)
		}
		return reply.Applied[0].Seq
	}
}
