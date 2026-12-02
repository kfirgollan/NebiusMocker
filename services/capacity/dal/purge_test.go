package dal_test

import (
	"testing"

	capacitypb "github.com/nebius/gosdk/proto/nebius/capacity/v1"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/capacity/dal"
	"github.com/kfirgollan/NebiusMocker/services/capacity/domain"
)

func TestPurgeParentsRemovesAllowancesAndUsageOfThePurgedProjects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	allowances := dal.NewAllowanceRepo(st)
	usage := dal.NewUsageRepo(st)
	const group = "capacityblockgroup-g"
	for _, p := range []string{"project-a", "project-b"} {
		if err := allowances.Create(ctx, &capacitypb.CapacityAllowance{
			Metadata: &commonpb.ResourceMetadata{Id: "capacityallowance-" + p, ParentId: p, Name: "a"},
			Spec:     &capacitypb.CapacityAllowanceSpec{CapacityBlockGroupId: group},
		}); err != nil {
			t.Fatal(err)
		}
		// Usage is keyed by block group, not by project.
		if err := usage.Put(ctx, domain.Usage{ConsumerID: "computeinstance-" + p, ProjectID: p, BlockGroupID: group, Quantity: 1}); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 { // a retried purge succeeds
		if err := dal.PurgeParents(ctx, st, []string{"project-a"}); err != nil {
			t.Fatalf("PurgeParents: %v", err)
		}
	}

	err := st.View(ctx, func(tx store.Tx) error {
		left, err := store.Subtree(tx, "project-a")
		if err != nil {
			return err
		}
		if len(left) != 0 {
			t.Errorf("project-a leftovers: %v", left)
		}
		kept, err := store.Subtree(tx, "project-b")
		if err != nil {
			return err
		}
		if len(kept) != 1 {
			t.Errorf("project-b has %d records, want 1: %v", len(kept), kept)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := usage.ByBlockGroup(ctx, group)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ProjectID != "project-b" {
		t.Errorf("usage after purge = %+v, want only project-b's", got)
	}
}
