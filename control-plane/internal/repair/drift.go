package repair

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
		raw, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		dedup := sum("drift", in.ModelID.String(), r.Base.ID.String(), hash, strconv.FormatFloat(in.Alpha, 'g', -1, 64), a.ID.String())
		jid, existing, err := s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: jobID, CreatedBy: a.ID, DedupKey: dedup, Type: "drift_check",
			Backend: "local", Hardware: "cpu", Spec: raw, SpecVersion: queue.SpecVersionDriftCheck})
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

// OnDriftChecked runs inside the completion transaction: it records the event and, when the server-derived verdict is
// "drifted", creates one system-requested repair (never approved by the system user). The worker's numbers are inputs;
// `triggered` is computed here from the spec's alpha, so a worker cannot force or suppress a repair.
func (s *Service) OnDriftChecked(ctx context.Context, q store.Q, c workerapi.Completed) error {
	var spec queue.DriftSpec
	if err := json.Unmarshal(c.Spec, &spec); err != nil {
		return workerapi.ErrUnsupported
	}
	score, p := c.Metrics["drift_score"], c.Metrics["drift_p_value"]
	triggered := p < spec.Alpha
	evID := s.NewID()
	if err := store.InsertDriftEvent(ctx, q, evID, spec.ModelID, "ks", score, spec.Alpha, triggered); err != nil {
		return err
	}
	created := false
	if triggered {
		var err error
		if created, err = s.systemDriftRepair(ctx, q, spec, evID); err != nil {
			return err
		}
	}
	model := spec.ModelID
	return audit.Write(ctx, q, audit.Entry{Action: audit.DriftDetected, ResourceType: "model", ResourceID: &model,
		Meta: map[string]any{"triggered": triggered, "repair": created}})
}

// systemDriftRepair creates the repair only on fresh evidence (the base version has not moved), with a safe rollback
// target (SEC-DATA-06) and no other live drift repair for the model. Otherwise the event stands alone: no repair.
func (s *Service) systemDriftRepair(ctx context.Context, q store.Q, spec queue.DriftSpec, evID uuid.UUID) (bool, error) {
	mb, err := store.LockModelBase(ctx, q, spec.ModelID, spec.ProjectID)
	if err != nil {
		return false, err
	}
	if mb.CurrentVersionID == nil || *mb.CurrentVersionID != spec.BaseModelVersionID {
		return false, nil // stale evidence: the base moved since the batch was checked
	}
	ds, err := store.GetDatasetVersionFull(ctx, q, spec.DatasetVersionID)
	if err != nil {
		return false, err
	}
	headSeq, err := store.HeadForgetSeq(ctx, q, ds.DatasetID)
	if err != nil {
		return false, err
	}
	if headSeq == nil {
		return false, nil // fail closed: unknown forget sequence
	}
	open, err := store.OpenDriftRepair(ctx, q, spec.ModelID)
	if err != nil || open {
		return false, err
	}
	target, err := store.SafeRollbackTarget(ctx, q, spec.ModelID, *headSeq)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil // no safe prior version: the event is recorded, no repair is proposed
	}
	if err != nil {
		return false, err
	}
	id := s.NewID()
	rep := store.Repair{ID: id, Type: "drift", Status: policy.StPendingApproval, RequiredGuarantee: policy.RequireAny,
		ProjectID: spec.ProjectID, TargetModelID: spec.ModelID, BaseModelVersionID: spec.BaseModelVersionID,
		RequestedBy: store.SystemUserID(), BaseDatasetVersionID: &ds.ID, RollbackTo: &target, DriftEventID: &evID}
	if err := store.InsertRepair(ctx, q, rep); err != nil {
		return false, err
	}
	if err := audit.Write(ctx, q, audit.Entry{Action: audit.RepairCreate, ResourceType: "repair", ResourceID: &id,
		Meta: map[string]any{"type": "drift", "required_guarantee": policy.RequireAny}}); err != nil {
		return false, err
	}
	return true, nil
}
