// Command flagpole is the developer tool: it checks a directory of config
// files, locally and in CI, before anything reaches the server.
package main

import (
	"fmt"
	"io"
	"os"
)

const usage = `usage:
  flagpole validate <dir>   check every config file under <dir>
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main without the process exit, so tests can call it. It returns the
// exit code: 0 for success, 1 when the files have problems, 2 for wrong usage.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 || args[0] != "validate" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	tenants, problems := load(args[1])
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(stderr, p)
		}
		return 1
	}
	configs := 0
	for _, t := range tenants {
		configs += len(t.Configs)
	}
	fmt.Fprintf(stdout, "ok: %d tenants, %d configs\n", len(tenants), configs)
	return 0
}
