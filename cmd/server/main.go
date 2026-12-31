// Command server is the flagpole backend: it stores configs in Postgres,
// accepts changes from tenant owners and serves the change feed that agents
// poll, and the stream that tells them when to.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/control"
	"github.com/Samgenix/flagpole/internal/exposure"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/snapshot"
	"github.com/Samgenix/flagpole/internal/store"
)

func main() {
	// One JSON object per log line; this also covers every log.Print in the program.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	snapshotEvery := flag.Duration("snapshot-every", time.Minute, "how often to write every tenant's snapshot to object storage")
	feedCache := flag.Duration("feed-cache", 2*time.Second, "how long an answer to a feed request is reused; 0 asks the database on every poll")
	gateEvery := flag.Duration("gate-every", 2*time.Second, "how often the health gate looks at the rollouts in progress; 0 turns it off, and rollouts then move only by hand")
	kafka := flag.String("kafka", "", "comma-separated Kafka brokers to read exposure events from, e.g. 127.0.0.1:9092; empty reads none")
	newToken := flag.String("new-token", "", "create an API token for this person, print it once and exit")
	flag.Parse()

	s, err := store.Open(context.Background(), store.URL())
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()

	if *newToken != "" {
		token, err := control.NewToken(context.Background(), s, *newToken)
		if err != nil {
			log.Fatal(err)
		}
		// Standard output only, never the log. The server keeps a hash, so
		// this is the one time the token can be read.
		fmt.Println(token)
		return
	}

	// Snapshots run beside the HTTP server for as long as the process lives.
	objects, err := snapshot.Connect()
	if err != nil {
		log.Fatal(err)
	}
	go (&snapshot.Writer{Store: s, Client: objects, Bucket: snapshot.Bucket}).Run(context.Background(), *snapshotEvery)

	// Two packages, one server: control decides and records writes, api
	// serves the reads that agents and the status page make.
	// Both read the same list of pods: api records each poll in it, and
	// control measures a rollout's stage against it.
	mux := http.NewServeMux()
	pods := fleet.New()
	writes := control.Handler(s, pods)
	mux.Handle("/v1/tenants/", writes)
	mux.Handle("/v1/audit", writes)
	mux.Handle("/", api.Handler(s, pods, *feedCache))

	// The health gate runs beside the HTTP server too. It reads what the
	// agents' polls have reported and advances or rolls back by itself.
	if *gateEvery > 0 {
		go control.RunGate(context.Background(), s, pods, *gateEvery)
	}

	// The exposure consumer runs beside the HTTP server as well: it copies
	// exposure events from Kafka into Postgres, where /v1/exposures counts them.
	if *kafka != "" {
		go exposure.Run(context.Background(), s, strings.Split(*kafka, ","), exposure.Topic, exposure.Group)
	}

	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, ConnState: api.ConnState}
	log.Printf("listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}
