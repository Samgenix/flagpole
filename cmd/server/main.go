// Command server is the flagpole backend: it stores configs in Postgres and
// serves the change feed that agents poll.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/store"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	flag.Parse()

	s, err := store.Open(context.Background(), store.URL())
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()

	srv := &http.Server{Addr: *addr, Handler: api.Handler(s), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}
