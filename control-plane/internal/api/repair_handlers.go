package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/repair"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/workerapi"
)

func (a *app) createRepair(c *fiber.Ctx) error {
	var in struct {
		Type                  string         `json:"type"`
		ProjectID             uuid.UUID      `json:"project_id"`
		ModelID               uuid.UUID      `json:"model_id"`
		IDs                   []string       `json:"ids"`
		RollbackToVersionID   *uuid.UUID     `json:"rollback_to_version_id"`
		RequiredGuarantee     string         `json:"required_guarantee"`
		Reason                string         `json:"reason"`
		BackendType           string         `json:"backend_type"`
		JustificationCategory string         `json:"justification_category"`
		StrategyID            *uuid.UUID     `json:"strategy_id"`
		StrategyParams        map[string]any `json:"strategy_params"`
		RetryOfRepairID       *uuid.UUID     `json:"retry_of_repair_id"`
		BackdoorProbe         *struct {
			FeatureIndices []int     `json:"feature_indices"`
			Values         []float64 `json:"values"`
			TargetClass    int       `json:"target_class"`
		} `json:"backdoor_probe"`
	}
	raw, err := decodeStrict(c, repair.BodyCap, &in)
	if err != nil {
		return err
	}
	key := c.Get("Idempotency-Key")
	if key != "" && !idemKeyRE.MatchString(key) {
		return errBadRequest
	}
	if in.ProjectID == uuid.Nil || in.ModelID == uuid.Nil {
		return errBadRequest
	}
	h := sha256.Sum256(raw)
	ctx, cancel := rctx(c, 30*time.Second)
	defer cancel()
	switch in.Type {
	case "forget":
		if in.RollbackToVersionID != nil {
			return errBadRequest
		}
		var probe *repair.BackdoorProbe
		if in.BackdoorProbe != nil {
			for _, value := range in.BackdoorProbe.Values {
				if math.IsNaN(value) || math.IsInf(value, 0) {
					return errBadRequest
				}
			}
			probe = &repair.BackdoorProbe{FeatureIndices: in.BackdoorProbe.FeatureIndices, Values: in.BackdoorProbe.Values, TargetClass: in.BackdoorProbe.TargetClass}
		}
		res, err := a.Repair.CreateForget(ctx, actor(c), repair.ForgetInput{ProjectID: in.ProjectID, ModelID: in.ModelID, IDs: in.IDs,
			Required: in.RequiredGuarantee, Reason: in.Reason, Backend: in.BackendType, Justification: in.JustificationCategory,
			BackdoorProbe: probe, StrategyPreference: in.StrategyID, StrategyParams: in.StrategyParams, RetryOf: in.RetryOfRepairID}, key, h[:])
		if err != nil {
			if errors.Is(err, scheduler.ErrAdmission) {
				a.Log.Warn("admission.rejected", "request_id", rid(c))
			}
			return err
		}
		a.Log.Info("repair.created", "request_id", rid(c), "repair_id", res.ID)
		return c.Status(202).JSON(fiber.Map{"id": res.ID, "status": res.Status, "job_id": res.JobID})
	case "rollback":
		if in.RollbackToVersionID == nil || *in.RollbackToVersionID == uuid.Nil || len(in.IDs) > 0 {
			return errBadRequest
		}
		res, err := a.Repair.CreateRollback(ctx, actor(c), repair.RollbackInput{ProjectID: in.ProjectID, ModelID: in.ModelID,
			TargetVersionID: *in.RollbackToVersionID, Reason: in.Reason}, key, h[:])
		if err != nil {
			return err
		}
		a.Log.Info("repair.created", "request_id", rid(c), "repair_id", res.ID)
		return c.Status(201).JSON(fiber.Map{"id": res.ID, "status": res.Status})
	}
	return errBadRequest // drift repairs are created by the system user in Phase 3, never through this route
}

// repairDTO is an explicit allowlist: no storage keys, no job payloads, no id_list artifact, never sample IDs.
func repairDTO(v repair.View) fiber.Map {
	r := v.Repair
	d := fiber.Map{"id": r.ID, "type": r.Type, "status": r.Status, "project_id": r.ProjectID, "target_model_id": r.TargetModelID,
		"base_model_version_id": r.BaseModelVersionID, "base_dataset_version_id": r.BaseDatasetVersionID, "rollback_to_version_id": r.RollbackTo,
		"strategy_id": r.StrategyID, "required_guarantee": r.RequiredGuarantee, "guarantee": r.Guarantee, "path_taken": r.PathTaken,
		"infeasible_code": r.InfeasibleCode, "unknown_count": r.Unknown, "already_forgotten_count": r.AlreadyForgotten, "forgotten_count": r.Forgotten,
		"candidate_dataset_version_id": r.CandidateDatasetID, "candidate_model_version_id": r.CandidateModelID,
		"requested_by": r.RequestedBy, "approved_by": r.ApprovedBy, "created_at": ts(r.CreatedAt),
		"justification_category": r.Justification, "precheck_outcome": r.PrecheckOutcome, "attempt_no": r.AttemptNo,
		"retry_of_repair_id": r.RetryOf, "strategy_params": json.RawMessage(r.StrategyParams),
		"approximate": r.Guarantee != nil && *r.Guarantee == string(policy.Approximate)} // drives the visible approval-screen badge (SEC-UI-08)
	if r.ApprovedAt != nil {
		d["approved_at"] = ts(*r.ApprovedAt)
	}
	if r.Reason != nil {
		d["reason"] = *r.Reason // already nil for viewers
	}
	if r.Type == "forget" && r.Status == policy.StCompleted && r.CandidateModelID != nil && r.Guarantee != nil {
		// Standard phrasing (SEC-DATA-08): influence removed, source data not purged.
		d["summary"] = fmt.Sprintf("influence removed from model version %s with guarantee %s; source data not purged", r.CandidateModelID, *r.Guarantee)
	}
	if len(v.Metrics) > 0 {
		adv := make([]fiber.Map, 0, len(v.Advisories))
		for _, x := range v.Advisories {
			adv = append(adv, fiber.Map{"name": x.Name, "value": x.Value, "limit": x.Limit, "available": x.Available, "pass": x.Pass})
		}
		d["evaluation"] = fiber.Map{"metrics": v.Metrics, "advisories": adv, "advisory_only": true,
			"note": "membership-inference is a weak signal, not proof; advisory flags never auto-approve"}
	}
	return d
}

func (a *app) getRepair(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	v, err := a.Repair.Get(ctx, actor(c), id)
	if err != nil {
		return err
	}
	return c.JSON(repairDTO(v))
}

func (a *app) getRepairEvidence(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	report, err := a.Repair.Evidence(ctx, actor(c), id)
	if err != nil {
		return err
	}
	return c.JSON(report)
}

func (a *app) getRepairEvidenceSnapshot(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	snapshot, sum, err := a.Repair.Snapshot(ctx, actor(c), id)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"repair_id": id, "sha256": hex.EncodeToString(sum), "snapshot": snapshot})
}

func (a *app) listRepairs(c *fiber.Ctx) error {
	status := c.Query("status")
	if status != "" && status != "pending_approval" {
		return errBadRequest
	}
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	rs, err := a.Repair.List(ctx, actor(c), cur, limit, status)
	if err != nil {
		return err
	}
	items, next := []fiber.Map{}, ""
	for _, r := range rs {
		items = append(items, repairDTO(repair.View{Repair: r}))
		next = store.Cursor{Ts: r.CreatedAt, Id: r.ID}.Encode()
	}
	if len(rs) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func (a *app) approveRepair(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 20*time.Second)
	defer cancel()
	if err := a.Repair.Approve(ctx, actor(c), id); err != nil {
		return err
	}
	a.Log.Info("repair.approved", "request_id", rid(c), "repair_id", id)
	return c.SendStatus(204)
}

func (a *app) rejectRepair(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 20*time.Second)
	defer cancel()
	if err := a.Repair.Reject(ctx, actor(c), id); err != nil {
		return err
	}
	a.Log.Info("repair.rejected", "request_id", rid(c), "repair_id", id)
	return c.SendStatus(204)
}

func (a *app) cancelRepair(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 20*time.Second)
	defer cancel()
	if err := a.Repair.Cancel(ctx, actor(c), id); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (a *app) promoteModelVersion(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	if err := a.Reg.PromoteModelVersion(ctx, actor(c), id); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (a *app) plan(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		Attempt   *int   `json:"attempt"`
		PathTaken string `json:"path_taken"`
		Artifacts []struct {
			Kind string `json:"kind"`
		} `json:"artifacts"`
		Counts *struct {
			Unknown          *int `json:"unknown"`
			AlreadyForgotten *int `json:"already_forgotten"`
			Forgotten        *int `json:"forgotten"`
		} `json:"counts"`
	}
	if _, err := decodeStrict(c, capWorker, &in); err != nil {
		return err
	}
	if in.Attempt == nil || in.Counts == nil || in.Counts.Unknown == nil || in.Counts.AlreadyForgotten == nil || in.Counts.Forgotten == nil {
		return errBadRequest
	}
	pb := workerapi.PlanBody{Attempt: *in.Attempt, Path: in.PathTaken, Unknown: *in.Counts.Unknown, AlreadyForgotten: *in.Counts.AlreadyForgotten, Forgotten: *in.Counts.Forgotten}
	for _, x := range in.Artifacts {
		pb.Kinds = append(pb.Kinds, x.Kind)
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	out, err := a.Worker.Plan(ctx, worker(c), id, pb)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"slots": out.Slots})
}
