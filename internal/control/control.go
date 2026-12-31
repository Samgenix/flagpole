// Package control is the control plane: it decides who may change a tenant's
// configs, applies the change, and keeps the audit log.
package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/Samgenix/flagpole/internal/fleet"
	"github.com/Samgenix/flagpole/internal/schema"
	"github.com/Samgenix/flagpole/internal/store"
)

// applyRequest is one tenant directory: its owners file and its config files.
// It names no author; that is the person the token belongs to.
type applyRequest struct {
	Owners  []string                `json:"owners"`
	Configs map[string]store.Config `json:"configs"` // by key
	// Immediate sends every change to all pods at once, with no stages.
	Immediate bool `json:"immediate"`
}

type applyResponse struct {
	Applied   []store.Version `json:"applied"`   // the versions this request created
	Staged    []int64         `json:"staged"`    // those of them that go to the pods in stages
	Unchanged int             `json:"unchanged"` // configs already at the submitted value
}

type auditResponse struct {
	Entries []store.AuditEntry `json:"entries"`
}

// NewToken creates a token for a person, replacing any earlier one, and
// returns it. This is the only moment the token exists in readable form: the
// database keeps its SHA-256 hash.
//
// A token is "<person>.<64 hex characters>". The name says which row to look
// up; the 32 random bytes after it are the secret.
func NewToken(ctx context.Context, s *store.Store, person string) (string, error) {
	if err := schema.CheckName(person); err != nil {
		return "", err
	}
	secret := make([]byte, 32)
	rand.Read(secret) // crypto/rand: never fails, never predictable
	token := person + "." + hex.EncodeToString(secret)
	hash := sha256.Sum256([]byte(token))
	return token, s.SetTokenHash(ctx, person, hash[:])
}

// authenticate returns the person whose token the request carries, or "" when
// it carries no valid token.
func authenticate(r *http.Request, s *store.Store) (string, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", nil
	}
	person, _, _ := strings.Cut(token, ".")
	if schema.CheckName(person) != nil {
		return "", nil
	}
	stored, err := s.TokenHash(r.Context(), person)
	if err != nil {
		return "", err
	}
	// Constant time: how long the comparison takes says nothing about how
	// many leading bytes matched.
	hash := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(hash[:], stored) != 1 {
		return "", nil
	}
	return person, nil
}

// Handler serves the writes. pods is the list of pods that poll the server:
// a rollout's stage is measured against the pods that are there.
func Handler(s *store.Store, pods *fleet.Fleet) http.Handler {
	mux := http.NewServeMux()

	// requirePerson answers 401 and returns "" unless the request has a valid token.
	requirePerson := func(w http.ResponseWriter, r *http.Request) string {
		person, err := authenticate(r, s)
		if err != nil {
			serverError(w, err)
			return ""
		}
		if person == "" {
			// The token itself is never logged.
			log.Printf("%s %s from %s: no valid token", r.Method, r.URL.Path, r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "missing or invalid token", http.StatusUnauthorized)
		}
		return person
	}

	mux.HandleFunc("PUT /v1/tenants/{tenant}", func(w http.ResponseWriter, r *http.Request) {
		person := requirePerson(w, r)
		if person == "" {
			return
		}
		tenant := r.PathValue("tenant")
		if err := schema.CheckName(tenant); err != nil {
			http.Error(w, "tenant "+err.Error(), http.StatusBadRequest)
			return
		}
		// From here on the person and tenant are known, so every refusal is
		// written to the audit log.
		reject := func(status int, reason string) {
			if err := s.RecordRejection(r.Context(), person, tenant, "apply", reason); err != nil {
				serverError(w, err)
				return
			}
			http.Error(w, reason, status)
		}

		var req applyRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)) // 1 MiB is far more than a tenant needs
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			reject(http.StatusBadRequest, "body: "+err.Error())
			return
		}
		if err := check(req); err != nil {
			reject(http.StatusBadRequest, err.Error())
			return
		}

		// A change starts at the first stage unless the request says not to.
		var first store.Stage
		if !req.Immediate {
			first = store.Stage{Percent: Stages[0], Buckets: stageBuckets(Stages[0], 0, pods.Live(tenant))}
		}
		applied, staged, err := s.Apply(r.Context(), tenant, person, req.Owners, req.Configs, first, nil)
		if errors.Is(err, store.ErrNotOwner) {
			reject(http.StatusForbidden, person+" is not an owner of "+tenant)
			return
		}
		if errors.Is(err, store.ErrRolloutInProgress) {
			reject(http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, applyResponse{applied, staged, len(req.Configs) - len(applied)})
	})

	// Advance, pause or roll back one config's rollout, or override its value.
	mux.HandleFunc("POST /v1/tenants/{tenant}/configs/{key}/{action}", func(w http.ResponseWriter, r *http.Request) {
		person := requirePerson(w, r)
		switch {
		case person == "":
		case r.PathValue("action") == "override":
			override(w, r, s, person)
		default:
			rolloutAction(w, r, s, pods, person)
		}
	})

	mux.HandleFunc("GET /v1/audit", func(w http.ResponseWriter, r *http.Request) {
		if requirePerson(w, r) == "" {
			return
		}
		entries, err := s.AuditLog(r.Context(), r.URL.Query().Get("tenant"))
		if err != nil {
			serverError(w, err)
			return
		}
		writeJSON(w, auditResponse{entries})
	})

	return mux
}

type overrideRequest struct {
	Value  json.RawMessage `json:"value"`
	Reason string          `json:"reason"`
}

// override handles POST /v1/tenants/{tenant}/configs/{key}/override: an
// emergency change of one config's value, made outside Git. It is checked
// against the config's schema and written by store.Apply, as a change from
// Git is. person has a valid token.
func override(w http.ResponseWriter, r *http.Request, s *store.Store, person string) {
	tenant, key := r.PathValue("tenant"), r.PathValue("key")
	if schema.CheckName(tenant) != nil || schema.CheckName(key) != nil {
		http.NotFound(w, r)
		return
	}
	reject := func(status int, reason string) {
		if err := s.RecordRejection(r.Context(), person, tenant, "override", reason); err != nil {
			serverError(w, err)
			return
		}
		http.Error(w, reason, status)
	}

	var req overrideRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields() // the schema, above all: an override changes the value and nothing else
	if err := dec.Decode(&req); err != nil {
		reject(http.StatusBadRequest, "body: "+err.Error())
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" || len(req.Reason) > 500 {
		reject(http.StatusBadRequest, "reason: say in up to 500 characters why this cannot wait for a change in Git")
		return
	}
	history, err := s.History(r.Context(), tenant, key)
	if err != nil {
		serverError(w, err)
		return
	}
	if len(history) == 0 {
		// Only Git creates a config.
		reject(http.StatusNotFound, key+": no such config")
		return
	}
	latest := history[0].Version
	if err := schema.Validate(latest.Schema, req.Value); err != nil {
		reject(http.StatusBadRequest, fmt.Sprintf("config %q: %v", key, err))
		return
	}

	// The zero Stage: every pod at once. An override is for when waiting is
	// the harm, as a rollback is.
	applied, _, err := s.Apply(r.Context(), tenant, person, nil,
		map[string]store.Config{key: {Schema: latest.Schema, Value: req.Value}},
		store.Stage{}, &store.Override{Reason: req.Reason, From: latest.Seq})
	switch {
	case errors.Is(err, store.ErrNotOwner):
		reject(http.StatusForbidden, person+" is not an owner of "+tenant)
	case errors.Is(err, store.ErrRolloutInProgress), errors.Is(err, store.ErrVersionChanged):
		reject(http.StatusConflict, err.Error())
	case err != nil:
		serverError(w, err)
	case len(applied) == 0:
		reject(http.StatusConflict, key+" already has this value")
	default:
		writeJSON(w, rolloutResponse{Version: &applied[0]})
	}
}

// check validates everything in a request, as the flagpole command does
// before sending it. The server checks again because it cannot know that the
// request came from the command.
func check(req applyRequest) error {
	if err := schema.CheckOwners(req.Owners); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(req.Configs)) { // sorted, so the same request gives the same error
		if err := schema.CheckName(key); err != nil {
			return fmt.Errorf("config %v", err)
		}
		if err := schema.Validate(req.Configs[key].Schema, req.Configs[key].Value); err != nil {
			return fmt.Errorf("config %q: %v", key, err)
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// serverError logs the cause and keeps database details out of the response.
func serverError(w http.ResponseWriter, err error) {
	log.Print(err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}
