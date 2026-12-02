package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	mlflowpb "github.com/nebius/gosdk/proto/nebius/msp/mlflow/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/mspmlflow/dal"
	"github.com/kfirgollan/NebiusMocker/services/mspmlflow/domain"
)

func TestDeleteInProjectsRemovesOnlyThePurgedProjects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	clusters, internals := dal.NewClusterRepo(st), dal.NewInternalsRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		cid := "mlflowcluster-" + p
		if err := clusters.Create(ctx, &mlflowpb.Cluster{Metadata: &commonpb.ResourceMetadata{Id: cid, ParentId: p, Name: "c"}}); err != nil {
			t.Fatal(err)
		}
		if err := internals.Put(ctx, cid, domain.Internals{NetworkID: "vpcnetwork-1", AccessKeyID: "accesskey-1"}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := clusters.DeleteInProjects(ctx, []string{"project-a"}); err != nil {
			t.Fatalf("DeleteInProjects: %v", err)
		}
	}
	err := st.View(ctx, func(tx store.Tx) error {
		if left, err := store.Subtree(tx, "project-a"); err != nil || len(left) != 0 {
			t.Errorf("project-a leftovers %v (err %v)", left, err)
		}
		if kept, err := store.Subtree(tx, "project-b"); err != nil || len(kept) != 2 {
			t.Errorf("project-b has %d records, want 2 (err %v)", len(kept), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
