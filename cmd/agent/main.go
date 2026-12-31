// Command agent is the flagpole sidecar: it polls the server's change feed
// and writes configs to a SQLite file shared with the service container (or,
// with -store pebble, to a store only the agent can read; see decision 48). A
// new pod fills the file from a snapshot first, so it can start while the
// server is down.
package main

import (
	"context"
	"flag"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Samgenix/flagpole/internal/agent"
)

func main() {
	// One JSON object per log line; this also covers every log.Print in the program.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	server := flag.String("server", "http://127.0.0.1:8080", "base URL of the flagpole server")
	tenants := flag.String("tenants", "", "comma-separated tenants to sync (required)")
	snapshots := flag.String("snapshots", "", "URL of the folder of snapshot files, e.g. http://127.0.0.1:9000/flagpole; empty loads none")
	db := flag.String("db", "flagpole.db", "path of the SQLite file to write")
	storeName := flag.String("store", "sqlite", "local store: sqlite, or pebble. pebble exists to be measured against sqlite: -db is then a directory, and the client libraries cannot read it")
	health := flag.String("health", "", "URL of the service container's health endpoint, e.g. http://127.0.0.1:8000/healthz; probed before each poll and reported to the server; empty probes nothing")
	kafka := flag.String("kafka", "", "comma-separated Kafka brokers to publish exposure events to, e.g. 127.0.0.1:9092; empty drops them")
	stream := flag.Bool("stream", false, "push delivery: also keep the server's change stream open and sync as soon as it says something changed; the agent still polls, and polling alone delivers whenever the stream is down")
	addr := flag.String("addr", "127.0.0.1:8081", "address to serve /readyz on and to take exposure events on")
	// In Kubernetes a container's hostname is its pod's name.
	hostname, _ := os.Hostname()
	pod := flag.String("pod", hostname, "name this agent reports to the server")
	flag.Parse()
	if *tenants == "" {
		log.Fatal("-tenants is required")
	}

	var conn agent.Store
	var err error
	switch *storeName {
	case "sqlite":
		conn, err = agent.Open(*db)
	case "pebble":
		conn, err = agent.OpenPebble(*db)
	default:
		log.Fatalf("-store %q: want sqlite or pebble", *storeName)
	}
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	a := &agent.Agent{Server: *server, Pod: *pod, Tenants: strings.Split(*tenants, ","), Snapshots: *snapshots, Health: *health, DB: conn, Interval: agent.PollInterval, Stream: *stream}

	if *kafka != "" {
		// This does not connect yet: the agent starts and syncs configs
		// whether or not Kafka is up.
		if a.Kafka, err = agent.NewProducer(strings.Split(*kafka, ","), agent.Topic, agent.ExposureBuffer); err != nil {
			log.Fatal(err)
		}
		defer a.Kafka.Close()
	}

	srv := &http.Server{Addr: *addr, Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { log.Fatal(srv.ListenAndServe()) }()

	// Kubernetes stops a container with SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Printf("syncing %s from %s into %s; /readyz on %s", *tenants, *server, *db, *addr)
	if err := a.Run(ctx); err != nil {
		log.Print(err) // not Fatal, so the deferred Close runs
	}
}
