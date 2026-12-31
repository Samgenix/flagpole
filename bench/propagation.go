package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Samgenix/flagpole/internal/fleet"
)

// PropagationResult is bench/results/propagation.json.
type PropagationResult struct {
	Meta    Meta              `json:"meta"`
	Method  string            `json:"method"`
	Stopped string            `json:"stopped"` // why the largest fleet size is the largest
	Sizes   []PropagationSize `json:"sizes"`
}

type PropagationSize struct {
	Pods    int       `json:"pods"`    // Go demo pods, each with its own agent
	Changes int       `json:"changes"` // how many changes were timed
	Seconds []float64 `json:"seconds"` // one per change, in the order they were made
	Stats   Stats     `json:"stats"`
	// Memory the Docker VM had left once this many pods were running.
	MemAvailableMB int `json:"docker_mem_available_mb"`
}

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
		for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if live, have := holding(seq); live == pods && have == pods {
				return true
			}
		}
		return false
	}

	result := PropagationResult{Meta: meta(), Method: "A change is a new value of demo/greeting sent to all pods at once. " +
		"The clock starts when the server's answer to the change arrives and stops when the server's fleet list, read every 100 ms, " +
		"first shows every pod reporting a cursor at or past the new version, which an agent does right after writing the version to its SQLite file. " +
		"Both times are taken on the machine that runs the benchmark. Between changes the benchmark waits a random 0 to 10 seconds. " +
		"The fleet is Go demo pods only (the Node demo is scaled to zero), on a one-node kind cluster. " +
		"Not included: the up to 1 second a client library takes to notice that the file changed. " +
		"The first attempt, logged in propagation-attempt-1.log, kept 800 MB free and went on from 25 to 50 pods; the Docker VM, whose swap was already full, stopped answering and that run was ended by hand. " +
		"The reserve has been 1,500 MB since."}
	// Only the Go demo pods are the fleet, so the count is exact.
	k("scale", "deployment/demo-node", "--replicas=0")

	current, perPodMB := 0, 25 // a first guess at a pod's memory; replaced by what is measured
	seq := change("bench-start")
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
		for i := range *changes {
			time.Sleep(rand.N(10 * time.Second))
			seq = change(fmt.Sprintf("bench-%d-%d", size, i))
			start := time.Now()
			if !waitAll(size, seq, time.Minute) {
				log.Fatalf("at %d pods, change %d did not reach every pod within a minute", size, i)
			}
			s.Seconds = append(s.Seconds, round(time.Since(start).Seconds(), 2))
		}
		s.Changes, s.Stats = len(s.Seconds), stats(s.Seconds)
		log.Printf("%d pods: %+v", size, s.Stats)
		result.Sizes = append(result.Sizes, s)
		save("propagation.json", result) // after every size, so a later failure loses nothing
	}
	if result.Stopped == "" {
		result.Stopped = "every requested size was measured; a one-node kind cluster runs at most 110 pods, and about 15 of them are the cluster's own and the platform's"
	}
	save("propagation.json", result)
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
