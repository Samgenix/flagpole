// Command bench measures what the README reports: how long a change takes to
// reach every pod, how many database queries a poll costs, how long a pod
// takes to start, and how the agent's two local stores compare. Each measurement writes its raw results as JSON to
// bench/results, and "plot" draws a chart beside each file.
//
//	go run ./bench propagation   (needs the kind cluster from scripts/bench.sh;
//	                              with -modes pull,push -costs it measures push against pull)
//	go run ./bench queries       (needs `make up`)
//	go run ./bench startup       (needs the kind cluster from scripts/bench.sh)
//	go run ./bench stores        (needs nothing: SQLite against Pebble on local disk)
//	go run ./bench plot
//
// `make bench` runs all of them.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const results = "bench/results"

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 {
		log.Fatal("usage: go run ./bench propagation|queries|startup|stores|plot")
	}
	args := os.Args[2:]
	switch os.Args[1] {
	case "propagation":
		propagation(args)
	case "queries":
		queries(args)
	case "startup":
		startup(args)
	case "stores":
		stores(args)
	case "plot":
		plot()
	default:
		log.Fatalf("unknown measurement %q", os.Args[1])
	}
}

// Meta is where and when a measurement ran. Every result file starts with it,
// so a number is never read without the machine it came from.
type Meta struct {
	Date        string  `json:"date"`
	Machine     string  `json:"machine"`
	Docker      string  `json:"docker"`
	DockerMemGB float64 `json:"docker_memory_gb"` // all containers on the machine share this
	Kind        string  `json:"kind"`
	Go          string  `json:"go"`
}

func meta() Meta {
	memBytes, _ := strconv.ParseFloat(out("sysctl", "-n", "hw.memsize"), 64)
	dockerMem, _ := strconv.ParseFloat(out("docker", "info", "--format", "{{.MemTotal}}"), 64)
	return Meta{
		Date: time.Now().UTC().Format(time.RFC3339),
		Machine: fmt.Sprintf("%s, %d cores, %.0f GB memory, %s/%s",
			out("sysctl", "-n", "machdep.cpu.brand_string"), runtime.NumCPU(), memBytes/(1<<30), runtime.GOOS, runtime.GOARCH),
		Docker:      "Docker " + out("docker", "info", "--format", "{{.ServerVersion}}, {{.NCPU}} CPUs"),
		DockerMemGB: math.Round(dockerMem/(1<<30)*100) / 100,
		Kind:        out("kind", "version"),
		Go:          runtime.Version(),
	}
}

// out runs a command and returns what it printed, or "unknown".
func out(name string, args ...string) string {
	b, err := exec.Command(name, args...).Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(b))
}

// run is out for a command that must work.
func run(name string, args ...string) string {
	b, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		log.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, b)
	}
	return strings.TrimSpace(string(b))
}

func save(name string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(results+"/"+name, append(b, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s/%s", results, name)
}

func load(name string, v any) bool {
	b, err := os.ReadFile(results + "/" + name)
	if err != nil {
		return false
	}
	if err := json.Unmarshal(b, v); err != nil {
		log.Fatalf("%s: %v", name, err)
	}
	return true
}

// Stats sums up samples. The percentiles are nearest-rank: the p-th is the
// smallest sample that at least p% of the samples do not exceed. With fewer
// than 100 samples the 99th is therefore the largest one.
type Stats struct {
	N                       int
	Min, P50, P90, P99, Max float64
}

func stats(samples []float64) Stats {
	if len(samples) == 0 {
		return Stats{}
	}
	s := append([]float64(nil), samples...)
	sort.Float64s(s)
	rank := func(p float64) float64 { return s[int(math.Ceil(p/100*float64(len(s))))-1] }
	return Stats{len(s), s[0], rank(50), rank(90), rank(99), s[len(s)-1]}
}

func round(x float64, places int) float64 {
	m := math.Pow(10, float64(places))
	return math.Round(x*m) / m
}
