// Command demo is a small service that shows a config in use: it answers
// every request with a greeting read through the flagpole client.
package main

import (
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/Samgenix/flagpole/client"
)

// The config this service reads, and what it says when the config is not set.
const (
	tenant          = "demo"
	key             = "greeting"
	defaultGreeting = "hello"
)

func handler(c *client.Client) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Read on every request: a change shows up without a restart.
		fmt.Fprintln(w, c.String(tenant, key, defaultGreeting))
	})
}

func main() {
	// One JSON object per log line; this also covers every log.Print in the program.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	db := flag.String("db", "flagpole.db", "path of the SQLite file the agent writes")
	addr := flag.String("addr", "127.0.0.1:8000", "address to listen on")
	flag.Parse()

	c, err := client.Open(*db)
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	srv := &http.Server{Addr: *addr, Handler: handler(c), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("reading %s; listening on %s", *db, *addr)
	log.Fatal(srv.ListenAndServe())
}
