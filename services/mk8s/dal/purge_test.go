package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/dal"
)

func TestDeleteInProjectsRemovesOnlyThePurgedProjects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	clusters, groups, binds := dal.NewClusterRepo(st), dal.NewNodeGroupRepo(st), dal.NewNetworkBindingRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		cid := "mk8scluster-" + p
		if err := clusters.Create(ctx, &mk8spb.Cluster{Metadata: &commonpb.ResourceMetadata{Id: cid, ParentId: p, Name: "c"}}); err != nil {
			t.Fatal(err)
		}
		if err := groups.Create(ctx, &mk8spb.NodeGroup{Metadata: &commonpb.ResourceMetadata{Id: "mk8snodegroup-" + p, ParentId: cid, Name: "g"}}); err != nil {
			t.Fatal(err)
		}
		if err := binds.Set(ctx, cid, "vpcnetwork-1"); err != nil {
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
		if kept, err := store.Subtree(tx, "project-b"); err != nil || len(kept) != 3 {
			t.Errorf("project-b has %d records, want 3 (err %v)", len(kept), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
