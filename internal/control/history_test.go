package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Samgenix/flagpole/internal/store"
)

func TestHistoryListsEveryVersionNewestFirstWithWhatChanged(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	const flag = `{"owners":["alice"],"configs":{"new_checkout":{"schema":{"type":"flag"},"value":%s}}}`
	f.apply("checkout", alice, strings.Replace(flag, "%s", `{"rollout":10}`, 1))
	f.apply("checkout", alice, strings.Replace(flag, "%s", `{"rollout":20,"rules":[{"attribute":"country","in":["NG"],"on":true}]}`, 1))
	if code, raw := f.do("POST", "/v1/tenants/checkout/configs/new_checkout/rollback", alice, ""); code != http.StatusOK {
		t.Fatalf("rollback: status %d, body %s", code, raw)
	}

	code, raw := f.do("GET", "/v1/configs/checkout/new_checkout", "", "") // reading needs no token
	var out struct {
		Versions []struct {
			store.Version
			Rollout string
			Changed []string
		}
	}
	if err := json.Unmarshal([]byte(raw), &out); code != http.StatusOK || err != nil || len(out.Versions) != 3 {
		t.Fatalf("history: status %d, body %s, %v; want three versions", code, raw, err)
	}
	v := out.Versions
	if v[0].Seq < v[1].Seq || v[1].Seq < v[2].Seq || v[2].Author != "alice" || v[2].CreatedAt.IsZero() {
		t.Errorf("versions %+v; want newest first, each with its author and time", v)
	}
	// The first version has nothing before it; the second changed one field
	// and added one; the third is the copy that the rollback wrote.
	if len(v[2].Changed) != 0 {
		t.Errorf("first version changed %q, want nothing", v[2].Changed)
	}
	want := []string{`rollout: 10 → 20`, `rules: added [{"in": ["NG"], "on": true, "attribute": "country"}]`}
	if strings.Join(v[1].Changed, "|") != strings.Join(want, "|") || v[1].Rollout != store.RolledBack {
		t.Errorf("second version: changed %q, rollout %q; want %q, rolled back", v[1].Changed, v[1].Rollout, want)
	}
	if len(v[0].Changed) != 2 || v[0].Changed[0] != `rollout: 20 → 10` || !strings.HasPrefix(v[0].Changed[1], "rules: removed") {
		t.Errorf("third version changed %q; want the second version undone", v[0].Changed)
	}

	if code, _ := f.do("GET", "/v1/configs/checkout/no_such", "", ""); code != http.StatusNotFound {
		t.Errorf("history of a config that does not exist: status %d, want 404", code)
	}
}

func TestTheAuditLogWithoutATenantListsEveryTenant(t *testing.T) {
	f := start(t)
	alice := f.token("alice")
	f.apply("checkout", alice, timeout250)
	f.apply("search", alice, timeout250)

	code, raw := f.do("GET", "/v1/audit", alice, "")
	var out auditResponse
	if err := json.Unmarshal([]byte(raw), &out); code != http.StatusOK || err != nil || len(out.Entries) != 2 {
		t.Fatalf("status %d, body %s, %v; want the entries of both tenants", code, raw, err)
	}
}
