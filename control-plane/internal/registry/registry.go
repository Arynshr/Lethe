// Package registry holds the user-facing use cases (projects, datasets, models, experiments, admin).
// Privileged use cases re-check the role themselves (SEC-AUTHZ-02).
package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/mail"

	"github.com/google/uuid"

	"lethe/contracts"
	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/auth"
	"lethe/control-plane/internal/jobspec"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
)

var (
	ErrForbidden    = errors.New("forbidden")
	ErrValidation   = errors.New("validation failed")
	ErrIdemMismatch = errors.New("idempotency key reused with a different body")
)

// Actor is the authenticated principal; identity is never taken from a request body (SEC-AUTHZ-03).
type Actor struct {
	ID   uuid.UUID
	Role string
}

// Service implements the use cases.
type Service struct {
	DB             *store.DB
	FS             *store.FS
	Sched          scheduler.Backend
	Hasher         *auth.Hasher
	MaxUpload      int64
	MinUpRate      int64
	DefaultMaxIter int
	// JobEnded runs in the same transaction when a job is cancelled, so its repair never outlives it.
	JobEnded func(ctx context.Context, q store.Q, job uuid.UUID, code string) error
}

var roleRank = map[string]int{"viewer": 1, "operator": 2, "admin": 3}

// AtLeast reports whether the principal's role is at least `role`.
func (a Actor) AtLeast(role string) bool { return a.atLeast(role) }

func (a Actor) atLeast(role string) bool {
	return roleRank[a.Role] >= roleRank[role] && roleRank[role] > 0
}

func (s *Service) audit(ctx context.Context, q store.Q, a Actor, action, rtype string, rid uuid.UUID, meta map[string]any) error {
	return audit.Write(ctx, q, audit.Entry{Action: action, Actor: &a.ID, ResourceType: rtype, ResourceID: &rid, Meta: meta})
}

// CreateUser (admin): the admin sets the initial password; there is no signup or reset (SEC-AUTH-09).
func (s *Service) CreateUser(ctx context.Context, a Actor, email, password, role string) (uuid.UUID, error) {
	if !a.atLeast("admin") {
		return uuid.Nil, ErrForbidden
	}
	if _, err := mail.ParseAddress(email); err != nil || len(email) > 254 || roleRank[role] == 0 {
		return uuid.Nil, ErrValidation
	}
	if err := auth.ValidatePassword(password); err != nil {
		return uuid.Nil, ErrValidation
	}
	h, err := s.Hasher.Hash(password)
	if err != nil {
		return uuid.Nil, err
	}
	id := uuid.New()
	err = s.DB.Tx(ctx, func(q store.Q) error {
		if err := store.InsertUser(ctx, q, id, email, &h, role); err != nil {
			return err
		}
		return s.audit(ctx, q, a, audit.UserCreate, "user", id, map[string]any{"role": role})
	})
	return id, err
}

// CreateWorker (admin) returns the token once; only its hash is stored (SEC-WRK-01).
func (s *Service) CreateWorker(ctx context.Context, a Actor, name, backend string) (id uuid.UUID, token string, err error) {
	if !a.atLeast("admin") {
		return uuid.Nil, "", ErrForbidden
	}
	if n := len(name); n < 1 || n > 64 || (backend != "local" && backend != "remote") {
		return uuid.Nil, "", ErrValidation
	}
	token, hash, err := auth.NewWorkerToken()
	if err != nil {
		return uuid.Nil, "", err
	}
	id = uuid.New()
	err = s.DB.Tx(ctx, func(q store.Q) error {
		if err := store.InsertWorker(ctx, q, id, name, backend, uuid.New(), hash); err != nil {
			return err
		}
		return s.audit(ctx, q, a, audit.WorkerCreate, "worker", id, map[string]any{"backend_type": backend})
	})
	if err != nil {
		return uuid.Nil, "", err
	}
	return id, token, nil
}

// RevokeWorker (admin) takes effect on the worker's next request.
func (s *Service) RevokeWorker(ctx context.Context, a Actor, id uuid.UUID) error {
	if !a.atLeast("admin") {
		return ErrForbidden
	}
	return s.DB.Tx(ctx, func(q store.Q) error {
		if err := store.RevokeWorker(ctx, q, id); err != nil {
			return err
		}
		return s.audit(ctx, q, a, audit.WorkerRevoke, "worker", id, nil)
	})
}

// ListStrategies returns registered strategies (response-safe projection).
func (s *Service) ListStrategies(ctx context.Context) ([]store.Strategy, error) {
	return store.ListStrategies(ctx, s.DB.Pool())
}

// Eligibility is a server-authoritative strategy choice with a closed reason code.
type Eligibility struct {
	Strategy        store.Strategy
	Eligible        bool
	Reason          string
	ParameterSchema json.RawMessage
}

// EligibleStrategies filters installed strategies against immutable model template/mode facts.
func (s *Service) EligibleStrategies(ctx context.Context, version uuid.UUID, required string) ([]Eligibility, error) {
	mv, err := store.GetModelVersion(ctx, s.DB.Pool(), version)
	if err != nil {
		return nil, err
	}
	model, err := store.GetModel(ctx, s.DB.Pool(), mv.ModelID)
	if err != nil {
		return nil, err
	}
	rows, err := store.ListStrategies(ctx, s.DB.Pool())
	if err != nil {
		return nil, err
	}
	template := ""
	mode := ""
	if model.TemplateName != nil && model.TemplateVersion != nil && model.TrainingMode != nil {
		template, mode = *model.TemplateName+"@"+*model.TemplateVersion, *model.TrainingMode
	}
	out := make([]Eligibility, 0, len(rows))
	for _, strategy := range rows {
		var manifest struct {
			CompatibleTemplates []string        `json:"compatible_templates"`
			CompatibleModes     []string        `json:"compatible_training_modes"`
			ParameterSchema     json.RawMessage `json:"parameter_schema"`
		}
		if json.Unmarshal(strategy.Manifest, &manifest) != nil {
			return nil, ErrValidation
		}
		item := Eligibility{Strategy: strategy, Eligible: true, ParameterSchema: manifest.ParameterSchema}
		switch {
		case strategy.MinHardware == "gpu":
			item.Eligible, item.Reason = false, "requires_gpu"
		case !strategy.Enabled:
			item.Eligible, item.Reason = false, "disabled"
		case template == "" || !contains(manifest.CompatibleTemplates, template):
			item.Eligible, item.Reason = false, "template_incompatible"
		case !contains(manifest.CompatibleModes, mode):
			item.Eligible, item.Reason = false, "training_mode_incompatible"
		case required == policy.RequireExact && !policy.StaticExact(strategy.Name, strategy.Exact):
			item.Eligible, item.Reason = false, "guarantee_unmet"
		}
		out = append(out, item)
	}
	return out, nil
}

// ModelVersionEvaluations returns aggregate-only frozen evidence.
func (s *Service) ModelVersionEvaluations(ctx context.Context, version uuid.UUID) ([]store.Evaluation, error) {
	return store.ModelVersionEvaluations(ctx, s.DB.Pool(), version)
}

// SetStrategyEnabled (admin) enables or disables a registered strategy; audited in the same transaction.
func (s *Service) SetStrategyEnabled(ctx context.Context, a Actor, id uuid.UUID, enabled bool) error {
	if !a.atLeast("admin") {
		return ErrForbidden
	}
	action := audit.StrategyDisable
	if enabled {
		action = audit.StrategyEnable
	}
	return s.DB.Tx(ctx, func(q store.Q) error {
		if err := store.SetStrategyEnabled(ctx, q, id, enabled); err != nil {
			return err
		}
		return s.audit(ctx, q, a, action, "strategy", id, nil)
	})
}

// RotateWorker (admin) issues a new token (shown once) and revokes the old ones immediately.
func (s *Service) RotateWorker(ctx context.Context, a Actor, id uuid.UUID) (string, error) {
	if !a.atLeast("admin") {
		return "", ErrForbidden
	}
	token, hash, err := auth.NewWorkerToken()
	if err != nil {
		return "", err
	}
	err = s.DB.Tx(ctx, func(q store.Q) error {
		if err := store.RotateWorkerToken(ctx, q, id, uuid.New(), hash); err != nil {
			return err
		}
		return s.audit(ctx, q, a, audit.WorkerRotate, "worker", id, nil)
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func validName(n string) bool { return len(n) >= 1 && len(n) <= 128 }

// CreateProject creates a project owned by the actor.
func (s *Service) CreateProject(ctx context.Context, a Actor, name string) (uuid.UUID, error) {
	if !a.atLeast("operator") {
		return uuid.Nil, ErrForbidden
	}
	if !validName(name) {
		return uuid.Nil, ErrValidation
	}
	id := uuid.New()
	return id, s.DB.Tx(ctx, func(q store.Q) error { return store.InsertProject(ctx, q, id, name, a.ID) })
}

// ListProjects pages projects.
func (s *Service) ListProjects(ctx context.Context, after *store.Cursor, limit int) ([]store.Project, error) {
	return store.ListProjects(ctx, s.DB.Pool(), after, limit)
}

// CreateDataset creates a dataset under a project.
func (s *Service) CreateDataset(ctx context.Context, a Actor, project uuid.UUID, name string) (uuid.UUID, error) {
	if !a.atLeast("operator") {
		return uuid.Nil, ErrForbidden
	}
	if !validName(name) {
		return uuid.Nil, ErrValidation
	}
	id := uuid.New()
	return id, s.DB.Tx(ctx, func(q store.Q) error { return store.InsertDataset(ctx, q, id, project, name) })
}

// GetDataset returns dataset metadata.
func (s *Service) GetDataset(ctx context.Context, id uuid.UUID) (store.Dataset, error) {
	return store.GetDataset(ctx, s.DB.Pool(), id)
}

// UploadDatasetVersion streams the body to the artifact store (hash while streaming, server-chosen
// key), then appends the version under optimistic concurrency. Partial objects never survive a failure
// and no network/IO happens inside the DB transaction (SEC-API-12, SEC-DB-04).
func (s *Service) UploadDatasetVersion(ctx context.Context, a Actor, dataset uuid.UUID, expectedHead *uuid.UUID, body io.Reader) (store.DatasetVersion, error) {
	if !a.atLeast("operator") {
		return store.DatasetVersion{}, ErrForbidden
	}
	if _, err := store.GetDataset(ctx, s.DB.Pool(), dataset); err != nil {
		return store.DatasetVersion{}, err
	}
	vid := uuid.New()
	key := "datasets/" + dataset.String() + "/" + vid.String() + "/data.parquet"
	n, sum, err := s.FS.Put(ctx, key, []string{"datasets"}, body, s.MaxUpload, s.MinUpRate)
	if err != nil {
		return store.DatasetVersion{}, err
	}
	if n == 0 {
		s.FS.Discard(key)
		return store.DatasetVersion{}, ErrValidation
	}
	var dv store.DatasetVersion
	err = s.DB.Tx(ctx, func(q store.Q) error {
		var e error
		if dv, e = store.AppendDatasetVersion(ctx, q, dataset, vid, expectedHead, key, sum, n); e != nil {
			return e
		}
		jobID := uuid.New()
		spec, err := json.Marshal(queue.EvaluateSpecV2{Kind: "evaluate", EvaluationKind: "dataset_validation",
			DatasetVersionID: vid, Dataset: queue.DatasetRef{Key: key, Checksum: sum, SizeBytes: n}, Seed: 0,
			Slots: []queue.Slot{}, CheckpointPrefix: "checkpoints/" + jobID.String()})
		if err != nil {
			return err
		}
		if _, _, err := s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: jobID, CreatedBy: a.ID,
			DedupKey: "dataset-validation:" + vid.String(), Type: "evaluate", Backend: "local", Hardware: "cpu",
			Spec: spec, SpecVersion: queue.SpecVersionEvaluateV2}); err != nil {
			return err
		}
		return s.audit(ctx, q, a, audit.DatasetUpload, "dataset_version", vid, map[string]any{"size_bytes": n, "version_no": dv.VersionNo})
	})
	if err != nil {
		s.FS.Discard(key)
		return store.DatasetVersion{}, err
	}
	return dv, nil
}

// GetDatasetVersion returns metadata only.
func (s *Service) GetDatasetVersion(ctx context.Context, id uuid.UUID) (store.DatasetVersion, error) {
	return store.GetDatasetVersion(ctx, s.DB.Pool(), id)
}

// CreateModel creates a model under a project.
func (s *Service) CreateModel(ctx context.Context, a Actor, project uuid.UUID, name string) (uuid.UUID, error) {
	if !a.atLeast("operator") {
		return uuid.Nil, ErrForbidden
	}
	if !validName(name) {
		return uuid.Nil, ErrValidation
	}
	id := uuid.New()
	return id, s.DB.Tx(ctx, func(q store.Q) error { return store.InsertModel(ctx, q, id, project, name) })
}

// CreateTemplatedModel creates a model whose template and training mode are immutable for its lineage (R-TPL).
func (s *Service) CreateTemplatedModel(ctx context.Context, a Actor, project uuid.UUID, name, template, version, mode string) (uuid.UUID, error) {
	if !a.atLeast("operator") {
		return uuid.Nil, ErrForbidden
	}
	if !validName(name) || (mode != "standard" && mode != "sisa") {
		return uuid.Nil, ErrValidation
	}
	cat, err := contracts.Templates()
	if err != nil {
		return uuid.Nil, err
	}
	t, ok := cat.FindTemplate(template, version)
	if !ok || !contains(t.TrainingModes, mode) {
		return uuid.Nil, ErrValidation
	}
	id := uuid.New()
	return id, s.DB.Tx(ctx, func(q store.Q) error {
		return store.InsertTemplatedModel(ctx, q, id, project, name, &template, &version, &mode)
	})
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// GetModel returns model metadata.
func (s *Service) GetModel(ctx context.Context, id uuid.UUID) (store.Model, error) {
	return store.GetModel(ctx, s.DB.Pool(), id)
}

// GetModelVersion returns metadata only.
func (s *Service) GetModelVersion(ctx context.Context, id uuid.UUID) (store.ModelVersion, error) {
	return store.GetModelVersion(ctx, s.DB.Pool(), id)
}

// ExperimentInput is the validated request.
type ExperimentInput struct {
	ProjectID, ModelID, DatasetVersionID        uuid.UUID
	Backend                                     string
	Seed, MaxIter                               int
	TemplateName, TemplateVersion, TrainingMode string
	Epochs, BatchSize, HiddenUnits              int
	LearningRate, L2                            float64
	StrategyID                                  *uuid.UUID // optional: run a registered, enabled strategy (SISA)
	Shards, ShardDelayMs                        int
}

func validShards(in ExperimentInput) bool {
	if in.StrategyID == nil {
		return in.Shards == 0 && in.ShardDelayMs == 0
	}
	return in.Shards >= 2 && in.Shards <= 16 && in.ShardDelayMs >= 0 && in.ShardDelayMs <= 5000
}

func strategyRef(s *store.StrategyInfo) *queue.StrategyRef {
	if s == nil {
		return nil
	}
	return &queue.StrategyRef{Name: s.Name, Version: s.Version}
}

// JobHasCheckpoint exposes only whether a checkpoint exists (never its key).
func (s *Service) JobHasCheckpoint(ctx context.Context, id uuid.UUID) (bool, error) {
	return store.JobHasCheckpoint(ctx, s.DB.Pool(), id)
}

// ExperimentResult is the 202 body.
type ExperimentResult struct {
	ExperimentID, JobID uuid.UUID
	Status              string
	Replayed            bool
}

// CreateExperiment builds the train job spec from DB rows only (SEC-WRK-08): model and dataset
// version must belong to the project (SQL-scoped) and the dataset version must be head (SEC-DATA-05).
func (s *Service) CreateExperiment(ctx context.Context, a Actor, in ExperimentInput, idemKey string, bodyHash []byte) (ExperimentResult, error) {
	if !a.atLeast("operator") {
		return ExperimentResult{}, ErrForbidden
	}
	if in.Backend != "local" && in.Backend != "remote" || in.MaxIter < 1 || in.MaxIter > 1000 || !validShards(in) {
		return ExperimentResult{}, ErrValidation
	}
	var res ExperimentResult
	err := s.DB.Tx(ctx, func(q store.Q) error {
		if idemKey != "" {
			it, err := store.IdemGet(ctx, q, a.ID, idemKey)
			if err != nil {
				return err
			}
			if it != nil {
				if !bytes.Equal(it.BodyHash, bodyHash) {
					return ErrIdemMismatch
				}
				jid, err := store.ExperimentJob(ctx, q, it.Resource)
				if err != nil {
					return err
				}
				j, err := store.GetJob(ctx, q, jid)
				if err != nil {
					return err
				}
				res = ExperimentResult{ExperimentID: it.Resource, JobID: jid, Status: j.Status, Replayed: true}
				return nil
			}
		}
		if err := store.ModelInProject(ctx, q, in.ModelID, in.ProjectID); err != nil {
			return err
		}
		model, err := store.GetModel(ctx, q, in.ModelID)
		if err != nil {
			return err
		}
		d, err := store.DatasetInputScoped(ctx, q, in.DatasetVersionID, in.ProjectID)
		if err != nil {
			return err
		}
		if d.Status != "head" || d.ValidationStatus != "valid" {
			return store.ErrConflict
		}
		var strat *store.StrategyInfo
		specVersion, hardware := queue.SpecVersionTrain, "cpu"
		if in.StrategyID != nil {
			si, err := store.GetStrategy(ctx, q, *in.StrategyID)
			if errors.Is(err, store.ErrNotFound) || err == nil && !si.Enabled {
				return ErrValidation // unknown or disabled strategy (SEC-WRK-08)
			}
			if err != nil {
				return err
			}
			strat, specVersion, hardware = &si, queue.SpecVersionSISATrain, si.MinHardware
			// Order (ADR-0004): hardware 422 first so the missing capability is named (lethe.md §9.6), then the
			// platform train-capability allowlist, then spec validation. Fail closed on every step.
			if hardware == "gpu" {
				n, err := s.Sched.GPUWorkers(ctx, q, in.Backend)
				if err != nil {
					return err
				}
				if n == 0 {
					return scheduler.ErrHardwareUnavailable
				}
			}
			if !policy.SupportsTrain(si.Name, si.Version) {
				return ErrValidation
			}
		}
		jobID, slot := uuid.New(), uuid.New()
		dataset := queue.DatasetRef{Key: d.Key, Checksum: d.Checksum, SizeBytes: d.SizeBytes}
		slots := []queue.Slot{{SlotID: slot, Kind: "model", Key: "models/" + in.ModelID.String() + "/" + slot.String() + "/model.safetensors"}}
		var spec []byte
		if model.TemplateName != nil {
			if model.TemplateVersion == nil || model.TrainingMode == nil || in.TemplateName != *model.TemplateName ||
				in.TemplateVersion != *model.TemplateVersion || in.TrainingMode != *model.TrainingMode {
				return ErrValidation
			}
			catalogue, cerr := contracts.LoadTemplates()
			tmpl, found := catalogue.FindTemplate(*model.TemplateName, *model.TemplateVersion)
			if cerr != nil || !found {
				return ErrValidation // fail closed: a model whose template is not installed cannot be trained
			}
			if err := pinTemplateParams(tmpl, &in); err != nil {
				return err
			}
			if *model.TrainingMode == "standard" && strat != nil || *model.TrainingMode == "sisa" && strat == nil {
				return ErrValidation
			}
			if *model.TrainingMode == "standard" {
				specVersion = queue.SpecVersionTrainV2
				spec, err = json.Marshal(queue.TrainSpecV2{Kind: "train", ModelID: in.ModelID, DatasetVersionID: in.DatasetVersionID,
					Dataset: dataset, Template: queue.TemplateRef{Name: *model.TemplateName, Version: *model.TemplateVersion}, TrainingMode: *model.TrainingMode,
					Parameters: queue.TemplateParams{Epochs: in.Epochs, BatchSize: in.BatchSize, LearningRate: in.LearningRate, L2: in.L2,
						Seed: in.Seed, HiddenUnits: in.HiddenUnits, Shards: in.Shards}, Slots: slots, CheckpointPrefix: "checkpoints/" + jobID.String()})
			} else {
				template := queue.TemplateRef{Name: *model.TemplateName, Version: *model.TemplateVersion}
				parameters := queue.TemplateParams{Epochs: in.Epochs, BatchSize: in.BatchSize, LearningRate: in.LearningRate, L2: in.L2,
					Seed: in.Seed, HiddenUnits: in.HiddenUnits, Shards: in.Shards}
				spec, err = json.Marshal(queue.Spec{Kind: "train", ModelID: in.ModelID, DatasetVersionID: in.DatasetVersionID, Dataset: dataset,
					Slots: slots, CheckpointPrefix: "checkpoints/" + jobID.String(), Params: queue.TrainParams{Seed: in.Seed, MaxIter: in.Epochs,
						Shards: in.Shards, ShardDelayMs: in.ShardDelayMs}, Strategy: strategyRef(strat), Template: &template,
					TrainingMode: *model.TrainingMode, Parameters: &parameters})
			}
		} else {
			spec, err = json.Marshal(queue.Spec{Kind: "train", ModelID: in.ModelID, DatasetVersionID: in.DatasetVersionID, Dataset: dataset,
				Slots: slots, CheckpointPrefix: "checkpoints/" + jobID.String(), Params: queue.TrainParams{Seed: in.Seed, MaxIter: in.MaxIter,
					Shards: in.Shards, ShardDelayMs: in.ShardDelayMs}, Strategy: strategyRef(strat)})
		}
		if err != nil {
			return err
		}
		if strat != nil && jobspec.Validate(strat.Schema, spec) != nil {
			return ErrValidation // bad specs go back to the requester, never to a worker
		}
		dedup := "exp:" + jobID.String()
		if idemKey != "" {
			h := sha256.Sum256([]byte(a.ID.String() + "|" + idemKey))
			dedup = "exp:" + hex.EncodeToString(h[:])
		}
		id, existing, err := s.Sched.Submit(ctx, q, scheduler.JobRequest{ID: jobID, CreatedBy: a.ID, DedupKey: dedup, Type: "train",
			Backend: in.Backend, Hardware: hardware, Spec: spec, SpecVersion: specVersion})
		if err != nil {
			return err
		}
		if existing {
			exp, err := store.ExperimentByJob(ctx, q, id)
			if err != nil {
				return err
			}
			res = ExperimentResult{ExperimentID: exp, JobID: id, Status: "queued", Replayed: true}
			return nil
		}
		if strat != nil {
			if err := store.SetJobStrategy(ctx, q, id, strat.ID); err != nil {
				return err
			}
		}
		exp := uuid.New()
		if err := store.InsertExperiment(ctx, q, exp, in.ProjectID, in.ModelID, in.DatasetVersionID, id, a.ID); err != nil {
			return err
		}
		if idemKey != "" {
			if err := store.IdemPut(ctx, q, a.ID, idemKey, bodyHash, "experiment", exp); err != nil {
				return err
			}
		}
		res = ExperimentResult{ExperimentID: exp, JobID: id, Status: "queued"}
		return s.audit(ctx, q, a, audit.TrainSubmit, "job", id, map[string]any{"backend_type": in.Backend})
	})
	return res, err
}

// GetJob returns the user-facing job projection and its metrics.
func (s *Service) GetJob(ctx context.Context, id uuid.UUID) (store.Job, map[string]float64, error) {
	j, err := store.GetJob(ctx, s.DB.Pool(), id)
	if err != nil {
		return j, nil, err
	}
	m, err := store.ListMetrics(ctx, s.DB.Pool(), id)
	return j, m, err
}

// ListJobs pages jobs.
func (s *Service) ListJobs(ctx context.Context, after *store.Cursor, limit int) ([]store.Job, error) {
	return store.ListJobs(ctx, s.DB.Pool(), after, limit)
}

// CancelJob cancels a queued or running job (operator).
func (s *Service) CancelJob(ctx context.Context, a Actor, id uuid.UUID) error {
	if !a.atLeast("operator") {
		return ErrForbidden
	}
	return s.DB.Tx(ctx, func(q store.Q) error {
		from, err := s.Sched.Cancel(ctx, q, id)
		if err != nil {
			return err
		}
		if s.JobEnded != nil {
			if err := s.JobEnded(ctx, q, id, "cancelled"); err != nil {
				return err
			}
		}
		return s.audit(ctx, q, a, audit.JobCancel, "job", id, map[string]any{"from": string(from)})
	})
}

// ListAudit pages audit rows (viewer-readable, safe by construction).
func (s *Service) ListAudit(ctx context.Context, after *store.Cursor, limit int) ([]audit.Row, error) {
	return audit.List(ctx, s.DB.Pool(), after, limit)
}

// ListModelVersions returns a model's versions (metadata only).
func (s *Service) ListModelVersions(ctx context.Context, model uuid.UUID) ([]store.ModelVersion, error) {
	if _, err := store.GetModel(ctx, s.DB.Pool(), model); err != nil {
		return nil, err
	}
	return store.ListModelVersions(ctx, s.DB.Pool(), model)
}

// PromoteModelVersion (admin) makes a trained `ready` version current. The promoter must differ from the user who
// submitted the training job (lethe.md §17.1). Repair candidates are promoted only through approval (SEC-DATA-07).
func (s *Service) PromoteModelVersion(ctx context.Context, a Actor, id uuid.UUID) error {
	if !a.atLeast("admin") {
		return ErrForbidden
	}
	return s.DB.Tx(ctx, func(q store.Q) error {
		v, err := store.GetModelVersionFull(ctx, q, id)
		if err != nil {
			return err
		}
		if _, err := store.LockModelCurrent(ctx, q, v.ModelID); err != nil {
			return err
		}
		creator, err := store.ModelVersionCreator(ctx, q, id)
		if err != nil {
			return store.ErrConflict // no provenance → fail closed
		}
		if creator == a.ID {
			return ErrForbidden
		}
		templated, err := store.ModelHasTemplate(ctx, q, v.ModelID)
		if err != nil {
			return err
		}
		if templated {
			ready, err := store.InitialPromotionReady(ctx, q, id)
			if err != nil || !ready {
				return store.ErrConflict
			}
		}
		if err := store.PromoteModelVersion(ctx, q, v.ModelID, id, "ready"); err != nil {
			return err
		}
		return s.audit(ctx, q, a, audit.ModelPromote, "model_version", id, nil)
	})
}
