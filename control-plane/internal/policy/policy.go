// Package policy is pure decision logic for the repair lifecycle: no I/O, no clock, no globals that mutate
// (instructions.md §5). Every function fails closed: unknown or missing input is ErrIndeterminate (SEC-AUTHZ-07).
package policy

import (
	"errors"
	"sort"

	"github.com/google/uuid"
)

// Sentinel errors, mapped centrally by the API.
var (
	ErrIndeterminate      = errors.New("policy indeterminate")                 // → policy_indeterminate
	ErrDenied             = errors.New("policy denied")                        // → policy_denied
	ErrBaseMoved          = errors.New("base moved")                           // → base_moved
	ErrSelfApproval       = errors.New("self approval")                        // → forbidden (SEC-AUTHZ-04)
	ErrNotPending         = errors.New("not pending approval")                 // → conflict
	ErrNoStrategy         = errors.New("no eligible strategy")                 // → no_eligible_strategy
	ErrCountMismatch      = errors.New("plan counts do not match the request") // → plan denied (count_mismatch)
	ErrDuplicateAttempt   = errors.New("duplicate repair attempt")
	ErrAttemptBudget      = errors.New("repair attempt budget exhausted")
	ErrStrategyIneligible = errors.New("strategy ineligible")
)

// Guarantee mirrors contracts/enums.json.
type Guarantee string

// Guarantee values.
const (
	Exact       Guarantee = "exact"
	Approximate Guarantee = "approximate"
)

// Required guarantee values on a repair request.
const (
	RequireAny   = "any"
	RequireExact = "exact"
)

// unlearnSpec describes what the platform knows about a strategy's unlearn capability. The path table (path →
// guarantee class) is a platform constant, not worker-reported, so a worker cannot declare its own path exact
// (lethe.md §7.5, ADR-0004 §1). A strategy with no entry here is not unlearn-capable: enabling one requires its
// entry first. Any path absent from a known strategy's table is denied, never guessed.
type unlearnSpec struct {
	paths  map[string]Guarantee
	minVer [3]int
}

var unlearnStrategies = map[string]unlearnSpec{
	"sisa":              {paths: map[string]Guarantee{"sisa_unlearn": Exact}, minVer: [3]int{1, 1, 0}},
	"gradient_reversal": {paths: map[string]Guarantee{"gradient_reversal": Approximate}, minVer: [3]int{1, 0, 0}},
	"fisher_diag":       {paths: map[string]Guarantee{"fisher_diag": Approximate}, minVer: [3]int{1, 0, 0}},
	// nb_decrement removes rows exactly up to float64 rounding, but the exactness rule (lethe.md §7.5) is defined for
	// SISA with bit-identical shards. Until ADR-0013's decision is approved it is stored as Approximate; promoting it
	// is a one-word change here plus the manifest's exact_unlearning flag.
	"nb_decrement": {paths: map[string]Guarantee{"nb_decrement": Approximate}, minVer: [3]int{1, 0, 0}},
}

// ParseVersion parses MAJOR.MINOR.PATCH (each ≤ 4 digits).
func ParseVersion(s string) ([3]int, bool) {
	var v [3]int
	part, n, digits := 0, 0, 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '.' {
			if digits == 0 || part > 2 {
				return v, false
			}
			v[part] = n
			part, n, digits = part+1, 0, 0
			continue
		}
		if s[i] < '0' || s[i] > '9' || digits >= 4 {
			return v, false
		}
		n, digits = n*10+int(s[i]-'0'), digits+1
	}
	return v, part == 3
}

func less(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// Bounds for the drift significance level (configuration default, optional per-upload override).
const (
	DriftAlphaMin = 1e-6
	DriftAlphaMax = 0.1
)

// trainStrategies is the platform-constant allowlist of strategies able to execute strategy train jobs. A strategy
// absent here (every Phase 3 stub) can be registered and even enabled but never receives a train job.
var trainStrategies = map[string][3]int{"sisa": {1, 0, 0}}

// SupportsTrain reports whether (name, version) can execute strategy train jobs (ADR-0004 §1).
func SupportsTrain(name, version string) bool {
	floor, ok := trainStrategies[name]
	v, vok := ParseVersion(version)
	return ok && vok && !less(v, floor)
}

// SupportsUnlearn reports whether (name, version) can execute repair unlearning.
func SupportsUnlearn(name, version string) bool {
	sp, ok := unlearnStrategies[name]
	v, vok := ParseVersion(version)
	return ok && vok && !less(v, sp.minVer)
}

// PathClass returns the platform-declared guarantee class of a strategy's path. ok is false when the strategy or
// the path is unknown (callers deny or treat as indeterminate; never guess a class).
func PathClass(name, path string) (Guarantee, bool) {
	sp, ok := unlearnStrategies[name]
	if !ok {
		return "", false
	}
	g, ok := sp.paths[path]
	return g, ok
}

func knownStrategy(name string) bool {
	_, ok := unlearnStrategies[name]
	return ok
}

// Candidate is an enabled, registered strategy considered for a request.
type Candidate struct {
	ID            uuid.UUID
	Name, Version string
	Exact         bool // manifest exact_unlearning
}

// SelectStrategy picks deterministically: unlearn-capable only; exact required → exact only; prefer exact, then
// name, then highest version.
func SelectStrategy(cands []Candidate, required string) (Candidate, error) {
	if required != RequireAny && required != RequireExact {
		return Candidate{}, ErrIndeterminate
	}
	var ok []Candidate
	for _, c := range cands {
		if !SupportsUnlearn(c.Name, c.Version) || (required == RequireExact && !c.Exact) {
			continue
		}
		ok = append(ok, c)
	}
	if len(ok) == 0 {
		return Candidate{}, ErrNoStrategy
	}
	sort.Slice(ok, func(i, j int) bool {
		if ok[i].Exact != ok[j].Exact {
			return ok[i].Exact
		}
		if ok[i].Name != ok[j].Name {
			return ok[i].Name < ok[j].Name
		}
		vi, _ := ParseVersion(ok[i].Version)
		vj, _ := ParseVersion(ok[j].Version)
		return less(vj, vi)
	})
	return ok[0], nil
}

// Outcome of a plan decision.
type Outcome string

// Plan outcomes.
const (
	Allow      Outcome = "allow"
	Infeasible Outcome = "infeasible"
	Deny       Outcome = "deny"
)

// Infeasible/deny codes stored in repair_requests.infeasible_code.
const (
	CodeNoMatching       = "no_matching_samples"
	CodeAlreadyForgotten = "already_forgotten"
	CodePathNotAllowed   = "path_not_allowed"
	CodeGuaranteeUnmet   = "guarantee_unmet"
	CodeIndeterminate    = "policy_indeterminate"
	CodeCountMismatch    = "count_mismatch"
)

// PlanInput is what /plan reports plus what the server stored; counts only (SEC-DATA-10).
type PlanInput struct {
	Strategy                             string
	ManifestExact                        bool
	Required                             string
	Path                                 string
	Forgotten, AlreadyForgotten, Unknown int
}

// PlanDecision is the result of the plan policy.
type PlanDecision struct {
	Outcome   Outcome
	Code      string
	Guarantee Guarantee
}

// CheckCounts reconciles the worker's classification of the forget set with what the request submitted:
// unknown + already_forgotten + forgotten must equal the unique ID count stored at creation. The server cannot verify
// the split itself (it never reads dataset rows), but a worker can no longer report a partial classification and still
// earn a guarantee. A missing submitted count or a negative count is indeterminate; a sum mismatch is its own error.
func CheckCounts(submitted *int, unknown, alreadyForgotten, forgotten int) error {
	if submitted == nil || *submitted < 1 || unknown < 0 || alreadyForgotten < 0 || forgotten < 0 {
		return ErrIndeterminate
	}
	if unknown+alreadyForgotten+forgotten != *submitted { // each term is bounded by the caller; no overflow
		return ErrCountMismatch
	}
	return nil
}

// DecidePlan applies the plan policy. Any error means indeterminate and the caller must deny.
func DecidePlan(in PlanInput) (PlanDecision, error) {
	if in.Forgotten < 0 || in.AlreadyForgotten < 0 || in.Unknown < 0 || (in.Required != RequireAny && in.Required != RequireExact) {
		return PlanDecision{}, ErrIndeterminate
	}
	if !knownStrategy(in.Strategy) {
		return PlanDecision{}, ErrIndeterminate
	}
	class, ok := PathClass(in.Strategy, in.Path)
	if !ok { // unknown paths are denied, never guessed
		return PlanDecision{Outcome: Deny, Code: CodePathNotAllowed}, nil
	}
	if in.Forgotten == 0 && in.AlreadyForgotten == 0 {
		return PlanDecision{Outcome: Infeasible, Code: CodeNoMatching}, nil
	}
	if in.Forgotten == 0 {
		return PlanDecision{Outcome: Infeasible, Code: CodeAlreadyForgotten}, nil
	}
	g := Approximate // the manifest can only downgrade a path's class, never upgrade it
	if in.ManifestExact && class == Exact {
		g = Exact
	}
	if in.Required == RequireExact && g != Exact {
		return PlanDecision{Outcome: Deny, Code: CodeGuaranteeUnmet}, nil
	}
	return PlanDecision{Outcome: Allow, Guarantee: g}, nil
}

// DeriveGuarantee implements the exactness rule (lethe.md §7.5, ADR-0004 §1): exact only if (1) the manifest
// declares it, (2) the executed path equals the planned path and its platform class is exact, (3) the plan was
// allowed, and (4) the worker attested the exclusion superset. Anything else is approximate; never upgraded.
// "Exact" means exact per declared path, attested by the worker, not independently proven.
func DeriveGuarantee(strategy string, manifestExact bool, plannedPath, executedPath string, planAllowed, exclusionVerified bool) Guarantee {
	class, ok := PathClass(strategy, executedPath)
	if ok && class == Exact && manifestExact && planAllowed && exclusionVerified && plannedPath == executedPath {
		return Exact
	}
	return Approximate
}

// RollbackSafe: allowed only when the target's applied forget sequence equals the dataset head's. Missing → deny.
func RollbackSafe(targetSeq, headSeq *int) error {
	if targetSeq == nil || headSeq == nil {
		return ErrIndeterminate
	}
	if *targetSeq != *headSeq {
		return ErrDenied
	}
	return nil
}

// Repair statuses and the lifecycle transition table (mirrors contracts/enums.json).
const (
	StPending          = "pending"
	StStrategySelected = "strategy_selected"
	StRunning          = "running"
	StEvaluating       = "evaluating"
	StPendingApproval  = "pending_approval"
	StCompleted        = "completed"
	StRejected         = "rejected"
	StCancelled        = "cancelled"
	StInfeasible       = "infeasible"
	StFailed           = "failed"
)

// AllRepairStatuses lists every status for exhaustive tests.
var AllRepairStatuses = []string{StPending, StStrategySelected, StRunning, StEvaluating, StPendingApproval, StCompleted, StRejected, StCancelled, StInfeasible, StFailed}

var repairAllowed = map[string][]string{
	StPending:          {StStrategySelected, StInfeasible, StFailed, StCancelled},
	StStrategySelected: {StRunning, StInfeasible, StFailed, StCancelled},
	StRunning:          {StEvaluating, StInfeasible, StFailed, StCancelled},
	StEvaluating:       {StPendingApproval, StInfeasible, StFailed, StCancelled},
	StPendingApproval:  {StCompleted, StRejected, StCancelled},
}

// CanRepair reports whether from→to is legal; terminal states never change.
func CanRepair(from, to string) bool {
	for _, t := range repairAllowed[from] {
		if t == to {
			return true
		}
	}
	return false
}

// ActiveRepair reports whether a status is non-terminal.
func ActiveRepair(s string) bool { _, ok := repairAllowed[s]; return ok }

// ApprovalInput carries only DB-loaded facts; the approver identity comes from the principal (SEC-AUTHZ-03).
type ApprovalInput struct {
	Status, Type, Required string
	Guarantee              *string
	Requester, Approver    uuid.UUID
	CurrentVersion         *uuid.UUID // models.current_version_id, locked
	BaseVersion            *uuid.UUID
	HasCandidate           bool
	TargetSeq, HeadSeq     *int // rollback only
}

// CheckApproval re-validates every rule at approval time (SEC-AUTHZ-08/09). Role is checked by the caller.
func CheckApproval(in ApprovalInput) error {
	if in.Status != StPendingApproval {
		return ErrNotPending
	}
	if in.Approver == uuid.Nil || in.Requester == uuid.Nil {
		return ErrIndeterminate
	}
	if in.Approver == in.Requester {
		return ErrSelfApproval
	}
	if in.CurrentVersion == nil || in.BaseVersion == nil {
		return ErrIndeterminate
	}
	if *in.CurrentVersion != *in.BaseVersion {
		return ErrBaseMoved
	}
	switch in.Type {
	case "forget":
		if !in.HasCandidate || in.Guarantee == nil || (in.Required != RequireAny && in.Required != RequireExact) {
			return ErrIndeterminate
		}
		g := Guarantee(*in.Guarantee)
		if g != Exact && g != Approximate {
			return ErrIndeterminate
		}
		if in.Required == RequireExact && g != Exact {
			return ErrDenied
		}
		return nil
	case "rollback", "drift": // a drift repair is a system-requested rollback to a safe prior version (ADR-0005 B)
		return RollbackSafe(in.TargetSeq, in.HeadSeq)
	}
	return ErrIndeterminate
}

// Thresholds are tentative advisory limits (lethe.md §17.3); configuration, never auto-approving.
type Thresholds struct {
	RetainDropPts, ForgetGapPts, MIAAdvantagePts float64
}

// DefaultThresholds returns the tentative defaults.
func DefaultThresholds() Thresholds {
	return Thresholds{RetainDropPts: 2, ForgetGapPts: 5, MIAAdvantagePts: 5}
}

// Advisory is one evaluation flag shown to the approver. Missing metrics never pass.
type Advisory struct {
	Name      string
	Value     float64
	Limit     float64
	Available bool
	Pass      bool
}

// Advise derives advisory flags from stored evaluation metrics. These are signals, not proof (MIA is weak).
func Advise(m map[string]float64, t Thresholds) []Advisory {
	mk := func(name string, limit float64, f func() (float64, bool)) Advisory {
		v, ok := f()
		return Advisory{Name: name, Value: v, Limit: limit, Available: ok, Pass: ok && v <= limit}
	}
	get := func(names ...string) ([]float64, bool) {
		out := make([]float64, 0, len(names))
		for _, n := range names {
			v, ok := m[n]
			if !ok {
				return nil, false
			}
			out = append(out, v)
		}
		return out, true
	}
	abs := func(x float64) float64 {
		if x < 0 {
			return -x
		}
		return x
	}
	return []Advisory{
		mk("retain_acc_drop_pts", t.RetainDropPts, func() (float64, bool) {
			v, ok := get("base_retain_acc", "retain_acc")
			if !ok {
				return 0, false
			}
			return (v[0] - v[1]) * 100, true
		}),
		mk("forget_vs_reference_gap_pts", t.ForgetGapPts, func() (float64, bool) {
			v, ok := get("forget_acc", "retain_acc")
			if !ok {
				return 0, false
			}
			return abs(v[0]-v[1]) * 100, true
		}),
		mk("mia_advantage_pts", t.MIAAdvantagePts, func() (float64, bool) {
			v, ok := get("mia_advantage")
			if !ok {
				return 0, false
			}
			return v[0] * 100, true
		}),
	}
}
