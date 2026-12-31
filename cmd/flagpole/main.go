// Command flagpole is the developer tool: it checks a directory of config
// files, locally and in CI, and submits a checked directory to the server.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const usage = `usage:
  flagpole validate <dir>                check every config file under <dir>
  flagpole apply [-server URL] <dir>     check <dir>, then submit it to the server

apply reads the caller's API token from the FLAGPOLE_TOKEN environment variable.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main without the process exit, so tests can call it. It returns the
// exit code: 0 for success, 1 when the files have problems or the server
// refused them, 2 for wrong usage.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "validate" && args[0] != "apply") {
		fmt.Fprint(stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	server := "" // only apply talks to a server
	if args[0] == "apply" {
		flags.StringVar(&server, "server", "http://127.0.0.1:8080", "base URL of the flagpole server")
	}
	if flags.Parse(args[1:]) != nil || flags.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	// apply validates first: nothing is sent unless every file is good.
	tenants, problems := load(flags.Arg(0))
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(stderr, p)
		}
		return 1
	}
	if args[0] == "apply" {
		return apply(server, os.Getenv("FLAGPOLE_TOKEN"), tenants, stdout, stderr)
	}
	configs := 0
	for _, t := range tenants {
		configs += len(t.Configs)
	}
	fmt.Fprintf(stdout, "ok: %d tenants, %d configs\n", len(tenants), configs)
	return 0
}

// A slow answer is an error, not a hang, in CI.
var client = &http.Client{Timeout: 30 * time.Second}

// apply sends each tenant to the server in its own request. The server
// applies a tenant completely or not at all. One refused tenant does not stop
// the others, but it makes the exit code 1.
func apply(server, token string, tenants []tenant, stdout, stderr io.Writer) int {
	if token == "" {
		// The token comes from the environment, not a flag, so it does not
		// end up in shell history or in the process list.
		fmt.Fprintln(stderr, "FLAGPOLE_TOKEN is not set")
		return 2
	}
	code := 0
	for _, t := range tenants {
		summary, err := applyTenant(server, token, t)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", t.Name, err)
			code = 1
			continue
		}
		fmt.Fprintf(stdout, "%s: %s\n", t.Name, summary)
	}
	return code
}

func applyTenant(server, token string, t tenant) (string, error) {
	body, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPut, server+"/v1/tenants/"+t.Name, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1000))
		return "", fmt.Errorf("refused (%s): %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var out struct {
		Applied []struct {
			Key string `json:"key"`
			Seq int64  `json:"seq"`
		} `json:"applied"`
		Unchanged int `json:"unchanged"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	summary := fmt.Sprintf("%d applied, %d unchanged", len(out.Applied), out.Unchanged)
	for _, v := range out.Applied {
		summary += fmt.Sprintf("\n  %s is now version %d", v.Key, v.Seq)
	}
	return summary, nil
}
