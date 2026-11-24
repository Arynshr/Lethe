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
