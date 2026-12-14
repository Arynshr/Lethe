package repair

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"

	"github.com/google/uuid"

	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/workerapi"
)

var _ workerapi.DriftHooks = (*Service)(nil)

// DriftInput is the validated drift upload request. Alpha is the significance level for this check.
type DriftInput struct {
	ProjectID, ModelID uuid.UUID
	Alpha              float64
}

// SubmitDrift streams an uploaded batch into the store and queues a drift_check job built only from DB rows. The
// verdict and any repair are decided by the server when the job completes (OnDriftChecked); an operator only supplies
// data and, optionally, a stricter or looser alpha within policy bounds.
func (s *Service) SubmitDrift(ctx context.Context, a registry.Actor, in DriftInput, body io.Reader) (CreateResult, error) {
	if !a.AtLeast("operator") {
		return CreateResult{}, registry.ErrForbidden
	}
	if !(in.Alpha >= policy.DriftAlphaMin && in.Alpha <= policy.DriftAlphaMax) {
		return CreateResult{}, registry.ErrValidation
	}
	var pre resolved
	if err := s.DB.Tx(ctx, func(q store.Q) (e error) { pre, e = resolve(ctx, q, in.ProjectID, in.ModelID); return }); err != nil {
		s.indeterminate(ctx, a, err)
		return CreateResult{}, err
	}
	jobID := s.NewID()
	key := "drift/" + in.ModelID.String() + "/" + jobID.String() + "/batch.safetensors" // server-generated (SEC-ART-04)
	n, hash, err := s.FS.Put(ctx, key, []string{"drift"}, body, s.MaxDriftBytes, s.MinUpRate)
	if err != nil {
		return CreateResult{}, err
	}
	var res CreateResult
	err = s.DB.Tx(ctx, func(q store.Q) error {
		res = CreateResult{}
		r, err := resolve(ctx, q, in.ProjectID, in.ModelID)
		if err != nil {
			return err
		}
		if r.Base.ID != pre.Base.ID || r.DS.ID != pre.DS.ID {
			return store.ErrConflict // the base moved between the pre-read and the locked re-read
		}
		spec := queue.DriftSpec{Kind: "drift_check", ProjectID: in.ProjectID, ModelID: in.ModelID, BaseModelVersionID: r.Base.ID,
			DatasetVersionID: r.DS.ID, Dataset: queue.DatasetRef{Key: r.DS.Key, Checksum: r.DS.Checksum, SizeBytes: r.DS.SizeBytes},
			Batch: queue.ArtifactRef{Key: key, Checksum: hash}, Alpha: in.Alpha, Slots: []queue.Slot{},
			CheckpointPrefix: "checkpoints/" + jobID.String()}
		if r.DS.ExclusionKey != nil && r.DS.ExclusionHash != nil {
			spec.Dataset.Exclusion = &queue.ArtifactRef{Key: *r.DS.ExclusionKey, Checksum: *r.DS.ExclusionHash}
		}
		specVersion := queue.SpecVersionDriftCheck
		if ok, err := s.addDriftModels(ctx, q, &spec, r, hash); err != nil {
			return err
		} else if ok {
			specVersion = queue.SpecVersionDriftCheckV2
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		dedup := sum("drift", in.ModelID.String(), r.Base.ID.String(), hash, strconv.FormatFloat(in.Alpha, 'g', -1, 64), a.ID.String())
		jid, existing, err := s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: jobID, CreatedBy: a.ID, DedupKey: dedup, Type: "drift_check",
			Backend: "local", Hardware: "cpu", Spec: raw, SpecVersion: specVersion})
		if err != nil {
			return err
		}
		if existing { // the same batch, model version and alpha from the same user: one job
			res = CreateResult{ID: jid, Status: "queued", JobID: &jid, Replayed: true}
			return nil
		}
		if err := store.InsertArtifactWithID(ctx, q, s.NewID(), jid, "drift_batch", key, hash, n); err != nil {
			return err
		}
		res = CreateResult{ID: jid, Status: "queued", JobID: &jid}
		return audit.Write(ctx, q, audit.Entry{Action: audit.DriftSubmit, Actor: &a.ID, ResourceType: "job", ResourceID: &jid,
			Meta: map[string]any{"backend_type": "local"}})
	})
	if err != nil || res.Replayed {
		s.FS.Discard(key) // unused batch object of a failed or replayed request
	}
	if err != nil {
		s.indeterminate(ctx, a, err)
		return CreateResult{}, err
	}
	return res, nil
}

// addDriftModels adds the models a labelled batch is scored against (spec v2). Every value comes from DB rows
// (SEC-WRK-08). A model without an installed template stays on the v1 spec: there is nothing to score it with.
func (s *Service) addDriftModels(ctx context.Context, q store.Q, spec *queue.DriftSpec, r resolved, batchHash string) (bool, error) {
	model, err := store.GetModel(ctx, q, spec.ModelID)
	if err != nil {
		return false, err
	}
	if model.TemplateName == nil || model.TemplateVersion == nil || r.Base.Key == nil || r.Base.Checksum == nil {
		return false, nil
	}
	spec.CurrentModel = &queue.ArtifactRef{Key: *r.Base.Key, Checksum: *r.Base.Checksum}
	profile := s.Profile
	if profile.ID == "" {
		profile = queue.DefaultEvaluationProfile()
	}
	spec.BootstrapB, spec.Confidence = profile.BootstrapB, profile.Confidence
	spec.Seed = int64(binary.BigEndian.Uint32(hashPrefix(batchHash))) // deterministic per batch, never from the client
	headSeq, err := store.HeadForgetSeq(ctx, q, r.DS.DatasetID)
	if err != nil || headSeq == nil {
		return true, err // no safe target can be named without a forget sequence: score the current model only
	}
	target, err := store.SafeRollbackTarget(ctx, q, spec.ModelID, *headSeq)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	tv, err := store.GetModelVersionFull(ctx, q, target)
	if err != nil {
		return false, err
	}
	if tv.Key != nil && tv.Checksum != nil {
		spec.RollbackModel = &queue.ArtifactRef{Key: *tv.Key, Checksum: *tv.Checksum}
		spec.RollbackModelVersionID = &target
	}
	return true, nil
}

func hashPrefix(hexSum string) []byte {
	b, err := hex.DecodeString(hexSum)
	if err != nil || len(b) < 4 {
		return []byte{0, 0, 0, 7}
	}
	return b[:4]
}

// driftEval reads the optional labelled comparison out of the worker's aggregate metrics (nil: unlabelled batch).
func driftEval(m map[string]float64) *policy.DriftEval {
	n, ok := m["batch.n"]
	if !ok || n < 0 || n != math.Trunc(n) {
		return nil
	}
	e := &policy.DriftEval{N: int(n), CurrentAcc: m["batch.current.accuracy"]}
	if rb, ok := m["batch.rollback.accuracy"]; ok {
		e.HasRollback, e.RollbackAcc = true, rb
		e.Delta, e.DeltaLow, e.DeltaHigh = m["batch.delta.accuracy"], m["batch.delta.accuracy.ci_low"], m["batch.delta.accuracy.ci_high"]
	}
	return e
}

// OnDriftChecked runs inside the completion transaction: it records the event with the server-derived routing decision
// and, only when that decision is a fresh, safe, evidenced rollback, creates one system-requested repair (never
// approved by the system user). The worker's numbers are inputs; `triggered`, the regression flag and the
// recommendation are computed here, so a worker cannot force or suppress a repair (ADR-0015). Nothing in this path can
// create a forget request: it only has the rollback constructor below.
func (s *Service) OnDriftChecked(ctx context.Context, q store.Q, c workerapi.Completed) error {
	var spec queue.DriftSpec
	if err := json.Unmarshal(c.Spec, &spec); err != nil {
		return workerapi.ErrUnsupported
	}
	score, p := c.Metrics["drift_score"], c.Metrics["drift_p_value"]
	triggered := p < spec.Alpha
	eval := driftEval(c.Metrics)
	facts, err := s.driftFacts(ctx, q, spec, eval)
	if err != nil {
		return err
	}
	dec := policy.DecideDrift(policy.DriftInput{KSTriggered: triggered, Eval: eval, TargetExists: facts.exists,
		TargetFresh: facts.fresh, OpenRepair: facts.open, BaselineAcc: facts.baseline})
	row := store.DriftEventRow{ID: s.NewID(), ModelID: spec.ModelID, Detector: "ks", Score: score, Threshold: spec.Alpha, Triggered: triggered,
		Recommendation: dec.Recommendation, Basis: dec.Basis, Regression: dec.Regression}
	if eval != nil && dec.Basis == policy.BasisLabelled {
		n, cur := eval.N, eval.CurrentAcc
		row.BatchN, row.CurrentAcc = &n, &cur
		if eval.HasRollback {
			rb, lo, hi := eval.RollbackAcc, eval.DeltaLow, eval.DeltaHigh
			row.RollbackAcc, row.DeltaCILow, row.DeltaCIHigh = &rb, &lo, &hi
		}
	}
	if eval != nil && dec.Basis == policy.BasisLabelled && facts.baseline != nil {
		bl, degraded := *facts.baseline, dec.Degraded
		row.BaselineAcc, row.BaselineDegraded = &bl, &degraded
	}
	if err := store.InsertDriftEvent(ctx, q, row); err != nil {
		return err
	}
	created := false
	if dec.CreateRepair {
		if created, err = s.proposeDriftRollback(ctx, q, spec, row.ID, facts); err != nil {
			return err
		}
	}
	model := spec.ModelID
	return audit.Write(ctx, q, audit.Entry{Action: audit.DriftDetected, ResourceType: "model", ResourceID: &model,
		Meta: map[string]any{"triggered": triggered, "repair": created, "recommendation": dec.Recommendation, "basis": dec.Basis, "degraded": dec.Degraded}})
}

type driftFacts struct {
	exists, fresh, open bool
	baseline            *float64 // frozen baseline test accuracy of the current version (nil: none recorded)
	target              uuid.UUID
	dataset             store.DatasetVersionFull
}

// driftFacts loads the database facts the pure decision needs. Any doubt (moved base, unknown forget sequence, no
// safe prior version, a target that changed since the job was built) yields exists/fresh=false, i.e. review.
func (s *Service) driftFacts(ctx context.Context, q store.Q, spec queue.DriftSpec, eval *policy.DriftEval) (driftFacts, error) {
	var f driftFacts
	mb, err := store.LockModelBase(ctx, q, spec.ModelID, spec.ProjectID)
	if err != nil {
		return f, err
	}
	baseFresh := mb.CurrentVersionID != nil && *mb.CurrentVersionID == spec.BaseModelVersionID
	if f.dataset, err = store.GetDatasetVersionFull(ctx, q, spec.DatasetVersionID); err != nil {
		return f, err
	}
	if f.open, err = store.OpenDriftRepair(ctx, q, spec.ModelID); err != nil {
		return f, err
	}
	if acc, ok, err := store.BaselineTestAccuracy(ctx, q, spec.BaseModelVersionID); err != nil {
		return f, err
	} else if ok && !math.IsNaN(acc) && !math.IsInf(acc, 0) && acc >= 0 && acc <= 1 {
		f.baseline = &acc
	}
	headSeq, err := store.HeadForgetSeq(ctx, q, f.dataset.DatasetID)
	if err != nil || headSeq == nil {
		return f, err // unknown forget sequence: fail closed
	}
	f.target, err = store.SafeRollbackTarget(ctx, q, spec.ModelID, *headSeq)
	if errors.Is(err, store.ErrNotFound) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	f.exists = true
	// A labelled comparison is only evidence about the exact target the worker scored.
	f.fresh = baseFresh && (eval == nil || (spec.RollbackModelVersionID != nil && *spec.RollbackModelVersionID == f.target))
	return f, nil
}

// proposeDriftRollback is the only repair constructor reachable from drift routing, and it builds a `drift` repair.
func (s *Service) proposeDriftRollback(ctx context.Context, q store.Q, spec queue.DriftSpec, evID uuid.UUID, f driftFacts) (bool, error) {
	id := s.NewID()
	ds := f.dataset.ID
	target := f.target
	rep := store.Repair{ID: id, Type: "drift", Status: policy.StPendingApproval, RequiredGuarantee: policy.RequireAny,
		ProjectID: spec.ProjectID, TargetModelID: spec.ModelID, BaseModelVersionID: spec.BaseModelVersionID,
		RequestedBy: store.SystemUserID(), BaseDatasetVersionID: &ds, RollbackTo: &target, DriftEventID: &evID}
	if err := store.InsertRepair(ctx, q, rep); err != nil {
		return false, err
	}
	return true, audit.Write(ctx, q, audit.Entry{Action: audit.RepairCreate, ResourceType: "repair", ResourceID: &id,
		Meta: map[string]any{"type": "drift", "required_guarantee": policy.RequireAny}})
}
