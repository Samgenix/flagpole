package client

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/Samgenix/flagpole/internal/agent"
)

// write puts one config version into the file the way the agent does.
func write(t *testing.T, path string, seq int64, key, value string) {
	t.Helper()
	db, err := agent.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := agent.Version{Seq: seq, Tenant: "checkout", Key: key, Schema: json.RawMessage(`{}`), Value: json.RawMessage(value)}
	if err := agent.Apply(context.Background(), db, []agent.Version{v}, seq); err != nil {
		t.Fatal(err)
	}
}

func TestGettersReturnTheValueOrTheDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flagpole.db")
	write(t, path, 1, "new_ui", `true`)
	write(t, path, 2, "timeout_ms", `250`)
	write(t, path, 3, "greeting", `"hi"`)
	write(t, path, 4, "http", `{"retries":3}`)

	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if got := c.Bool("checkout", "new_ui", false); got != true {
		t.Errorf("Bool = %v, want true", got)
	}
	if got := c.Number("checkout", "timeout_ms", 1); got != 250 {
		t.Errorf("Number = %v, want 250", got)
	}
	if got := c.String("checkout", "greeting", "default"); got != "hi" {
		t.Errorf("String = %q, want hi", got)
	}
	if got := c.JSON("checkout", "http", json.RawMessage(`{}`)); string(got) != `{"retries":3}` {
		t.Errorf("JSON = %s, want the stored object", got)
	}

	// A config that is not in the file gives the caller's default.
	if got := c.String("checkout", "missing", "default"); got != "default" {
		t.Errorf("missing key: String = %q, want the default", got)
	}
	if got := c.Number("other-tenant", "timeout_ms", 1); got != 1 {
		t.Errorf("missing tenant: Number = %v, want the default 1", got)
	}
	if got := c.JSON("checkout", "missing", json.RawMessage(`[]`)); string(got) != `[]` {
		t.Errorf("missing key: JSON = %s, want the default", got)
	}
	// So does a config of another type: a wrong default beats a crash.
	if got := c.Bool("checkout", "timeout_ms", true); got != true {
		t.Errorf("number read as Bool = %v, want the default true", got)
	}
	if got := c.String("checkout", "timeout_ms", "default"); got != "default" {
		t.Errorf("number read as String = %q, want the default", got)
	}
}

func TestRefreshesWhenTheFileChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flagpole.db")
	write(t, path, 1, "greeting", `"hi"`)

	c, err := open(path, 10*time.Millisecond, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := c.String("checkout", "greeting", ""); got != "hi" {
		t.Fatalf("at open: %q, want hi", got)
	}

	write(t, path, 2, "greeting", `"hello"`)
	write(t, path, 3, "added_later", `true`)

	deadline := time.Now().Add(2 * time.Second)
	for c.String("checkout", "greeting", "") != "hello" || !c.Bool("checkout", "added_later", false) {
		if time.Now().After(deadline) {
			t.Fatalf("2s after the file changed the client still has greeting %q", c.String("checkout", "greeting", ""))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestOpenFailsWhenThereIsNoFile(t *testing.T) {
	if c, err := Open(filepath.Join(t.TempDir(), "nothing.db")); err == nil {
		c.Close()
		t.Fatal("Open succeeded on a file that does not exist")
	}
}
