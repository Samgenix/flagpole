package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// validate runs "flagpole validate dir" and returns its exit code and output.
func validate(dir string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run([]string{"validate", dir}, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestValidateAcceptsAValidDirectory(t *testing.T) {
	// The second directory is the example in the repository, so it cannot go stale.
	for _, dir := range []string{"testdata/good", "../../configs"} {
		code, stdout, stderr := validate(dir)
		if code != 0 || !strings.HasPrefix(stdout, "ok: ") {
			t.Errorf("validate %s: exit %d, stdout %q, stderr %q; want exit 0", dir, code, stdout, stderr)
		}
	}
}

func TestValidateNamesTheFileAndField(t *testing.T) {
	tests := []struct {
		dir  string
		want []string // each must appear in the output
	}{
		{"testdata/wrong_type", []string{filepath.Join("checkout", "timeout_ms.yaml"), "value", "want number, got string"}},
		{"testdata/unknown_field", []string{filepath.Join("checkout", "http_client.yaml"), `"colour"`, "not in the schema"}},
		{"testdata/missing_owners", []string{filepath.Join("checkout", "owners.yaml"), "missing"}},
	}
	for _, tt := range tests {
		code, _, stderr := validate(tt.dir)
		if code != 1 {
			t.Errorf("validate %s: exit %d, want 1", tt.dir, code)
		}
		for _, want := range tt.want {
			if !strings.Contains(stderr, want) {
				t.Errorf("validate %s: output %q does not mention %q", tt.dir, stderr, want)
			}
		}
	}
}

// Smaller mistakes, each written into a temporary directory.
func TestValidateRejects(t *testing.T) {
	const owners = "owners:\n  - alice\n"
	const number = "schema:\n  type: number\nvalue: 1\n"
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"a misspelt key in a config file", map[string]string{"checkout/owners.yaml": owners, "checkout/x.yaml": "schema:\n  type: number\nvaleu: 1\n"}, "valeu"},
		{"no value", map[string]string{"checkout/owners.yaml": owners, "checkout/x.yaml": "schema:\n  type: number\n"}, "value: missing"},
		{"no schema", map[string]string{"checkout/owners.yaml": owners, "checkout/x.yaml": "value: 1\n"}, "schema: missing"},
		{"an unknown type", map[string]string{"checkout/owners.yaml": owners, "checkout/x.yaml": "schema:\n  type: float\nvalue: 1\n"}, "float"},
		{"an empty owners list", map[string]string{"checkout/owners.yaml": "owners: []\n", "checkout/x.yaml": number}, "at least one"},
		{"an owner listed twice", map[string]string{"checkout/owners.yaml": "owners: [alice, alice]\n", "checkout/x.yaml": number}, "twice"},
		{"a bad owner name", map[string]string{"checkout/owners.yaml": "owners: [Alice Smith]\n", "checkout/x.yaml": number}, "Alice Smith"},
		{"a bad tenant name", map[string]string{"Check Out/owners.yaml": owners, "Check Out/x.yaml": number}, "tenant name"},
		{"a bad config key", map[string]string{"checkout/owners.yaml": owners, "checkout/Time Out.yaml": number}, "config name"},
		{"a flag above 100%", map[string]string{"checkout/owners.yaml": owners, "checkout/x.yaml": "schema:\n  type: flag\nvalue:\n  rollout: 150\n"}, "rollout"},
		{"a flag rule with a number where text is wanted", map[string]string{"checkout/owners.yaml": owners, "checkout/x.yaml": "schema:\n  type: flag\nvalue:\n  rollout: 5\n  rules:\n    - attribute: age\n      in: [18]\n      on: true\n"}, "in"},
		{"experiment weights that do not add up to 100", map[string]string{"checkout/owners.yaml": owners, "checkout/x.yaml": "schema:\n  type: experiment\nvalue:\n  variants:\n    - name: a\n      weight: 50\n    - name: b\n      weight: 25\n"}, "add up to 75"},
		{"a .yml file", map[string]string{"checkout/owners.yaml": owners, "checkout/x.yml": number}, "x.yml: not a config file"},
		{"no tenants", map[string]string{"README.md": "hello"}, "no tenant directories"},
	}
	for _, tt := range tests {
		root := t.TempDir()
		for path, content := range tt.files {
			full := filepath.Join(root, path)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if code, _, stderr := validate(root); code != 1 || !strings.Contains(stderr, tt.want) {
			t.Errorf("%s: exit %d, output %q; want exit 1 mentioning %q", tt.name, code, stderr, tt.want)
		}
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"validate"}, {"frobnicate", "x"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage") {
			t.Errorf("run(%q): exit %d, stderr %q; want exit 2 and the usage text", args, code, errOut.String())
		}
	}
	if code, _, _ := validate("testdata/no_such_directory"); code != 1 {
		t.Errorf("a directory that does not exist: exit %d, want 1", code)
	}
}
