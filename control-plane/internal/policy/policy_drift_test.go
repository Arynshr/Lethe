package policy

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestCheckApproval_DriftIsRollbackSafeAndSeparatesDuties(t *testing.T) {
	system, admin, v := uuid.New(), uuid.New(), uuid.New()
	seq := 3
	in := ApprovalInput{Status: StPendingApproval, Type: "drift", Requester: system, Approver: admin,
		CurrentVersion: &v, BaseVersion: &v, TargetSeq: &seq, HeadSeq: &seq}
	if err := CheckApproval(in); err != nil {
		t.Fatalf("safe drift rollback must be approvable: %v", err)
	}
	stale := 2
	in.TargetSeq = &stale
	if CheckApproval(in) == nil {
		t.Fatal("a rollback target with a stale forget sequence must be denied")
	}
	in.TargetSeq = nil
	if CheckApproval(in) == nil {
		t.Fatal("missing target sequence must fail closed")
	}
	in.TargetSeq = &seq
	in.Approver = system
	if err := CheckApproval(in); !errors.Is(err, ErrSelfApproval) {
		t.Fatalf("system requester must never approve: %v", err)
	}
	moved := uuid.New()
	in.Approver, in.CurrentVersion = admin, &moved
	if err := CheckApproval(in); !errors.Is(err, ErrBaseMoved) {
		t.Fatalf("moved base: %v", err)
	}
}
