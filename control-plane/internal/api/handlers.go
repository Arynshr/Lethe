package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"regexp"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"lethe/contracts"
	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/auth"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/repair"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/workerapi"
)

const (
	capJSON   = 1 << 20
	capSmall  = 4 << 10
	capWorker = 256 << 10
)

var idemKeyRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (a *app) routeTable() []Route {
	login := &Limit{Max: 20, Window: time.Minute}
	wl := &Limit{Max: 1200, Window: time.Minute, ByPrincipal: true}
	up := &Limit{Max: 10, Window: time.Minute, ByPrincipal: true}
	rc := &Limit{Max: 20, Window: time.Minute, ByPrincipal: true} // repair creation (SEC-API-11)
	u := func(m, p, role string, cap int64, h fiber.Handler) Route {
		return Route{Method: m, Path: p, Chain: ChainUser, Role: role, BodyCap: cap, Handler: h}
	}
	w := func(p string, h fiber.Handler) Route {
		return Route{Method: fiber.MethodPost, Path: p, Chain: ChainWorker, BodyCap: capWorker, Limit: wl, Handler: h}
	}
	return []Route{
		{Method: "GET", Path: "/healthz", Chain: ChainPublic, Handler: a.healthz},
		{Method: "GET", Path: "/readyz", Chain: ChainPublic, Handler: a.readyz},
		{Method: "POST", Path: "/v1/auth/login", Chain: ChainPublic, BodyCap: capSmall, Limit: login, Handler: a.login},
		u("GET", "/v1/users", "admin", 0, a.listUsers),
		u("GET", "/v1/workers", "admin", 0, a.listWorkers),
		u("POST", "/v1/users", "admin", capSmall, a.createUser),
		u("POST", "/v1/workers", "admin", capSmall, a.createWorker),
		u("POST", "/v1/workers/:id/revoke", "admin", capSmall, a.revokeWorker),
		u("POST", "/v1/workers/:id/rotate", "admin", capSmall, a.rotateWorker),
		u("GET", "/v1/strategies", "viewer", 0, a.listStrategies),
		u("GET", "/v1/model-templates", "viewer", 0, a.listModelTemplates),
		u("POST", "/v1/strategies/:id/enable", "admin", capSmall, a.setStrategy(true)),
		u("POST", "/v1/strategies/:id/disable", "admin", capSmall, a.setStrategy(false)),
		u("POST", "/v1/projects", "operator", capSmall, a.createProject),
		u("GET", "/v1/projects", "viewer", 0, a.listProjects),
		u("GET", "/v1/overview", "viewer", 0, a.overview),
		u("POST", "/v1/datasets", "operator", capSmall, a.createDataset),
		u("GET", "/v1/datasets", "viewer", 0, a.listDatasets),
		u("GET", "/v1/datasets/:id", "viewer", 0, a.getDataset),
		u("GET", "/v1/datasets/:id/versions", "viewer", 0, a.listDatasetVersions),
		{Method: "POST", Path: "/v1/datasets/:id/versions", Chain: ChainUser, Role: "operator", BodyCap: a.Cfg.MaxUploadBytes, Limit: up, Handler: a.uploadVersion},
		u("GET", "/v1/drift-events", "viewer", 0, a.listDriftEvents),
		{Method: "POST", Path: "/v1/drift-events", Chain: ChainUser, Role: "operator", BodyCap: a.Cfg.MaxUploadBytes, Limit: up, Handler: a.uploadDriftBatch},
		u("GET", "/v1/dataset-versions/:id", "viewer", 0, a.getDatasetVersion),
		u("POST", "/v1/models", "operator", capSmall, a.createModel),
		u("GET", "/v1/models", "viewer", 0, a.listModels),
		u("GET", "/v1/models/:id", "viewer", 0, a.getModel),
		u("GET", "/v1/models/:id/versions", "viewer", 0, a.listModelVersions),
		u("GET", "/v1/model-versions/:id", "viewer", 0, a.getModelVersion),
		u("GET", "/v1/model-versions/:id/evaluations", "viewer", 0, a.modelVersionEvaluations),
		u("GET", "/v1/model-versions/:id/eligible-strategies", "operator", 0, a.eligibleStrategies),
		u("POST", "/v1/experiments", "operator", capJSON, a.createExperiment),
		{Method: "POST", Path: "/v1/repair-requests", Chain: ChainUser, Role: "operator", BodyCap: repair.BodyCap, Limit: rc, Handler: a.createRepair},
		u("GET", "/v1/repair-requests", "viewer", 0, a.listRepairs),
		u("GET", "/v1/repair-requests/:id", "viewer", 0, a.getRepair),
		u("GET", "/v1/repair-requests/:id/evidence", "operator", 0, a.getRepairEvidence),
		u("GET", "/v1/repair-requests/:id/evidence/snapshot", "operator", 0, a.getRepairEvidenceSnapshot),
		u("POST", "/v1/repair-requests/:id/approve", "admin", capSmall, a.approveRepair),
		u("POST", "/v1/repair-requests/:id/reject", "admin", capSmall, a.rejectRepair),
		u("POST", "/v1/repair-requests/:id/cancel", "operator", capSmall, a.cancelRepair),
		u("POST", "/v1/model-versions/:id/promote", "admin", capSmall, a.promoteModelVersion),
		u("GET", "/v1/jobs", "viewer", 0, a.listJobs),
		u("GET", "/v1/jobs/:id", "viewer", 0, a.getJob),
		u("POST", "/v1/jobs/:id/cancel", "operator", capSmall, a.cancelJob),
		u("GET", "/v1/audit-logs", "viewer", 0, a.listAudit),
		w("/v1/worker/claim", a.claim),
		w("/v1/worker/strategies", a.registerStrategies),
		w("/v1/worker/jobs/:id/plan", a.plan),
		w("/v1/worker/jobs/:id/heartbeat", a.heartbeat),
		w("/v1/worker/jobs/:id/complete", a.complete),
		w("/v1/worker/jobs/:id/fail", a.fail),
	}
}

func actor(c *fiber.Ctx) registry.Actor { a, _ := c.Locals(keyActor).(registry.Actor); return a }
func worker(c *fiber.Ctx) store.Worker  { w, _ := c.Locals(keyWorker).(store.Worker); return w }
func ts(t time.Time) string             { return t.UTC().Format(time.RFC3339) }

func (a *app) healthz(c *fiber.Ctx) error { return c.JSON(fiber.Map{"status": "ok"}) }

func (a *app) readyz(c *fiber.Ctx) error {
	ctx, cancel := rctx(c, 3*time.Second)
	defer cancel()
	if err := a.DB.Ping(ctx); err != nil {
		return fiber.ErrServiceUnavailable
	}
	return c.JSON(fiber.Map{"status": "ready"})
}

func (a *app) login(c *fiber.Ctx) error {
	var in struct{ Email, Password string }
	if _, err := decodeStrict(c, capSmall, &in); err != nil {
		return err
	}
	ctx, cancel := rctx(c, 10*time.Second)
	defer cancel()
	res, err := a.Auth.Login(ctx, in.Email, in.Password, c.IP())
	if errors.Is(err, auth.ErrInvalidCredentials) {
		a.securityEvent(ctx, audit.LoginFailure, c.IP(), c)
		return err
	}
	if err != nil {
		return err
	}
	_ = a.DB.Tx(ctx, func(q store.Q) error {
		return audit.Write(ctx, q, audit.Entry{Action: audit.LoginSuccess, Actor: &res.UserID, ResourceType: "user", ResourceID: &res.UserID})
	})
	return c.JSON(fiber.Map{"token": res.Token, "expires_at": ts(res.ExpiresAt), "role": res.Role, "user_id": res.UserID})
}

func (a *app) createUser(c *fiber.Ctx) error {
	var in struct{ Email, Password, Role string }
	if _, err := decodeStrict(c, capSmall, &in); err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	id, err := a.Reg.CreateUser(ctx, actor(c), in.Email, in.Password, in.Role)
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id})
}

func (a *app) createWorker(c *fiber.Ctx) error {
	var in struct {
		Name        string `json:"name"`
		BackendType string `json:"backend_type"`
	}
	if _, err := decodeStrict(c, capSmall, &in); err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	id, tok, err := a.Reg.CreateWorker(ctx, actor(c), in.Name, in.BackendType)
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id, "token": tok}) // shown once
}

func (a *app) revokeWorker(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	if err := a.Reg.RevokeWorker(ctx, actor(c), id); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (a *app) rotateWorker(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	tok, err := a.Reg.RotateWorker(ctx, actor(c), id)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"token": tok}) // shown once
}

func (a *app) createProject(c *fiber.Ctx) error {
	var in struct{ Name string }
	if _, err := decodeStrict(c, capSmall, &in); err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	id, err := a.Reg.CreateProject(ctx, actor(c), in.Name)
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id})
}

func (a *app) listProjects(c *fiber.Ctx) error {
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	ps, err := a.Reg.ListProjects(ctx, cur, limit)
	if err != nil {
		return err
	}
	items, next := []fiber.Map{}, ""
	for _, p := range ps {
		items = append(items, fiber.Map{"id": p.ID, "name": p.Name, "created_at": ts(p.CreatedAt)})
		next = store.Cursor{Ts: p.CreatedAt, Id: p.ID}.Encode()
	}
	if len(ps) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func (a *app) createDataset(c *fiber.Ctx) error {
	var in struct {
		ProjectID uuid.UUID `json:"project_id"`
		Name      string    `json:"name"`
	}
	if _, err := decodeStrict(c, capSmall, &in); err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	id, err := a.Reg.CreateDataset(ctx, actor(c), in.ProjectID, in.Name)
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id})
}

func (a *app) getDataset(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	d, err := a.Reg.GetDataset(ctx, id)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": d.ID, "project_id": d.ProjectID, "name": d.Name, "head_version_id": d.HeadVersionID})
}

func dvDTO(v store.DatasetVersion) fiber.Map {
	return fiber.Map{"id": v.ID, "dataset_id": v.DatasetID, "version_no": v.VersionNo, "parent_version_id": v.Parent, "status": v.Status,
		"checksum": v.Checksum, "size_bytes": v.SizeBytes, "forget_seq": v.ForgetSeq, "created_at": ts(v.CreatedAt),
		"validation_status": v.ValidationStatus, "validation_summary": json.RawMessage(v.ValidationSummary)}
}

// uploadVersion streams the raw body (application/octet-stream) into the artifact store.
func (a *app) uploadVersion(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	if mt, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType)); err != nil || mt != "application/octet-stream" {
		return errUnsupportedMedia
	}
	var parent *uuid.UUID
	if v := c.Query("parent_version_id"); v != "" {
		p, err := uuid.Parse(v)
		if err != nil {
			return errBadRequest
		}
		parent = &p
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
	dv, err := a.Reg.UploadDatasetVersion(ctx, actor(c), id, parent, body)
	if err != nil {
		return err
	}
	return c.Status(201).JSON(dvDTO(dv))
}

func (a *app) getDatasetVersion(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	v, err := a.Reg.GetDatasetVersion(ctx, id)
	if err != nil {
		return err
	}
	return c.JSON(dvDTO(v))
}

func (a *app) createModel(c *fiber.Ctx) error {
	var in struct {
		ProjectID       uuid.UUID `json:"project_id"`
		Name            string    `json:"name"`
		TemplateName    string    `json:"template_name"`
		TemplateVersion string    `json:"template_version"`
		TrainingMode    string    `json:"training_mode"`
	}
	if _, err := decodeStrict(c, capSmall, &in); err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	var id uuid.UUID
	var err error
	if in.TemplateName == "" && in.TemplateVersion == "" && in.TrainingMode == "" {
		id, err = a.Reg.CreateModel(ctx, actor(c), in.ProjectID, in.Name)
	} else {
		id, err = a.Reg.CreateTemplatedModel(ctx, actor(c), in.ProjectID, in.Name, in.TemplateName, in.TemplateVersion, in.TrainingMode)
	}
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id})
}

func (a *app) getModel(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	m, err := a.Reg.GetModel(ctx, id)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": m.ID, "project_id": m.ProjectID, "name": m.Name, "current_version_id": m.CurrentID,
		"template_name": m.TemplateName, "template_version": m.TemplateVersion, "training_mode": m.TrainingMode})
}

func (a *app) listModelTemplates(c *fiber.Ctx) error {
	cat, err := contracts.Templates()
	if err != nil {
		return err
	}
	return c.JSON(cat)
}

func mvDTO(v store.ModelVersion) fiber.Map {
	return fiber.Map{"id": v.ID, "model_id": v.ModelID, "version_no": v.VersionNo, "status": v.Status,
		"guarantee": v.Guarantee, "path_taken": v.PathTaken, "checksum": v.Checksum, "created_at": ts(v.CreatedAt)}
}

func (a *app) listModelVersions(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	vs, err := a.Reg.ListModelVersions(ctx, id)
	if err != nil {
		return err
	}
	items := []fiber.Map{}
	for _, v := range vs {
		items = append(items, mvDTO(v))
	}
	return c.JSON(fiber.Map{"items": items})
}

func (a *app) getModelVersion(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	v, err := a.Reg.GetModelVersion(ctx, id)
	if err != nil {
		return err
	}
	return c.JSON(mvDTO(v))
}

func (a *app) createExperiment(c *fiber.Ctx) error {
	var in struct {
		ProjectID        uuid.UUID  `json:"project_id"`
		ModelID          uuid.UUID  `json:"model_id"`
		DatasetVersionID uuid.UUID  `json:"dataset_version_id"`
		BackendType      string     `json:"backend_type"`
		StrategyID       *uuid.UUID `json:"strategy_id"`
		TemplateName     string     `json:"template_name"`
		TemplateVersion  string     `json:"template_version"`
		TrainingMode     string     `json:"training_mode"`
		Params           *struct {
			Seed         int     `json:"seed"`
			MaxIter      int     `json:"max_iter"`
			Shards       int     `json:"shards"`
			ShardDelayMs int     `json:"shard_delay_ms"`
			Epochs       int     `json:"epochs"`
			BatchSize    int     `json:"batch_size"`
			HiddenUnits  int     `json:"hidden_units"`
			LearningRate float64 `json:"learning_rate"`
			L2           float64 `json:"l2"`
		} `json:"params"`
	}
	raw, err := decodeStrict(c, capJSON, &in)
	if err != nil {
		return err
	}
	key := c.Get("Idempotency-Key")
	if key != "" && !idemKeyRE.MatchString(key) {
		return errBadRequest
	}
	ei := registry.ExperimentInput{ProjectID: in.ProjectID, ModelID: in.ModelID, DatasetVersionID: in.DatasetVersionID,
		Backend: in.BackendType, MaxIter: 100, TemplateName: in.TemplateName, TemplateVersion: in.TemplateVersion, TrainingMode: in.TrainingMode}
	if ei.Backend == "" {
		ei.Backend = "local"
	}
	if in.Params != nil {
		ei.Seed, ei.MaxIter = in.Params.Seed, in.Params.MaxIter
		ei.Shards, ei.ShardDelayMs = in.Params.Shards, in.Params.ShardDelayMs
		ei.Epochs, ei.BatchSize, ei.HiddenUnits = in.Params.Epochs, in.Params.BatchSize, in.Params.HiddenUnits
		ei.LearningRate, ei.L2 = in.Params.LearningRate, in.Params.L2
	}
	ei.StrategyID = in.StrategyID
	h := sha256.Sum256(raw)
	ctx, cancel := rctx(c, 20*time.Second)
	defer cancel()
	res, err := a.Reg.CreateExperiment(ctx, actor(c), ei, key, h[:])
	if err != nil {
		if errors.Is(err, scheduler.ErrAdmission) {
			a.Log.Warn("admission.rejected", "request_id", rid(c))
		}
		return err
	}
	return c.Status(202).JSON(fiber.Map{"experiment_id": res.ExperimentID, "job_id": res.JobID, "status": res.Status})
}

func jobDTO(j store.Job, m map[string]float64) fiber.Map {
	d := fiber.Map{"id": j.ID, "type": j.Type, "status": j.Status, "backend_type": j.BackendType, "attempt": j.Attempt,
		"error_code": j.ErrorCode, "created_at": ts(j.CreatedAt), "updated_at": ts(j.UpdatedAt)}
	if m != nil {
		d["metrics"] = m
	}
	return d
}

func (a *app) getJob(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	j, m, err := a.Reg.GetJob(ctx, id)
	if err != nil {
		return err
	}
	d := jobDTO(j, m)
	if d["has_checkpoint"], err = a.Reg.JobHasCheckpoint(ctx, id); err != nil {
		return err
	}
	return c.JSON(d)
}

func (a *app) listJobs(c *fiber.Ctx) error {
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	js, err := a.Reg.ListJobs(ctx, cur, limit)
	if err != nil {
		return err
	}
	items, next := []fiber.Map{}, ""
	for _, j := range js {
		items = append(items, jobDTO(j, nil))
		next = store.Cursor{Ts: j.CreatedAt, Id: j.ID}.Encode()
	}
	if len(js) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func (a *app) cancelJob(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	if err := a.Reg.CancelJob(ctx, actor(c), id); err != nil {
		if errors.Is(err, store.ErrStale) {
			return store.ErrConflict
		}
		return err
	}
	return c.SendStatus(204)
}

func (a *app) listAudit(c *fiber.Ctx) error {
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	rs, err := a.Reg.ListAudit(ctx, cur, limit)
	if err != nil {
		return err
	}
	items, next := []fiber.Map{}, ""
	for _, r := range rs {
		items = append(items, fiber.Map{"id": r.ID, "actor_id": r.Actor, "action": r.Action, "resource_type": r.ResourceType,
			"resource_id": r.ResourceID, "metadata": r.Metadata, "created_at": ts(r.CreatedAt)})
		next = store.Cursor{Ts: r.CreatedAt, Id: r.ID}.Encode()
	}
	if len(rs) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

// --- worker routes (worker-token chain only) ---

func (a *app) claim(c *fiber.Ctx) error {
	var in struct {
		Version string `json:"worker_api_version"`
		Caps    *struct {
			Cuda *bool `json:"cuda_available"`
			GPUs *int  `json:"gpu_count"`
			VRAM *int  `json:"total_vram_mb"`
		} `json:"capabilities"`
		WaitMs *int `json:"wait_ms"`
	}
	if _, err := decodeStrict(c, capSmall, &in); err != nil {
		return err
	}
	if in.Caps == nil || in.Caps.Cuda == nil || in.Caps.GPUs == nil || in.WaitMs == nil ||
		*in.Caps.GPUs < 0 || *in.Caps.GPUs > 64 || *in.WaitMs < 0 || *in.WaitMs > 30000 ||
		(in.Caps.VRAM != nil && (*in.Caps.VRAM < 0 || *in.Caps.VRAM > 4194304)) {
		return errBadRequest
	}
	ctx, cancel := rctx(c, 40*time.Second)
	defer cancel()
	j, err := a.Worker.Claim(ctx, worker(c), in.Version, workerapi.Caps{Cuda: *in.Caps.Cuda, GPUs: *in.Caps.GPUs, VRAM: in.Caps.VRAM},
		time.Duration(*in.WaitMs)*time.Millisecond)
	if err != nil {
		return err
	}
	if j == nil {
		return c.SendStatus(204)
	}
	out := fiber.Map{"job_id": j.ID, "attempt": j.Attempt, "type": j.Type, "job_spec": json.RawMessage(j.Spec),
		"job_spec_schema_version": j.SpecVersion, "required_hardware": j.Hardware, "max_runtime_ms": j.MaxRuntimeMs}
	if j.CheckpointKey != nil && j.CheckpointChecksum != nil {
		out["checkpoint"] = fiber.Map{"uri": *j.CheckpointKey, "checksum": *j.CheckpointChecksum}
	}
	return c.JSON(out)
}

func (a *app) heartbeat(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		Attempt    *int            `json:"attempt"`
		ElapsedMs  *int64          `json:"elapsed_ms"`
		Progress   json.RawMessage `json:"progress"`
		Checkpoint *struct {
			Key      string `json:"key"`
			Checksum string `json:"checksum"`
		} `json:"checkpoint"`
	}
	if _, err := decodeStrict(c, capWorker, &in); err != nil {
		return err
	}
	if in.Attempt == nil || in.ElapsedMs == nil || *in.Attempt < 1 || *in.ElapsedMs < 0 || len(in.Progress) > 4096 ||
		(len(in.Progress) > 0 && in.Progress[0] != '{') {
		return errBadRequest
	}
	ctx, cancel := rctx(c, 10*time.Second)
	defer cancel()
	var cp *store.CheckpointRef
	if in.Checkpoint != nil {
		cp = &store.CheckpointRef{Key: in.Checkpoint.Key, Checksum: in.Checkpoint.Checksum}
	}
	if err := a.Worker.HeartbeatWithCheckpoint(ctx, worker(c), id, *in.Attempt, cp); err != nil {
		return err
	}
	return c.SendStatus(200)
}

func (a *app) complete(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		Attempt   *int `json:"attempt"`
		Artifacts []struct {
			SlotID    uuid.UUID `json:"slot_id"`
			Checksum  string    `json:"checksum"`
			SizeBytes int64     `json:"size_bytes"`
		} `json:"artifacts"`
		Metrics    map[string]float64 `json:"metrics"`
		PathTaken  string             `json:"path_taken"`
		Checkpoint *struct {
			URI      string `json:"uri"`
			Checksum string `json:"checksum"`
		} `json:"checkpoint"`
		ExclusionVerified *bool `json:"exclusion_superset_verified"`
	}
	if _, err := decodeStrict(c, capWorker, &in); err != nil {
		return err
	}
	if in.Attempt == nil || in.Artifacts == nil || in.Metrics == nil {
		return errBadRequest
	}
	ci := workerapi.CompleteInput{Attempt: *in.Attempt, Metrics: in.Metrics, PathTaken: in.PathTaken}
	ci.ExclusionVerified = in.ExclusionVerified != nil && *in.ExclusionVerified
	for _, x := range in.Artifacts {
		ci.Artifacts = append(ci.Artifacts, workerapi.ArtifactIn{SlotID: x.SlotID, Checksum: x.Checksum, SizeBytes: x.SizeBytes})
	}
	if in.Checkpoint != nil {
		ci.Checkpoint = &struct{ Key, Checksum string }{in.Checkpoint.URI, in.Checkpoint.Checksum}
	}
	ctx, cancel := rctx(c, 20*time.Second)
	defer cancel()
	if err := a.Worker.Complete(ctx, worker(c), id, ci); err != nil {
		return err
	}
	return c.SendStatus(200)
}

func (a *app) fail(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		Attempt *int    `json:"attempt"`
		Code    *string `json:"code"`
		Message *string `json:"message"`
	}
	if _, err := decodeStrict(c, capWorker, &in); err != nil {
		return err
	}
	if in.Attempt == nil || in.Code == nil || in.Message == nil || len(*in.Message) > 1024 {
		return errBadRequest
	}
	ctx, cancel := rctx(c, 10*time.Second)
	defer cancel()
	if err := a.Worker.Fail(ctx, worker(c), id, *in.Attempt, *in.Code, *in.Message); err != nil {
		return err
	}
	return c.SendStatus(200)
}

func (a *app) registerStrategies(c *fiber.Ctx) error {
	var in struct {
		Manifests []workerapi.Manifest `json:"manifests"`
	}
	if _, err := decodeStrict(c, capWorker, &in); err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	if err := a.Worker.RegisterStrategies(ctx, worker(c), in.Manifests); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"status": "registered_disabled"})
}

func (a *app) listStrategies(c *fiber.Ctx) error {
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	rows, err := a.Reg.ListStrategies(ctx)
	if err != nil {
		return err
	}
	out := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		out = append(out, fiber.Map{"id": r.ID, "name": r.Name, "version": r.Version, "api_version": r.APIVer,
			"enabled": r.Enabled, "exact_unlearning": r.Exact, "min_hardware": r.MinHardware, "created_at": r.CreatedAt})
	}
	return c.JSON(fiber.Map{"items": out})
}

func (a *app) eligibleStrategies(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	required := c.Query("required_guarantee", "any")
	if required != "any" && required != "exact" {
		return errBadRequest
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	rows, err := a.Reg.EligibleStrategies(ctx, id, required)
	if err != nil {
		return err
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, row := range rows {
		items = append(items, fiber.Map{"id": row.Strategy.ID, "name": row.Strategy.Name, "version": row.Strategy.Version,
			"eligible": row.Eligible, "reason": row.Reason, "stored_guarantee": map[bool]string{true: "exact", false: "approximate"}[policy.StaticExact(row.Strategy.Name, row.Strategy.Exact)], "guarantee_basis": guaranteeBasis(row.Strategy.Name, row.Strategy.Version, row.Strategy.Exact),
			"min_hardware": row.Strategy.MinHardware, "parameter_schema": json.RawMessage(row.ParameterSchema)})
	}
	return c.JSON(fiber.Map{"items": items})
}

func (a *app) modelVersionEvaluations(c *fiber.Ctx) error {
	id, err := pathID(c, "id")
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	rows, err := a.Reg.ModelVersionEvaluations(ctx, id)
	if err != nil {
		return err
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, row := range rows {
		items = append(items, fiber.Map{"job_id": row.JobID, "evaluation_kind": row.Kind, "status": row.Status,
			"metrics": row.Metrics, "created_at": ts(row.CreatedAt)})
	}
	return c.JSON(fiber.Map{"items": items})
}

func (a *app) setStrategy(enable bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		id, err := pathID(c, "id")
		if err != nil {
			return err
		}
		ctx, cancel := rctx(c, 15*time.Second)
		defer cancel()
		if err := a.Reg.SetStrategyEnabled(ctx, actor(c), id, enable); err != nil {
			return err
		}
		return c.JSON(fiber.Map{"enabled": enable})
	}
}

// guaranteeBasis tells the UI how a strategy's guarantee can arise without promising it: `declared_path` (exact by
// platform-declared path, e.g. SISA), `reference_evidence` (exact only if the platform evaluation measures numerical
// equivalence to the reference retrain, ADR-0014) or `none` (always approximate). Never a stored value.
func guaranteeBasis(name, version string, manifestExact bool) string {
	switch {
	case policy.StaticExact(name, manifestExact):
		return "declared_path"
	case policy.NumericExactCapable(name, version, manifestExact):
		return "reference_evidence"
	}
	return "none"
}

// listUsers is the admin user list: allowlisted fields only (no hash, no token, no IP). Emails are PII and the route is
// admin-only (data-class table: emails appear only on the admin user screen).
func (a *app) listUsers(c *fiber.Ctx) error {
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	var us []store.User
	if err := a.DB.Tx(ctx, func(q store.Q) (e error) { us, e = store.ListUsers(ctx, q, cur, limit); return }); err != nil {
		return err
	}
	items, next := []fiber.Map{}, ""
	for _, u := range us {
		items = append(items, fiber.Map{"id": u.ID, "email": u.Email, "role": u.Role, "enabled": u.Enabled,
			"system": u.ID == store.SystemUserID(), "created_at": ts(u.CreatedAt)})
		next = store.Cursor{Ts: u.CreatedAt, Id: u.ID}.Encode()
	}
	if len(us) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

// listWorkers is the admin worker list: identity, reported hardware hints and lifecycle only. Reported capabilities
// are routing hints, never grants (SEC-WRK-03). No token material of any kind.
func (a *app) listWorkers(c *fiber.Ctx) error {
	cur, limit, err := pageParams(c)
	if err != nil {
		return err
	}
	ctx, cancel := rctx(c, 15*time.Second)
	defer cancel()
	var ws []store.WorkerRow
	if err := a.DB.Tx(ctx, func(q store.Q) (e error) { ws, e = store.ListWorkers(ctx, q, cur, limit); return }); err != nil {
		return err
	}
	items, next := []fiber.Map{}, ""
	for _, w := range ws {
		item := fiber.Map{"id": w.ID, "name": w.Name, "backend_type": w.Backend, "cuda_available": w.CudaAvailable,
			"gpu_count": w.GPUCount, "total_vram_mb": w.TotalVRAMMb, "created_at": ts(w.CreatedAt), "revoked": w.Revoked != nil}
		if w.LastSeenAt != nil {
			item["last_seen_at"] = ts(*w.LastSeenAt)
		}
		items = append(items, item)
		next = store.Cursor{Ts: w.CreatedAt, Id: w.ID}.Encode()
	}
	if len(ws) < limit {
		next = ""
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}
