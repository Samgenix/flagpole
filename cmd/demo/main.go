// Command demo is a small service that shows configs in use: it answers /
// with a greeting, /flag with a flag's state for one user and /variant with
// the user's variant of an experiment, all read through the flagpole client.
// /healthz says whether it can work with the configs it has.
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

// What this service reads, all from the tenant "demo": a string config, a
// flag and an experiment.
const (
	tenant          = "demo"
	greetingKey     = "greeting"
	defaultGreeting = "hello"
	flagKey         = "new_checkout"
	experimentKey   = "button_color"
)

func handler(c *client.Client) http.Handler {
	mux := http.NewServeMux()
	// Read on every request: a change shows up without a restart.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, c.String(tenant, greetingKey, defaultGreeting))
	})
	// GET /healthz: can this service do its job with the configs it has?
	// The pod's agent asks before each poll and passes the answer to the
	// server, which is how a rollout learns that a config that passed
	// validation still broke the service. Here "broken" is an empty greeting.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if c.String(tenant, greetingKey, defaultGreeting) == "" {
			http.Error(w, "the greeting is empty: nothing to answer with", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	// GET /flag?user=ada&country=NG answers on or off. The Node demo
	// (client-ts/demo) has the same route and gives the same user the same answer.
	mux.HandleFunc("GET /flag", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		attributes := map[string]string{"country": q.Get("country")}
		if c.Flag(tenant, flagKey, q.Get("user"), attributes, false) {
			fmt.Fprintln(w, "on")
		} else {
			fmt.Fprintln(w, "off")
		}
	})
	// GET /variant?user=ada answers with the user's variant of the experiment,
	// or "none" when there is no experiment.
	mux.HandleFunc("GET /variant", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, c.Variant(tenant, experimentKey, r.URL.Query().Get("user"), "none"))
	})
	return mux
}

func main() {
	// One JSON object per log line; this also covers every log.Print in the program.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	db := flag.String("db", "flagpole.db", "path of the SQLite file the agent writes")
	addr := flag.String("addr", "127.0.0.1:8000", "address to listen on")
	agent := flag.String("agent", "", "base URL of the agent in the same pod, e.g. http://127.0.0.1:8081, to report experiment exposures to; empty reports none")
	flag.Parse()

	c, err := client.OpenWithAgent(*db, *agent)
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	srv := &http.Server{Addr: *addr, Handler: handler(c), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("reading %s; listening on %s", *db, *addr)
	log.Fatal(srv.ListenAndServe())
}
