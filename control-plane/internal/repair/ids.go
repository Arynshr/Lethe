// Package repair holds the unified repair use cases (forget, rollback): creation, plan policy, evaluation chaining and
// the approval gate. It talks to storage only through store and decides only through the pure policy package.
package repair

import (
	"encoding/json"
	"sort"
	"unicode"
	"unicode/utf8"

	"lethe/control-plane/internal/registry"
)

// Limits (SEC-API-03).
const (
	MaxForgetIDs = 10000
	MaxIDLen     = 256
	// BodyCap bounds the create request: MAX_FORGET_IDS × (max ID length + JSON quoting) plus envelope.
	BodyCap = int64(MaxForgetIDs*(MaxIDLen+4) + 8192)
)

// NormalizeIDs validates and deduplicates sample IDs by exact bytes, returning a sorted list. IDs exist only in memory
// and in the id_list artifact; they are never logged or put in errors (SEC-DATA-10).
func NormalizeIDs(in []string) ([]string, error) {
	if len(in) == 0 || len(in) > MaxForgetIDs {
		return nil, registry.ErrValidation
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, id := range in {
		if id == "" || len(id) > MaxIDLen || !utf8.ValidString(id) {
			return nil, registry.ErrValidation
		}
		for _, r := range id {
			if unicode.IsControl(r) {
				return nil, registry.ErrValidation
			}
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// EncodeIDList is the canonical id_list artifact body (JSON only, SEC-ART-01).
func EncodeIDList(ids []string) ([]byte, error) {
	return json.Marshal(struct {
		IDs []string `json:"ids"`
	}{ids})
}
