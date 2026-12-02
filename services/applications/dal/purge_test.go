package dal_test

import (
	"testing"

	applicationsv1alpha1pb "github.com/nebius/gosdk/proto/nebius/applications/v1alpha1"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/applications/dal"
)

func TestPurgeParentsRemovesOnlyThePurgedProjectsReleases(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	repo := dal.NewReleaseRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		if err := repo.Create(ctx, &applicationsv1alpha1pb.K8SRelease{
			Metadata: &commonpb.ResourceMetadata{Id: "applicationrelease-" + p, ParentId: p, Name: "r"},
		}); err != nil {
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
}
