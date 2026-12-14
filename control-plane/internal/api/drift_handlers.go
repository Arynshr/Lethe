package api

import (
	"bytes"
	"io"
	"math"
	"mime"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"lethe/control-plane/internal/repair"
	"lethe/control-plane/internal/store"
)

// uploadDriftBatch streams a raw safetensors batch (application/octet-stream) and queues a drift_check job. Query:
// project_id, model_id (required UUIDs), alpha (optional; the configured default otherwise, range-checked by the use
// case). The actor comes only from the principal (SEC-AUTHZ-03).
func (a *app) uploadDriftBatch(c *fiber.Ctx) error {
	if mt, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType)); err != nil || mt != "application/octet-stream" {
		return errUnsupportedMedia
	}
	project, err := uuid.Parse(c.Query("project_id"))
	if err != nil {
		return errBadRequest
	}
	model, err := uuid.Parse(c.Query("model_id"))
	if err != nil {
		return errBadRequest
	}
	alpha := a.Cfg.DriftAlpha
	if v := c.Query("alpha"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return errBadRequest
		}
		alpha = f
	}
	if int64(c.Request().Header.ContentLength()) > a.Cfg.MaxUploadBytes {
		return store.ErrTooLarge
	}
	var body io.Reader = bytes.NewReader(c.Body())
	if c.Request().IsBodyStream() {
		body = c.Request().BodyStream()
	}
	ctx, cancel := rctx(c, 150*time.Second)
	defer cancel()
	res, err := a.Repair.SubmitDrift(ctx, actor(c), repair.DriftInput{ProjectID: project, ModelID: model, Alpha: alpha}, body)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"job_id": res.ID, "status": res.Status})
}

// listDriftEvents returns the newest drift events of one model with the server-derived routing decision. Query:
// project_id and model_id (required UUIDs), limit (<= 200), cursor. The DTO is an allowlist of aggregate numbers: no
// batch contents, storage keys or job payloads (SEC-API-06).
func (a *app) listDriftEvents(c *fiber.Ctx) error {
	project, err := uuid.Parse(c.Query("project_id"))
	if err != nil {
		return errBadRequest
	}
	model, err := uuid.Parse(c.Query("model_id"))
	if err != nil {
		return errBadRequest
	}
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	var evs []store.DriftEventView
	if err := a.DB.Tx(ctx, func(q store.Q) (e error) { evs, e = store.ListDriftEvents(ctx, q, project, model, cur, limit); return }); err != nil {
		return err
	}
	items, next := []fiber.Map{}, ""
	for _, e := range evs {
		item := fiber.Map{"id": e.ID, "model_id": e.ModelID, "detector": e.Detector, "score": e.Score, "threshold": e.Threshold,
			"triggered": e.Triggered, "recommendation": e.Recommendation, "evidence_basis": e.Basis, "regression": e.Regression,
			"batch_n": e.BatchN, "current_accuracy": e.CurrentAcc, "rollback_accuracy": e.RollbackAcc, "baseline_accuracy": e.BaselineAcc, "baseline_degraded": e.BaselineDegraded, "detected_at": ts(e.DetectedAt),
			"repair_id": e.RepairID}
		if e.DeltaCILow != nil && e.DeltaCIHigh != nil {
			item["delta_accuracy_ci"] = fiber.Map{"low": *e.DeltaCILow, "high": *e.DeltaCIHigh}
		}
		items = append(items, item)
		next = store.Cursor{Ts: e.DetectedAt, Id: e.ID}.Encode()
	}
	if len(evs) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}
