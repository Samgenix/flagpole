package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/Samgenix/flagpole/internal/schema"
)

// The directory layout this command reads:
//
//	configs/                 the directory given on the command line
//	  checkout/              one directory per tenant
//	    owners.yaml          who may change this tenant's configs
//	    timeout_ms.yaml      one file per config; the file name is its key
//
// A config file holds the schema and the value:
//
//	schema:
//	  type: number
//	value: 250

// tenant is one tenant directory, in the shape the server accepts as JSON.
type tenant struct {
	Name    string            `json:"-"`
	Owners  []string          `json:"owners"`
	Configs map[string]config `json:"configs"` // by key
}

type config struct {
	Schema json.RawMessage `json:"schema"`
	Value  json.RawMessage `json:"value"`
}

// load reads every tenant under root and checks every file. It returns all
// the problems it found, one line each, starting with the file's path. The
// tenants are only usable when there are no problems.
func load(root string) (tenants []tenant, problems []string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, []string{err.Error()}
	}
	for _, e := range entries {
		// Files beside the tenant directories (a README) and hidden entries are not configs.
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		t, p := loadTenant(filepath.Join(root, e.Name()), e.Name())
		tenants = append(tenants, t)
		problems = append(problems, p...)
	}
	if len(tenants) == 0 {
		problems = append(problems, root+": no tenant directories")
	}
	return tenants, problems
}

func loadTenant(dir, name string) (tenant, []string) {
	t := tenant{Name: name, Configs: map[string]config{}}
	var problems []string
	problem := func(path string, err error) { problems = append(problems, path+": "+err.Error()) }

	if err := schema.CheckName(name); err != nil {
		problem(dir, fmt.Errorf("tenant %v", err))
	}

	ownersPath := filepath.Join(dir, "owners.yaml")
	var err error
	if t.Owners, err = readOwners(ownersPath); err != nil {
		problem(ownersPath, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		problem(dir, err)
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		key, isYAML := strings.CutSuffix(e.Name(), ".yaml")
		switch {
		case e.Name() == "owners.yaml" || strings.HasPrefix(e.Name(), "."):
		case e.IsDir() || !isYAML:
			// Not skipped silently: a config saved as .yml would never be applied.
			problem(path, fmt.Errorf("not a config file (want <key>.yaml)"))
		default:
			if err := schema.CheckName(key); err != nil {
				problem(path, fmt.Errorf("config %v", err))
			}
			c, err := readConfig(path)
			if err != nil {
				problem(path, err)
			}
			t.Configs[key] = c
		}
	}
	return t, problems
}

func readOwners(path string) ([]string, error) {
	var file struct {
		Owners []string `yaml:"owners"`
	}
	if err := readYAML(path, &file); err != nil {
		return nil, err
	}
	if len(file.Owners) == 0 {
		return nil, fmt.Errorf("owners: want at least one name")
	}
	seen := map[string]bool{}
	for _, o := range file.Owners {
		if err := schema.CheckName(o); err != nil {
			return nil, fmt.Errorf("owners: %v", err)
		}
		if seen[o] {
			return nil, fmt.Errorf("owners: %q is listed twice", o)
		}
		seen[o] = true
	}
	return file.Owners, nil
}

func readConfig(path string) (config, error) {
	var file struct {
		Schema any `yaml:"schema"`
		Value  any `yaml:"value"`
	}
	if err := readYAML(path, &file); err != nil {
		return config{}, err
	}
	if file.Schema == nil {
		return config{}, fmt.Errorf("schema: missing")
	}
	if file.Value == nil {
		return config{}, fmt.Errorf("value: missing")
	}
	// The server stores JSON, so the YAML is converted once, here.
	var c config
	var err error
	if c.Schema, err = json.Marshal(file.Schema); err != nil {
		return c, fmt.Errorf("schema: cannot be written as JSON: %v", err)
	}
	if c.Value, err = json.Marshal(file.Value); err != nil {
		return c, fmt.Errorf("value: cannot be written as JSON: %v", err)
	}
	return c, schema.Validate(c.Schema, c.Value)
}

// readYAML decodes a file into v and rejects any field v does not have, so a
// misspelt "valeu:" is an error and not a silently missing value.
func readYAML(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("file is missing")
		}
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	return dec.Decode(v)
}
