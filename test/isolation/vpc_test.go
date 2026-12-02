//go:build e2e

package isolation

import (
	"context"
	"testing"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"
	vpcsvc "github.com/nebius/gosdk/services/nebius/vpc/v1"
)

const (
	seedPrivatePool = "default-network-pool"
)

// waitID waits for a started operation and returns the resource ID.
func waitID(ctx context.Context) func(operations.Operation, error) (string, error) {
	return func(op operations.Operation, err error) (string, error) {
		if err != nil {
			return "", err
		}
		op, err = op.Wait(ctx)
		if err != nil {
			return "", err
		}
		return op.ResourceID(), nil
	}
}

func seededPool(ctx context.Context, sdk *gosdk.SDK, project string) (string, error) {
	p, err := vpcsvc.NewPoolService(sdk).GetByName(ctx, &vpcpb.GetPoolByNameRequest{ParentId: project, Name: seedPrivatePool})
	return p.GetMetadata().GetId(), err
}

func newNetwork(ctx context.Context, sdk *gosdk.SDK, project, name string) (string, error) {
	return waitID(ctx)(vpcsvc.NewNetworkService(sdk).Create(ctx, &vpcpb.CreateNetworkRequest{
		Metadata: md(project, name), Spec: &vpcpb.NetworkSpec{},
	}))
}

func poolSpec(source string) *vpcpb.PoolSpec {
	return &vpcpb.PoolSpec{
		SourcePoolId: source, Version: vpcpb.IpVersion_IPV4, Visibility: vpcpb.IpVisibility_PRIVATE,
		Cidrs: []*vpcpb.PoolCidr{{Cidr: "/24"}},
	}
}

func allocSpec(poolID string) *vpcpb.AllocationSpec {
	return &vpcpb.AllocationSpec{IpSpec: &vpcpb.AllocationSpec_Ipv4Private{Ipv4Private: &vpcpb.IPv4PrivateAllocationSpec{
		Pool: &vpcpb.IPv4PrivateAllocationSpec_PoolId{PoolId: poolID},
	}}}
}

var networkKind = kind{
	name: "vpc-network",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return vpcsvc.NewNetworkService(sdk).Create(ctx, &vpcpb.CreateNetworkRequest{Metadata: md(parent, name), Spec: &vpcpb.NetworkSpec{}})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := vpcsvc.NewNetworkService(sdk).Get(ctx, &vpcpb.GetNetworkRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := vpcsvc.NewNetworkService(sdk).GetByName(ctx, &vpcpb.GetNetworkByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := vpcsvc.NewNetworkService(sdk).List(ctx, &vpcpb.ListNetworksRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(vpcsvc.NewNetworkService(as.SDK).Update(ctx, &vpcpb.UpdateNetworkRequest{
			Metadata: mdID(parent, id, name), Spec: &vpcpb.NetworkSpec{},
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(vpcsvc.NewNetworkService(sdk).Delete(ctx, &vpcpb.DeleteNetworkRequest{Id: id}))
	},
}

var subnetKind = kind{
	name: "vpc-subnet",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		net, err := newNetwork(ctx, sdk, parent, name+"-net")
		if err != nil {
			return nil, err
		}
		return vpcsvc.NewSubnetService(sdk).Create(ctx, &vpcpb.CreateSubnetRequest{Metadata: md(parent, name), Spec: &vpcpb.SubnetSpec{NetworkId: net}})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := vpcsvc.NewSubnetService(sdk).Get(ctx, &vpcpb.GetSubnetRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := vpcsvc.NewSubnetService(sdk).GetByName(ctx, &vpcpb.GetSubnetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := vpcsvc.NewSubnetService(sdk).List(ctx, &vpcpb.ListSubnetsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		net, err := newNetwork(ctx, as.SDK, as.ProjectID, "upd-net-"+name)
		if err != nil {
			return err
		}
		return started(vpcsvc.NewSubnetService(as.SDK).Update(ctx, &vpcpb.UpdateSubnetRequest{
			Metadata: mdID(parent, id, name), Spec: &vpcpb.SubnetSpec{NetworkId: net},
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(vpcsvc.NewSubnetService(sdk).Delete(ctx, &vpcpb.DeleteSubnetRequest{Id: id}))
	},
}

var poolKind = kind{
	name: "vpc-pool",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		src, err := seededPool(ctx, sdk, parent)
		if err != nil {
			return nil, err
		}
		return vpcsvc.NewPoolService(sdk).Create(ctx, &vpcpb.CreatePoolRequest{Metadata: md(parent, name), Spec: poolSpec(src)})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := vpcsvc.NewPoolService(sdk).Get(ctx, &vpcpb.GetPoolRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := vpcsvc.NewPoolService(sdk).GetByName(ctx, &vpcpb.GetPoolByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := vpcsvc.NewPoolService(sdk).List(ctx, &vpcpb.ListPoolsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		src, err := seededPool(ctx, as.SDK, as.ProjectID)
		if err != nil {
			return err
		}
		return started(vpcsvc.NewPoolService(as.SDK).Update(ctx, &vpcpb.UpdatePoolRequest{Metadata: mdID(parent, id, name), Spec: poolSpec(src)}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(vpcsvc.NewPoolService(sdk).Delete(ctx, &vpcpb.DeletePoolRequest{Id: id}))
	},
}

var securityGroupKind = kind{
	name: "vpc-securitygroup",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		net, err := newNetwork(ctx, sdk, parent, name+"-net")
		if err != nil {
			return nil, err
		}
		return vpcsvc.NewSecurityGroupService(sdk).Create(ctx, &vpcpb.CreateSecurityGroupRequest{
			Metadata: md(parent, name), Spec: &vpcpb.SecurityGroupSpec{NetworkId: net},
		})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := vpcsvc.NewSecurityGroupService(sdk).Get(ctx, &vpcpb.GetSecurityGroupRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := vpcsvc.NewSecurityGroupService(sdk).GetByName(ctx, &vpcpb.GetSecurityGroupByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := vpcsvc.NewSecurityGroupService(sdk).List(ctx, &vpcpb.ListSecurityGroupsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		net, err := newNetwork(ctx, as.SDK, as.ProjectID, "upd-net-"+name)
		if err != nil {
			return err
		}
		return started(vpcsvc.NewSecurityGroupService(as.SDK).Update(ctx, &vpcpb.UpdateSecurityGroupRequest{
			Metadata: mdID(parent, id, name), Spec: &vpcpb.SecurityGroupSpec{NetworkId: net},
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(vpcsvc.NewSecurityGroupService(sdk).Delete(ctx, &vpcpb.DeleteSecurityGroupRequest{Id: id}))
	},
}

var allocationKind = kind{
	name: "vpc-allocation",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		pool, err := seededPool(ctx, sdk, parent)
		if err != nil {
			return nil, err
		}
		return vpcsvc.NewAllocationService(sdk).Create(ctx, &vpcpb.CreateAllocationRequest{Metadata: md(parent, name), Spec: allocSpec(pool)})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := vpcsvc.NewAllocationService(sdk).Get(ctx, &vpcpb.GetAllocationRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := vpcsvc.NewAllocationService(sdk).GetByName(ctx, &vpcpb.GetAllocationByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := vpcsvc.NewAllocationService(sdk).List(ctx, &vpcpb.ListAllocationsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		pool, err := seededPool(ctx, as.SDK, as.ProjectID)
		if err != nil {
			return err
		}
		return started(vpcsvc.NewAllocationService(as.SDK).Update(ctx, &vpcpb.UpdateAllocationRequest{
			Metadata: mdID(parent, id, name), Spec: allocSpec(pool),
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(vpcsvc.NewAllocationService(sdk).Delete(ctx, &vpcpb.DeleteAllocationRequest{Id: id}))
	},
}

func TestVPCResources(t *testing.T) {
	t.Parallel()
	runKinds(t, networkKind, subnetKind, poolKind, securityGroupKind, allocationKind)
}
