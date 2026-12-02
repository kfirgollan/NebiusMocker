package dal_test

import (
	"testing"

	aipb "github.com/nebius/gosdk/proto/nebius/ai/v1"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/ai/dal"
)

func TestPurgeParentsRemovesOnlyThePurgedProjectsEndpoints(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	repo := dal.NewEndpointRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		for _, s := range []aipb.EndpointStatus_State{aipb.EndpointStatus_RUNNING, aipb.EndpointStatus_DELETING} {
			if err := repo.Create(ctx, &aipb.Endpoint{
				Metadata: &commonpb.ResourceMetadata{Id: "aiendpoint-" + p + s.String(), ParentId: p, Name: "e-" + s.String()},
				Status:   &aipb.EndpointStatus{State: s},
			}); err != nil {
				t.Fatal(err)
			}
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
		if len(kept) != 2 {
			t.Errorf("project-b has %d records, want 2", len(kept))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
