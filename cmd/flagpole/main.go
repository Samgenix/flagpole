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
	"slices"
	"strings"
	"time"
)

const usage = `usage:
  flagpole validate <dir>
      check every config file under <dir>
  flagpole apply [-server URL] [-immediate] <dir>
      check <dir>, then submit it to the server. A change to a config goes to
      1% of the subscribed pods first; -immediate sends it to all at once.
  flagpole advance [-server URL] <tenant> <key>
      move the config's rollout to its next stage: 10%, 50%, 100%, then done
  flagpole pause [-server URL] <tenant> <key>
      keep the config's rollout at its stage until someone advances it
  flagpole rollback [-server URL] [-to <version>] <tenant> <key>
      undo the config's rollout, or with -to make that earlier version current again

All but validate read the caller's API token from the FLAGPOLE_TOKEN environment variable.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main without the process exit, so tests can call it. It returns the
// exit code: 0 for success, 1 when the files have problems or the server
// refused them, 2 for wrong usage.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || !slices.Contains([]string{"validate", "apply", "advance", "pause", "rollback"}, args[0]) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard) // a wrong flag prints the usage below, once
	var server string           // every command but validate talks to a server
	var immediate bool
	var to int64
	if command != "validate" {
		flags.StringVar(&server, "server", "http://127.0.0.1:8080", "base URL of the flagpole server")
	}
	if command == "apply" {
		flags.BoolVar(&immediate, "immediate", false, "send every change to all pods at once, with no stages")
	}
	if command == "rollback" {
		flags.Int64Var(&to, "to", 0, "the earlier version to make current again")
	}
	wantArgs := 2 // <tenant> <key>
	if command == "validate" || command == "apply" {
		wantArgs = 1 // <dir>
	}
	if flags.Parse(args[1:]) != nil || flags.NArg() != wantArgs {
		fmt.Fprint(stderr, usage)
		return 2
	}
	// The token comes from the environment, not a flag, so it does not end
	// up in shell history or in the process list.
	token := os.Getenv("FLAGPOLE_TOKEN")
	if command != "validate" && token == "" {
		fmt.Fprintln(stderr, "FLAGPOLE_TOKEN is not set")
		return 2
	}
	if wantArgs == 2 {
		return rollout(server, token, command, flags.Arg(0), flags.Arg(1), to, stdout, stderr)
	}

	// apply validates first: nothing is sent unless every file is good.
	tenants, problems := load(flags.Arg(0))
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(stderr, p)
		}
		return 1
	}
	if command == "apply" {
		return apply(server, token, immediate, tenants, stdout, stderr)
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
func apply(server, token string, immediate bool, tenants []tenant, stdout, stderr io.Writer) int {
	code := 0
	for _, t := range tenants {
		t.Immediate = immediate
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
	var out struct {
		Applied []struct {
			Key string `json:"key"`
			Seq int64  `json:"seq"`
		} `json:"applied"`
		Staged    []int64 `json:"staged"`
		Unchanged int     `json:"unchanged"`
	}
	if err := send(http.MethodPut, server+"/v1/tenants/"+t.Name, token, body, &out); err != nil {
		return "", err
	}
	summary := fmt.Sprintf("%d applied, %d unchanged", len(out.Applied), out.Unchanged)
	for _, v := range out.Applied {
		summary += fmt.Sprintf("\n  %s is now version %d", v.Key, v.Seq)
		if slices.Contains(out.Staged, v.Seq) {
			summary += ", going to 1% of pods first"
		}
	}
	return summary, nil
}

// rollout sends advance, pause or rollback for one config and prints what
// the server did.
func rollout(server, token, action, tenant, key string, to int64, stdout, stderr io.Writer) int {
	url := server + "/v1/tenants/" + tenant + "/configs/" + key + "/" + action
	if to != 0 {
		url += fmt.Sprintf("?to=%d", to)
	}
	var out struct {
		Rollout *struct {
			Seq     int64  `json:"seq"`
			Percent int    `json:"percent"`
			State   string `json:"state"`
		} `json:"rollout"`
		Version *struct {
			Seq int64 `json:"seq"`
		} `json:"version"`
	}
	if err := send(http.MethodPost, url, token, nil, &out); err != nil {
		fmt.Fprintf(stderr, "%s/%s: %v\n", tenant, key, err)
		return 1
	}
	fmt.Fprintf(stdout, "%s/%s: ", tenant, key)
	switch {
	case out.Version != nil && to != 0:
		fmt.Fprintf(stdout, "version %d restores version %d, for every pod\n", out.Version.Seq, to)
	case out.Version != nil:
		fmt.Fprintf(stdout, "version %d restores the value from before the rollout, for every pod\n", out.Version.Seq)
	case out.Rollout == nil:
		fmt.Fprintln(stdout, "the new version has reached every pod; the rollout is done")
	case out.Rollout.State == "paused":
		fmt.Fprintf(stdout, "version %d is paused at %d%% of pods\n", out.Rollout.Seq, out.Rollout.Percent)
	default:
		fmt.Fprintf(stdout, "version %d is now at %d%% of pods\n", out.Rollout.Seq, out.Rollout.Percent)
	}
	return 0
}

// send makes one request with the caller's token and decodes the JSON reply
// into out. A refusal comes back as an error that holds the server's reason.
func send(method, url, token string, body []byte, out any) error {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1000))
		return fmt.Errorf("refused (%s): %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
