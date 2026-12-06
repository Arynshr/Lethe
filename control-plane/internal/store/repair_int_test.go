//go:build integration

package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/testkit"
)

type repairSeed struct {
	userA, userB, project, model, cur, old uuid.UUID
}

// seedRepair creates two users, a project, a model with a current and a superseded version (superuser, test-only).
func seedRepair(t *testing.T, pg testkit.PG) repairSeed {
	t.Helper()
	ctx := context.Background()
	su, err := pgx.Connect(ctx, pg.SuperDSN)
	if err != nil {
		t.Fatal("superuser connect failed")
	}
	defer su.Close(ctx)
	s := repairSeed{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	for _, q := range []struct {
		sql string
		a   []any
	}{
		{`INSERT INTO users(id,email,password_hash,role) VALUES ($1,'a@x.zz','h','admin'),($2,'b@x.zz','h','admin')`, []any{s.userA, s.userB}},
		{`INSERT INTO projects(id,name,owner_id) VALUES ($1,'p',$2)`, []any{s.project, s.userA}},
		{`INSERT INTO models(id,project_id,name) VALUES ($1,$2,'m')`, []any{s.model, s.project}},
		{`INSERT INTO model_versions(id,model_id,version_no,status) VALUES ($1,$2,1,'superseded'),($3,$2,2,'current')`, []any{s.old, s.model, s.cur}},
	} {
		if _, err := su.Exec(ctx, q.sql, q.a...); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func rollback(s repairSeed, requester uuid.UUID) store.Repair {
	old := s.old
	return store.Repair{ID: uuid.New(), Type: "rollback", Status: policy.StPendingApproval, RequiredGuarantee: "any", ProjectID: s.project,
		TargetModelID: s.model, BaseModelVersionID: s.cur, RequestedBy: requester, RollbackTo: &old}
}

func TestRepair_SelfApprovalRejectedByTheDBCheckEvenIfTheHandlerIsBypassed(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	s := seedRepair(t, pg)
	db := openApp(t, pg)
	r := rollback(s, s.userA)
	if err := db.Tx(ctx, func(q store.Q) error { return store.InsertRepair(ctx, q, r) }); err != nil {
		t.Fatal(err)
	}
	// Layer 2 alone: raw statement as lethe_app (the handler/policy check is not involved).
	c, err := pgx.Connect(ctx, pg.AppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if _, err := c.Exec(ctx, `UPDATE repair_requests SET approved_by=$2 WHERE id=$1`, r.ID, s.userA); err == nil {
		t.Fatal("DB CHECK no_self_approval must reject approved_by = requested_by")
	}
	// Through the single transition function: self-approval conflicts, a different approver succeeds.
	err = db.Tx(ctx, func(q store.Q) error {
		return store.TransitionRepair(ctx, q, r.ID, policy.StPendingApproval, policy.StCompleted, store.RepairPatch{ApprovedBy: &s.userA})
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("self approval via transition: %v", err)
	}
	if err := db.Tx(ctx, func(q store.Q) error {
		return store.TransitionRepair(ctx, q, r.ID, policy.StPendingApproval, policy.StCompleted, store.RepairPatch{ApprovedBy: &s.userB})
	}); err != nil {
		t.Fatalf("different approver: %v", err)
	}
}

func TestRepair_OneActivePerModelAndTerminalStatesNeverChange(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	s := seedRepair(t, pg)
	db := openApp(t, pg)
	first, second := rollback(s, s.userA), rollback(s, s.userB)
	if err := db.Tx(ctx, func(q store.Q) error { return store.InsertRepair(ctx, q, first) }); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(ctx, func(q store.Q) error { return store.InsertRepair(ctx, q, second) }); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a second live repair for the model must conflict, got %v", err)
	}
	tr := func(id uuid.UUID, from, to string) error {
		return db.Tx(ctx, func(q store.Q) error { return store.TransitionRepair(ctx, q, id, from, to, store.RepairPatch{}) })
	}
	if err := tr(first.ID, policy.StRunning, policy.StCancelled); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("wrong expected status (and illegal edge) must conflict: %v", err)
	}
	if err := tr(first.ID, policy.StPendingApproval, policy.StRejected); err != nil {
		t.Fatal(err)
	}
	for _, to := range policy.AllRepairStatuses {
		if err := tr(first.ID, policy.StRejected, to); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("terminal rejected → %s must conflict, got %v", to, err)
		}
	}
	if err := db.Tx(ctx, func(q store.Q) error { return store.InsertRepair(ctx, q, second) }); err != nil {
		t.Fatalf("a finished repair frees the model: %v", err)
	}
}

func TestRepair_SiblingDatasetCandidatesShareAParentButOnlyOneCanBeAccepted(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	s := seedRepair(t, pg)
	su, err := pgx.Connect(ctx, pg.SuperDSN)
	if err != nil {
		t.Fatal("superuser connect failed")
	}
	defer su.Close(ctx)
	dataset, head := uuid.New(), uuid.New()
	if _, err := su.Exec(ctx, `INSERT INTO datasets(id,project_id,name) VALUES ($1,$2,'sibling-test')`, dataset, s.project); err != nil {
		t.Fatal(err)
	}
	if _, err := su.Exec(ctx, `INSERT INTO dataset_versions(id,dataset_id,version_no,status,uri,checksum,size_bytes)
		VALUES ($1,$2,1,'head','datasets/sibling-test.parquet','a',2)`, head, dataset); err != nil {
		t.Fatal(err)
	}
	if _, err := su.Exec(ctx, `UPDATE datasets SET head_version_id=$2 WHERE id=$1`, dataset, head); err != nil {
		t.Fatal(err)
	}
	db := openApp(t, pg)
	parent, err := store.GetDatasetVersionFull(ctx, db.Pool(), head)
	if err != nil {
		t.Fatal(err)
	}
	first, second := uuid.New(), uuid.New()
	for _, candidate := range []uuid.UUID{first, second} {
		err := db.Tx(ctx, func(q store.Q) error {
			return store.InsertCandidateDatasetVersion(ctx, q, candidate, dataset, parent,
				"datasets/"+candidate.String()+"/data.parquet", "models/"+candidate.String()+"/exclusion.json", "checksum")
		})
		if err != nil {
			t.Fatalf("sibling candidate insert: %v", err)
		}
	}
	if err := db.Tx(ctx, func(q store.Q) error { return store.PromoteDatasetCandidate(ctx, q, dataset, first) }); err != nil {
		t.Fatalf("first candidate approval: %v", err)
	}
	if err := db.Tx(ctx, func(q store.Q) error { return store.PromoteDatasetCandidate(ctx, q, dataset, second) }); err == nil {
		t.Fatal("a second accepted child of the same base must be rejected")
	}
}

func TestRepair_ConcurrentDecisionHasOneWinner(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	s := seedRepair(t, pg)
	db := openApp(t, pg)
	r := rollback(s, s.userA)
	if err := db.Tx(ctx, func(q store.Q) error { return store.InsertRepair(ctx, q, r) }); err != nil {
		t.Fatal(err)
	}
	res := make(chan error, 2)
	for _, to := range []string{policy.StCompleted, policy.StRejected} {
		go func() {
			res <- db.Tx(ctx, func(q store.Q) error {
				p := store.RepairPatch{}
				if to == policy.StCompleted {
					p.ApprovedBy = &s.userB
				}
				return store.TransitionRepair(ctx, q, r.ID, policy.StPendingApproval, to, p)
			})
		}()
	}
	var ok, conflict int
	for range 2 {
		switch err := <-res; {
		case err == nil:
			ok++
		case errors.Is(err, store.ErrConflict):
			conflict++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("approve/reject race: want one winner and one 409, got ok=%d conflict=%d", ok, conflict)
	}
}

func TestRepair_AppRoleCannotDeleteOrTruncate(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	c, err := pgx.Connect(ctx, pg.AppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	for _, q := range []string{`DELETE FROM repair_requests`, `TRUNCATE repair_requests`, `DELETE FROM drift_events`} {
		if _, err := c.Exec(ctx, q); err == nil {
			t.Fatalf("lethe_app must not run %q", q)
		}
	}
}

func TestRepair_PromoteSupersedesAndKeepsASingleCurrent(t *testing.T) {
	pg := testkit.NewDB(t)
	ctx := context.Background()
	s := seedRepair(t, pg)
	db := openApp(t, pg)
	if err := db.Tx(ctx, func(q store.Q) error { return store.PromoteModelVersion(ctx, q, s.model, s.old, "superseded") }); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.Pool().QueryRow(ctx, `SELECT count(*) FROM model_versions WHERE model_id=$1 AND status='current'`, s.model).Scan(&n); err != nil || n != 1 {
		t.Fatalf("exactly one current version expected, got %d (%v)", n, err)
	}
	if err := db.Tx(ctx, func(q store.Q) error { return store.PromoteModelVersion(ctx, q, s.model, s.cur, "ready") }); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("promoting from the wrong source status must conflict, got %v", err)
	}
}
