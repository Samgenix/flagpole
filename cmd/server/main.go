// Command server is the flagpole backend: it stores configs in Postgres,
// accepts changes from tenant owners and serves the change feed that agents poll.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/control"
	"github.com/Samgenix/flagpole/internal/store"
)

func main() {
	// One JSON object per log line; this also covers every log.Print in the program.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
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

	// Two packages, one server: control decides and records writes, api
	// serves the reads that agents and the status page make.
	mux := http.NewServeMux()
	writes := control.Handler(s)
	mux.Handle("/v1/tenants/", writes)
	mux.Handle("/v1/audit", writes)
	mux.Handle("/", api.Handler(s))

	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}
