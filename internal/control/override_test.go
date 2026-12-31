package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// override sends an emergency override of checkout/timeout_ms.
func (f *fixture) override(token, body string) (int, string) {
	f.t.Helper()
	return f.do("POST", "/v1/tenants/checkout/configs/timeout_ms/override", token, body)
}

// overridden returns the reason checkout/timeout_ms is marked with on
// GET /v1/configs, "" when it is not overridden, and its current value.
func (f *fixture) overridden() (reason, value string) {
	f.t.Helper()
	code, raw := f.do("GET", "/v1/configs", "", "")
	var out struct {
		Configs []struct {
			Tenant, Key, Override string
			Value                 json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(raw), &out); code != http.StatusOK || err != nil {
		f.t.Fatalf("GET /v1/configs: status %d, body %s, %v", code, raw, err)
	}
	for _, c := range out.Configs {
		if c.Tenant == "checkout" && c.Key == "timeout_ms" {
			return c.Override, string(c.Value)
		}
	}
	f.t.Fatalf("checkout/timeout_ms is not in %s", raw)
	return "", ""
}

func TestAnOverrideReachesEveryPodAtOnceAndIsMarkedUntilTheNextApply(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	pods := simPods(50)
	f.apply("checkout", alice, timeout(250))

	code, raw := f.override(alice, `{"value":900,"reason":"payment provider is slow"}`)
	if code != http.StatusOK {
		t.Fatalf("override: status %d, body %s", code, raw)
	}
	// No stages: it is for when waiting is the harm.
	f.pollAll(pods)
	if got := len(holding(pods, "900")); got != len(pods) {
		t.Errorf("%d of %d pods hold the override, want all", got, len(pods))
	}
	if got := f.rollouts(); len(got) != 0 {
		t.Errorf("an override started a rollout: %+v", got)
	}
	// The same write as apply: a new version by the token's person, with the
	// schema the config already had.
	vs := f.versions("checkout")
	if v := vs[len(vs)-1]; len(vs) != 2 || v.Author != "alice" || string(v.Value) != "900" || string(v.Schema) != `{"type": "number"}` {
		t.Fatalf("versions: %+v; want a second version with value 900 and the same schema", vs)
	}
	// The audit log says it was an override, by whom and why.
	log := f.audit("checkout")
	if e := log[len(log)-1]; e.Path != "override" || e.Person != "alice" || e.Outcome != "accepted" || !strings.Contains(e.Detail, "payment provider is slow") {
		t.Errorf("audit entry %+v; want path override, accepted, with the reason", e)
	}
	if reason, value := f.overridden(); reason != "payment provider is slow" || value != "900" {
		t.Errorf("config list: override %q, value %s; want the reason and 900", reason, value)
	}

	// Git still says 250. The next apply of the directory puts that back,
	// in stages like any change, and the mark goes.
	if code, out, raw := f.apply("checkout", alice, timeout(250)); code != http.StatusOK || len(out.Staged) != 1 {
		t.Fatalf("apply after the override: status %d, body %s; want one staged version", code, raw)
	}
	if reason, _ := f.overridden(); reason != "" {
		t.Errorf("after the next apply the config is still marked overridden (%q)", reason)
	}
}

func TestAnApplyThatAgreesWithAnOverrideRemovesTheMarkWithoutANewVersion(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout(250))
	if code, raw := f.override(alice, `{"value":900,"reason":"payment provider is slow"}`); code != http.StatusOK {
		t.Fatalf("override: status %d, body %s", code, raw)
	}

	// The fix is committed to Git with the same value.
	code, out, raw := f.apply("checkout", alice, timeout(900))
	if code != http.StatusOK || len(out.Applied) != 0 {
		t.Fatalf("apply of the same value: status %d, body %s; want no new version", code, raw)
	}
	if reason, _ := f.overridden(); reason != "" {
		t.Errorf("still marked overridden (%q) after Git agreed", reason)
	}
	log := f.audit("checkout")
	if e := log[len(log)-1]; e.Path != "apply" || !strings.Contains(e.Detail, "override") {
		t.Errorf("audit entry %+v; want the apply that ended the override", e)
	}
}

func TestARollbackEndsAnOverride(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	_, out, _ := f.apply("checkout", alice, timeout(250))
	f.override(alice, `{"value":900,"reason":"payment provider is slow"}`)

	if code, raw := f.do("POST", "/v1/tenants/checkout/configs/timeout_ms/rollback?to="+fmt.Sprint(out.Applied[0].Seq), alice, ""); code != http.StatusOK {
		t.Fatalf("rollback: status %d, body %s", code, raw)
	}
	if reason, value := f.overridden(); reason != "" || value != "250" {
		t.Errorf("after the rollback: override %q, value %s; want no mark and 250", reason, value)
	}
}

func TestAnOverrideIsRefused(t *testing.T) {
	f := start(t)
	alice, mallory := f.token("alice"), f.token("mallory")
	f.apply("checkout", alice, timeout(250))
	const good = `{"value":900,"reason":"payment provider is slow"}`

	for _, c := range []struct {
		name, token, body string
		status            int
		says              string
	}{
		{"without a token", "", good, http.StatusUnauthorized, "token"},
		{"from someone who is not an owner", mallory, good, http.StatusForbidden, "not an owner"},
		{"without a reason", alice, `{"value":900,"reason":"  "}`, http.StatusBadRequest, "reason"},
		{"with a value the schema refuses", alice, `{"value":"slow","reason":"x"}`, http.StatusBadRequest, "number"},
		{"with a field it does not know", alice, `{"value":900,"reason":"x","schema":{"type":"string"}}`, http.StatusBadRequest, "schema"},
		{"with the value it already has", alice, `{"value":250,"reason":"x"}`, http.StatusConflict, "already"},
	} {
		if code, raw := f.override(c.token, c.body); code != c.status || !strings.Contains(raw, c.says) {
			t.Errorf("%s: status %d, body %q; want %d mentioning %q", c.name, code, raw, c.status, c.says)
		}
	}
	if code, raw := f.do("POST", "/v1/tenants/checkout/configs/no_such/override", alice, good); code != http.StatusNotFound {
		t.Errorf("a config that does not exist: status %d, body %q; want 404", code, raw)
	}

	// While a change is rolling out, an override would have to be ordered
	// against it: refused, like a second apply.
	f.apply("checkout", alice, timeout(300))
	if code, raw := f.override(alice, good); code != http.StatusConflict || !strings.Contains(raw, "rollout") {
		t.Errorf("during a rollout: status %d, body %q; want 409 naming the rollout", code, raw)
	}

	// Nothing above wrote a version, and every refusal with a known person is logged.
	if vs := f.versions("checkout"); len(vs) != 2 {
		t.Errorf("versions: %+v; want only the two applies", vs)
	}
	rejected := 0
	for _, e := range f.audit("checkout") {
		if e.Path == "override" && e.Outcome == "rejected" {
			rejected++
		}
	}
	if rejected != 7 {
		t.Errorf("%d rejected overrides in the audit log, want 7", rejected)
	}
}
