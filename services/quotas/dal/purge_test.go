package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	quotaspb "github.com/nebius/gosdk/proto/nebius/quotas/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/quotas/dal"
	"github.com/kfirgollan/NebiusMocker/services/quotas/domain"
)

func TestPurgeParentsRemovesTenantAndProjectAllowances(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	repo := dal.NewRepo(st)
	for _, p := range []string{"tenant-a", "project-a", "tenant-b", "project-b"} {
		if err := repo.Ensure(ctx, []domain.Allowance{{Region: "eu-north1", Msg: &quotaspb.QuotaAllowance{
			Metadata: &commonpb.ResourceMetadata{Id: "quotaallowance-" + p, ParentId: p, Name: "q"},
			Spec:     &quotaspb.QuotaAllowanceSpec{Region: "eu-north1"},
		}}}); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 { // a retried purge succeeds
		if err := dal.PurgeParents(ctx, st, []string{"tenant-a", "project-a"}); err != nil {
			t.Fatalf("PurgeParents: %v", err)
		}
	}

	err := st.View(ctx, func(tx store.Tx) error {
		for _, p := range []string{"tenant-a", "project-a"} {
			left, err := store.Subtree(tx, p)
			if err != nil {
				return err
			}
			if len(left) != 0 {
				t.Errorf("%s leftovers: %v", p, left)
			}
		}
		for _, p := range []string{"tenant-b", "project-b"} {
			kept, err := store.Subtree(tx, p)
			if err != nil {
				return err
			}
			if len(kept) != 1 {
				t.Errorf("%s has %d records, want 1: %v", p, len(kept), kept)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
