package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Samgenix/flagpole/internal/api"
	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/store"
	"github.com/Samgenix/flagpole/internal/store/storetest"
)

var ctx = context.Background()

type fixture struct {
	t    *testing.T
	s    *store.Store
	pods *fleet.Fleet // what the server has heard from each pod
	url  string
}

// start runs the whole server as cmd/server wires it: this package's writes
// and package api's reads, sharing one list of pods.
func start(t *testing.T) *fixture {
	s := storetest.Open(t)
	pods := fleet.New()
	mux := http.NewServeMux()
	writes := Handler(s, pods)
	mux.Handle("/v1/tenants/", writes)
	mux.Handle("/v1/audit", writes)
	mux.Handle("/", api.Handler(s, pods, 0))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &fixture{t, s, pods, srv.URL}
}

// token makes a fresh random token for a person. No token is written in this file.
func (f *fixture) token(person string) string {
	f.t.Helper()
	token, err := NewToken(ctx, f.s, person)
	if err != nil {
		f.t.Fatal(err)
	}
	return token
}

func (f *fixture) do(method, path, token, body string) (int, string) {
	f.t.Helper()
	req, _ := http.NewRequest(method, f.url+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// apply submits a tenant and returns the status, the decoded reply and the raw body.
func (f *fixture) apply(tenant, token, body string) (int, applyResponse, string) {
	f.t.Helper()
	code, raw := f.do("PUT", "/v1/tenants/"+tenant, token, body)
	var out applyResponse
	if code == http.StatusOK {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			f.t.Fatalf("reply %q: %v", raw, err)
		}
	}
	return code, out, raw
}

func (f *fixture) versions(tenant string) []store.Version {
	f.t.Helper()
	changes, err := f.s.Changes(ctx, []string{tenant}, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	vs := []store.Version{}
	for _, c := range changes {
		vs = append(vs, c.Version)
	}
	return vs
}

func (f *fixture) audit(tenant string) []store.AuditEntry {
	f.t.Helper()
	entries, err := f.s.AuditLog(ctx, tenant)
	if err != nil {
		f.t.Fatal(err)
	}
	return entries
}

const timeout250 = `{"owners":["alice"],"configs":{"timeout_ms":{"schema":{"type":"number"},"value":250}}}`

func TestAnOwnersChangeIsAppliedAndLogged(t *testing.T) {
	f := start(t)
	alice := f.token("alice")

	code, out, raw := f.apply("checkout", alice, timeout250)
	if code != http.StatusOK || len(out.Applied) != 1 || out.Unchanged != 0 {
		t.Fatalf("apply: status %d, body %s; want 200 with one applied version", code, raw)
	}
	vs := f.versions("checkout")
	if len(vs) != 1 || vs[0].Key != "timeout_ms" || string(vs[0].Value) != "250" {
		t.Fatalf("stored versions: %+v", vs)
	}
	// The request named no author: it is the person the token belongs to.
	if vs[0].Author != "alice" {
		t.Errorf("author = %q, want alice", vs[0].Author)
	}
	log := f.audit("checkout")
	if len(log) != 1 || log[0].Person != "alice" || log[0].Outcome != "accepted" || !strings.Contains(log[0].Detail, "timeout_ms") {
		t.Errorf("audit log: %+v; want one accepted entry by alice naming timeout_ms", log)
	}
}

func TestANonOwnersChangeIsRejectedAndLogged(t *testing.T) {
	f := start(t)
	alice, mallory := f.token("alice"), f.token("mallory")
	f.apply("checkout", alice, timeout250)

	// Mallory has a valid token but is not an owner. She also tries to add
	// herself to the owners in the same request; that must not help.
	code, _, raw := f.apply("checkout", mallory,
		`{"owners":["alice","mallory"],"configs":{"timeout_ms":{"schema":{"type":"number"},"value":1}}}`)
	if code != http.StatusForbidden {
		t.Fatalf("non-owner: status %d, body %s; want 403", code, raw)
	}
	if vs := f.versions("checkout"); len(vs) != 1 {
		t.Errorf("a rejected change was stored: %+v", vs)
	}
	if code, _, _ := f.apply("checkout", mallory, timeout250); code != http.StatusForbidden {
		t.Errorf("mallory became an owner through her rejected request")
	}
	log := f.audit("checkout")
	if len(log) != 3 || log[1].Person != "mallory" || log[1].Outcome != "rejected" {
		t.Errorf("audit log: %+v; want alice's accepted change, then two rejected ones by mallory", log)
	}
}

func TestApplyingTheSameDirectoryTwiceCreatesNoNewVersions(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	body := `{"owners":["alice"],"configs":{
		"timeout_ms":{"schema":{"type":"number"},"value":250},
		"http_client":{"schema":{"type":"json","fields":{"retries":"number","region":"string"}},"value":{"retries":3,"region":"eu"}}}}`
	if code, out, raw := f.apply("checkout", alice, body); code != http.StatusOK || len(out.Applied) != 2 {
		t.Fatalf("first apply: status %d, body %s", code, raw)
	}

	// The same content again, the second time with the JSON keys in another order.
	reordered := `{"configs":{
		"http_client":{"value":{"region":"eu","retries":3},"schema":{"fields":{"region":"string","retries":"number"},"type":"json"}},
		"timeout_ms":{"value":250,"schema":{"type":"number"}}},"owners":["alice"]}`
	for _, again := range []string{body, reordered} {
		code, out, raw := f.apply("checkout", alice, again)
		if code != http.StatusOK || len(out.Applied) != 0 || out.Unchanged != 2 {
			t.Fatalf("repeat apply: status %d, body %s; want nothing applied and 2 unchanged", code, raw)
		}
	}
	if vs := f.versions("checkout"); len(vs) != 2 {
		t.Errorf("%d versions after applying the same content three times, want 2", len(vs))
	}
	if log := f.audit("checkout"); len(log) != 1 {
		t.Errorf("audit log has %d entries, want 1: an apply that changes nothing is not a change", len(log))
	}

	// Changing one config writes one version.
	changed := strings.Replace(body, `"value":250`, `"value":300`, 1)
	if _, out, raw := f.apply("checkout", alice, changed); len(out.Applied) != 1 || out.Applied[0].Key != "timeout_ms" || out.Unchanged != 1 {
		t.Errorf("after changing one config: %s; want only timeout_ms applied", raw)
	}
}

func TestAnInvalidConfigRejectsTheWholeRequest(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	code, _, raw := f.apply("checkout", alice, `{"owners":["alice"],"configs":{
		"good":{"schema":{"type":"number"},"value":1},
		"http_client":{"schema":{"type":"json","fields":{"retries":"number"}},"value":{"retries":"three"}}}}`)
	if code != http.StatusBadRequest || !strings.Contains(raw, "http_client") || !strings.Contains(raw, "retries") {
		t.Fatalf("status %d, body %q; want 400 naming http_client and retries", code, raw)
	}
	if vs := f.versions("checkout"); len(vs) != 0 {
		t.Errorf("part of a rejected request was stored: %+v", vs)
	}
	if log := f.audit("checkout"); len(log) != 1 || log[0].Outcome != "rejected" || log[0].Person != "alice" {
		t.Errorf("audit log: %+v; want one rejected entry by alice", log)
	}
}

func TestBadRequests(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	tests := []struct{ name, tenant, body, want string }{
		{"a tenant name with a capital", "Checkout", timeout250, "name"},
		{"an unknown field", "checkout", `{"owners":["alice"],"configs":{},"author":"bob"}`, "author"},
		{"no owners", "checkout", `{"owners":[],"configs":{}}`, "owners"},
		{"a bad owner name", "checkout", `{"owners":["Alice Smith"],"configs":{}}`, "Alice Smith"},
		{"a bad config key", "checkout", `{"owners":["alice"],"configs":{"a,b":{"schema":{"type":"number"},"value":1}}}`, "a,b"},
		{"a body that is not JSON", "checkout", `owners: [alice]`, "body"},
	}
	for _, tt := range tests {
		if code, _, raw := f.apply(tt.tenant, alice, tt.body); code != http.StatusBadRequest || !strings.Contains(raw, tt.want) {
			t.Errorf("%s: status %d, body %q; want 400 mentioning %q", tt.name, code, raw, tt.want)
		}
	}
	if vs := f.versions("checkout"); len(vs) != 0 {
		t.Errorf("a bad request stored something: %+v", vs)
	}
}

func TestOnlyAValidTokenIsAccepted(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	person, secret, _ := strings.Cut(alice, ".")

	bad := map[string]string{
		"no token":                   "",
		"a made-up secret":           person + "." + strings.Repeat("0", len(secret)),
		"the secret without a name":  secret,
		"a person without a token":   "nobody." + secret,
		"the right secret, cut":      alice[:len(alice)-1],
		"the right secret, extended": alice + "0",
	}
	for name, token := range bad {
		if code, _, raw := f.apply("checkout", token, timeout250); code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, body %s; want 401", name, code, raw)
		}
	}
	if vs := f.versions("checkout"); len(vs) != 0 {
		t.Errorf("a request without a valid token stored something: %+v", vs)
	}

	// A new token for the same person replaces the old one.
	renewed := f.token("alice")
	if code, _, _ := f.apply("checkout", alice, timeout250); code != http.StatusUnauthorized {
		t.Errorf("the replaced token still works: status %d", code)
	}
	if code, _, raw := f.apply("checkout", renewed, timeout250); code != http.StatusOK {
		t.Errorf("the new token: status %d, body %s", code, raw)
	}
}

func TestTheTokenIsStoredOnlyAsAHash(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	stored, err := f.s.TokenHash(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	_, secret, _ := strings.Cut(alice, ".")
	if len(stored) != 32 || bytes.Contains(stored, []byte(secret)) || bytes.Contains([]byte(alice), stored) {
		t.Errorf("stored %d bytes for the token; want a 32-byte SHA-256 hash that does not contain the secret", len(stored))
	}
	if len(secret) != 64 {
		t.Errorf("the secret is %d characters, want 64 (32 random bytes in hex)", len(secret))
	}
}

func TestOwnersCanChangeTheOwners(t *testing.T) {
	f := start(t)
	alice, bob := f.token("alice"), f.token("bob")
	f.apply("checkout", alice, timeout250)

	if code, _, _ := f.apply("checkout", bob, timeout250); code != http.StatusForbidden {
		t.Fatalf("bob before being added: status %d, want 403", code)
	}
	// Alice hands the tenant over to bob.
	handover := strings.Replace(timeout250, `["alice"]`, `["bob"]`, 1)
	if code, _, raw := f.apply("checkout", alice, handover); code != http.StatusOK {
		t.Fatalf("alice changing the owners: status %d, body %s", code, raw)
	}
	if code, _, raw := f.apply("checkout", bob, handover); code != http.StatusOK {
		t.Errorf("bob after being added: status %d, body %s", code, raw)
	}
	if code, _, _ := f.apply("checkout", alice, timeout250); code != http.StatusForbidden {
		t.Errorf("alice after removing herself: status %d, want 403", code)
	}
	log := f.audit("checkout")
	if len(log) < 3 || !strings.Contains(log[2].Detail, "owners") || !strings.Contains(log[2].Detail, "bob") {
		t.Errorf("audit log: %+v; want the third entry to record the new owners", log)
	}
}

func TestTheAuditLogNeedsAToken(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout250)

	if code, _ := f.do("GET", "/v1/audit?tenant=checkout", "", ""); code != http.StatusUnauthorized {
		t.Errorf("without a token: status %d, want 401", code)
	}
	code, raw := f.do("GET", "/v1/audit?tenant=checkout", alice, "")
	var out auditResponse
	if err := json.Unmarshal([]byte(raw), &out); code != http.StatusOK || err != nil || len(out.Entries) != 1 {
		t.Fatalf("status %d, body %s, %v; want one entry", code, raw, err)
	}
	if e := out.Entries[0]; e.Person != "alice" || e.Tenant != "checkout" || e.Path != "apply" || e.At.IsZero() {
		t.Errorf("entry %+v; want who, what, when and through which path", e)
	}
	// No reply ever contains a token.
	if strings.Contains(raw, alice) || strings.Contains(fmt.Sprint(f.audit("checkout")), alice) {
		t.Error("the audit log contains a token")
	}
}
