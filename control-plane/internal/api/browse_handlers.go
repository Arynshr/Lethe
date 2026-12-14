package api

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"lethe/control-plane/internal/store"
)

func projectQuery(c *fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Query("project_id"))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, errBadRequest
	}
	return id, nil
}

func (a *app) overview(c *fiber.Ctx) error {
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	summary, err := store.ReadOverview(ctx, a.DB.Pool(), a.Now())
	if err != nil {
		return err
	}
	return c.JSON(summary)
}

func (a *app) listModels(c *fiber.Ctx) error {
	project, err := projectQuery(c)
	if err != nil {
		return err
	}
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	if err := store.ProjectExists(ctx, a.DB.Pool(), project); err != nil {
		return err
	}
	rows, err := store.ListProjectModels(ctx, a.DB.Pool(), project, cur, limit)
	if err != nil {
		return err
	}
	items := []fiber.Map{}
	next := ""
	for _, m := range rows {
		items = append(items, fiber.Map{"id": m.ID, "project_id": m.ProjectID, "name": m.Name, "current_version_id": m.CurrentVersionID, "template_name": m.TemplateName, "template_version": m.TemplateVersion, "training_mode": m.TrainingMode})
		next = store.Cursor{Ts: m.CreatedAt, Id: m.ID}.Encode()
	}
	if len(rows) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func (a *app) listDatasets(c *fiber.Ctx) error {
	project, err := projectQuery(c)
	if err != nil {
		return err
	}
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	if err := store.ProjectExists(ctx, a.DB.Pool(), project); err != nil {
		return err
	}
	rows, err := store.ListProjectDatasets(ctx, a.DB.Pool(), project, cur, limit)
	if err != nil {
		return err
	}
	items := []fiber.Map{}
	next := ""
	for _, d := range rows {
		items = append(items, fiber.Map{"id": d.ID, "project_id": d.ProjectID, "name": d.Name, "head_version_id": d.HeadVersionID})
		next = store.Cursor{Ts: d.CreatedAt, Id: d.ID}.Encode()
	}
	if len(rows) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func (a *app) listDatasetVersions(c *fiber.Ctx) error {
	dataset, err := pathID(c, "id")
	if err != nil {
		return err
	}
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	if _, err := store.GetDataset(ctx, a.DB.Pool(), dataset); err != nil {
		return err
	}
	rows, err := store.ListDatasetVersions(ctx, a.DB.Pool(), dataset, cur, limit)
	if err != nil {
		return err
	}
	items := []fiber.Map{}
	next := ""
	for _, v := range rows {
		items = append(items, fiber.Map{"id": v.ID, "dataset_id": v.DatasetID, "version_no": v.VersionNo, "status": v.Status, "validation_status": v.ValidationStatus, "created_at": ts(v.CreatedAt)})
		next = store.Cursor{Ts: v.CreatedAt, Id: v.ID}.Encode()
	}
	if len(rows) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}
