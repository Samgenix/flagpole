package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// StartupResult is bench/results/startup.json.
type StartupResult struct {
	Meta   Meta   `json:"meta"`
	Method string `json:"method"`
	// What a new agent has to read: every version the feed returns from 0,
	// against the latest version of each config in the snapshot.
	FeedVersions     int          `json:"feed_versions_from_zero"`
	SnapshotVersions int          `json:"snapshot_versions"`
	Runs             []StartupRun `json:"runs"`
}

type StartupRun struct {
	Snapshot bool `json:"snapshot"`  // the agent was given the snapshot location
	ServerUp bool `json:"server_up"` // the server was running
	Pods     int  `json:"pods"`      // pods started, one at a time
	// Empty when no pod became ready.
	PodSeconds []float64 `json:"pod_ready_seconds,omitempty"` // scale to 1 until the Deployment is available, timed on this machine
	AgentMS    []float64 `json:"agent_ready_ms,omitempty"`    // the agent's own log line: its start until it had configs
	From       string    `json:"agent_ready_from,omitempty"`  // where the agent says its configs came from
	PodStats   *Stats    `json:"pod_ready_seconds_stats,omitempty"`
	AgentStats *Stats    `json:"agent_ready_ms_stats,omitempty"`
	NotReady   string    `json:"not_ready,omitempty"`
}

// startup times how long a new demo pod takes to become Ready with and
// without the snapshot, with the server up and with it down.
func startup(args []string) {
	flags := flag.NewFlagSet("startup", flag.ExitOnError)
	cluster := flags.String("cluster", "flagpole-bench", "kind cluster to use")
	server := flags.String("server", "http://127.0.0.1:28081", "the server's address on this machine")
	pods := flags.Int("pods", 20, "pods to start in each run with the server up")
	history := flags.Int("history", 100, "versions of demo/greeting to write first, so the feed has a history to send")
	flags.Parse(args)

	kctl := []string{"--context", "kind-" + *cluster, "-n", "flagpole"}
	k := func(a ...string) string { return run("kubectl", append(kctl, a...)...) }

	// Two copies of the demo Deployment with no pods yet. One is as it is in
	// k8s/demo.yaml; the other's agent is given no snapshot location.
	manifest, err := os.ReadFile("k8s/demo.yaml")
	if err != nil {
		log.Fatal(err)
	}
	names := map[bool]string{true: "start-snapshot", false: "start-no-snapshot"}
	for snapshot, name := range names {
		m := strings.NewReplacer("name: demo\n", "name: "+name+"\n", "app: demo }", "app: "+name+" }", "replicas: 5", "replicas: 0").Replace(string(manifest))
		if !snapshot {
			m = strings.Replace(m, `"-snapshots=http://minio:9000/flagpole"`, `"-snapshots="`, 1)
		}
		apply := exec.Command("kubectl", append(kctl, "apply", "-f", "-")...)
		apply.Stdin = strings.NewReader(m)
		if b, err := apply.CombinedOutput(); err != nil {
			log.Fatalf("kubectl apply: %v\n%s", err, b)
		}
		defer k("delete", "deployment", name, "--wait=false")
	}

	result := StartupResult{Meta: meta(), Method: "One pod at a time: a copy of the demo Deployment is scaled from 0 to 1 and back. " +
		"pod_ready_seconds runs from just before `kubectl scale` to the return of `kubectl rollout status`, on the machine that runs the benchmark, " +
		"so it includes scheduling, starting two containers and the probes (the agent's startup probe runs every 1 s, the service's readiness probe every 2 s). " +
		"agent_ready_ms is the agent's own log line: from the start of its run loop until its file held configs. " +
		"Without the snapshot the agent is started with an empty -snapshots flag and must get everything from the server. " +
		"Before the first pod, the benchmark writes versions of demo/greeting so that the feed has a history; feed_versions_from_zero is what a new agent without a snapshot is sent."}
	// A history: the feed from 0 returns every version, the snapshot only the
	// latest. Then one snapshot interval (10 s in k8s/server.yaml) and a bit,
	// so the snapshot holds the last of them.
	change := changer(k, *server)
	for i := range *history {
		change(fmt.Sprintf("history-%d", i))
	}
	time.Sleep(15 * time.Second)
	var feed struct {
		Versions []json.RawMessage `json:"versions"`
	}
	resp, err := http.Get(*server + "/v1/changes?tenants=demo&after=0")
	if err != nil {
		log.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&feed)
	resp.Body.Close()
	result.FeedVersions = len(feed.Versions)
	result.SnapshotVersions = 1 // the benchmark cluster's demo tenant has one config, greeting

	// one starts a pod and returns how long it took, or false after limit.
	one := func(name string, limit string) (podSeconds, agentMS float64, from string, ok bool) {
		start := time.Now()
		k("scale", "deployment/"+name, "--replicas=1")
		err := exec.Command("kubectl", append(kctl, "rollout", "status", "deployment/"+name, "--timeout="+limit)...).Run()
		podSeconds = time.Since(start).Seconds()
		if err == nil {
			// The agent's line: {"time":...,"msg":"ready","from":"snapshot","ms":3.2}
			for _, line := range strings.Split(k("logs", "-l", "app="+name, "-c", "agent"), "\n") {
				var l struct {
					Msg, From string
					MS        float64
				}
				if json.Unmarshal([]byte(line), &l) == nil && l.Msg == "ready" {
					agentMS, from, ok = l.MS, l.From, true
				}
			}
		}
		k("scale", "deployment/"+name, "--replicas=0")
		// Until the pod is gone. Asked again and again, not `kubectl wait`:
		// one dropped connection ended an earlier run there.
		for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
			if out("kubectl", append(kctl, "get", "pods", "-l", "app="+name, "-o", "name")...) == "" {
				break
			}
		}
		return
	}
	measure := func(snapshot, serverUp bool, n int) {
		r := StartupRun{Snapshot: snapshot, ServerUp: serverUp, Pods: n}
		for range n {
			pod, ms, from, ok := one(names[snapshot], "60s")
			if !ok {
				r.NotReady = "the pod was not Ready 60 seconds after it was created"
				break
			}
			r.PodSeconds, r.AgentMS, r.From = append(r.PodSeconds, round(pod, 2)), append(r.AgentMS, round(ms, 1)), from
		}
		if len(r.PodSeconds) > 0 {
			p, a := stats(r.PodSeconds), stats(r.AgentMS)
			r.PodStats, r.AgentStats = &p, &a
		}
		log.Printf("snapshot=%v server_up=%v: %+v %+v %s", snapshot, serverUp, r.PodStats, r.AgentStats, r.NotReady)
		result.Runs = append(result.Runs, r)
	}

	// Alternate, so that drift on the machine falls on both alike.
	measure(true, true, *pods)
	measure(false, true, *pods)
	k("scale", "deployment/server", "--replicas=0")
	k("wait", "--for=delete", "pod", "-l", "app=server", "--timeout=60s")
	measure(true, false, 5)
	measure(false, false, 1)
	k("scale", "deployment/server", "--replicas=1")
	k("rollout", "status", "deployment/server", "--timeout=120s")
	save("startup.json", result)
}
