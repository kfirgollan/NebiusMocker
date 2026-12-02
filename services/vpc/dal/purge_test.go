package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"
	vpcv1alpha1pb "github.com/nebius/gosdk/proto/nebius/vpc/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/vpc/dal"
)

func md(id, parent string) *commonpb.ResourceMetadata {
	return &commonpb.ResourceMetadata{Id: id, ParentId: parent, Name: id}
}

func TestPurgeParentsRemovesOnlyThePurgedProjectsResources(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	r := dal.NewRepos(st)
	projects := []string{"project-a", "project-b"}
	for _, p := range projects {
		creates := []error{
			r.Scopes.Create(ctx, &vpcv1alpha1pb.Scope{Metadata: md("vpcscope-"+p, p)}),
			r.Networks.Create(ctx, &vpcpb.Network{Metadata: md("vpcnetwork-"+p, p)}),
			r.Subnets.Create(ctx, &vpcpb.Subnet{Metadata: md("vpcsubnet-"+p, p)}),
			r.Pools.Create(ctx, &vpcpb.Pool{Metadata: md("vpcpool-"+p, p)}),
			r.Allocations.Create(ctx, &vpcpb.Allocation{Metadata: md("vpcallocation-"+p, p)}),
			r.RouteTables.Create(ctx, &vpcpb.RouteTable{Metadata: md("vpcroutetable-"+p, p)}),
			r.Routes.Create(ctx, &vpcpb.Route{Metadata: md("vpcroute-"+p, p)}),
			r.SecurityGroups.Create(ctx, &vpcpb.SecurityGroup{Metadata: md("vpcsecuritygroup-"+p, p)}),
			r.SecurityRules.Create(ctx, &vpcpb.SecurityRule{Metadata: md("vpcsecurityrule-"+p, p)}),
			r.NetworkUsers.Add(ctx, "vpcnetwork-"+p, "user-1"),
		}
		for _, err := range creates {
			if err != nil {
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
		if len(kept) != 10 { // nine resources and the network binding
			t.Errorf("project-b has %d records, want 10: %v", len(kept), kept)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
