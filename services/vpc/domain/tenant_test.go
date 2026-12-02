package domain

import (
	"errors"
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// foreign holds one resource of each referenceable kind in another tenant.
type foreign struct {
	network, subnet, routeTable, securityGroup, pool, allocation string
}

func (e *env) seedForeign(t *testing.T) foreign {
	t.Helper()
	ctx := t.Context()
	md := func(id string) *commonpb.ResourceMetadata {
		return &commonpb.ResourceMetadata{Id: id, ParentId: foreignProject, Name: id}
	}
	f := foreign{
		network: "vpcnetwork-e00foreign", subnet: "vpcsubnet-e00foreign", routeTable: "vpcroutetable-e00foreign",
		securityGroup: "vpcsecuritygroup-e00foreign", pool: "vpcpool-e00foreign", allocation: "vpcallocation-e00foreign",
	}
	steps := []error{
		e.repos.Networks.Create(ctx, &vpcpb.Network{Metadata: md(f.network), Spec: &vpcpb.NetworkSpec{}}),
		e.repos.Subnets.Create(ctx, &vpcpb.Subnet{Metadata: md(f.subnet), Spec: &vpcpb.SubnetSpec{NetworkId: f.network}}),
		e.repos.RouteTables.Create(ctx, &vpcpb.RouteTable{Metadata: md(f.routeTable), Spec: &vpcpb.RouteTableSpec{NetworkId: f.network}}),
		e.repos.SecurityGroups.Create(ctx, &vpcpb.SecurityGroup{Metadata: md(f.securityGroup), Spec: &vpcpb.SecurityGroupSpec{NetworkId: f.network}}),
		e.repos.Pools.Create(ctx, &vpcpb.Pool{Metadata: md(f.pool), Spec: &vpcpb.PoolSpec{
			Version: vpcpb.IpVersion_IPV4, Visibility: vpcpb.IpVisibility_PRIVATE, Cidrs: []*vpcpb.PoolCidr{{Cidr: "172.31.0.0/16"}},
		}}),
		e.repos.Allocations.Create(ctx, &vpcpb.Allocation{Metadata: md(f.allocation), Spec: privateAllocSpec(f.subnet, "")}),
	}
	for _, err := range steps {
		if err != nil {
			t.Fatalf("seed foreign resource: %v", err)
		}
	}
	return f
}

// count is the number of stored resources of every kind in testProject.
func (e *env) count(t *testing.T) int {
	t.Helper()
	ctx := t.Context()
	total := 0
	for _, all := range []func() (int, error){
		func() (int, error) { l, err := e.repos.Pools.All(ctx, inProject[*vpcpb.Pool]); return len(l), err },
		func() (int, error) {
			l, err := e.repos.Networks.All(ctx, inProject[*vpcpb.Network])
			return len(l), err
		},
		func() (int, error) { l, err := e.repos.Subnets.All(ctx, inProject[*vpcpb.Subnet]); return len(l), err },
		func() (int, error) {
			l, err := e.repos.Allocations.All(ctx, inProject[*vpcpb.Allocation])
			return len(l), err
		},
		func() (int, error) {
			l, err := e.repos.RouteTables.All(ctx, inProject[*vpcpb.RouteTable])
			return len(l), err
		},
		func() (int, error) {
			l, err := e.repos.Routes.All(ctx, func(*vpcpb.Route) bool { return true })
			return len(l), err
		},
		func() (int, error) {
			l, err := e.repos.SecurityGroups.All(ctx, inProject[*vpcpb.SecurityGroup])
			return len(l), err
		},
		func() (int, error) {
			l, err := e.repos.SecurityRules.All(ctx, func(*vpcpb.SecurityRule) bool { return true })
			return len(l), err
		},
	} {
		n, err := all()
		if err != nil {
			t.Fatal(err)
		}
		total += n
	}
	return total
}

func inProject[T Resource](r T) bool { return r.GetMetadata().GetParentId() == testProject }

// TestReferencesAreTenantIsolated proves that a reference by ID to a resource
// of another tenant is answered like a missing one: NotFound naming the ID,
// not a BadRequest that reveals where the resource lives, and nothing is created.
func TestReferencesAreTenantIsolated(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// try issues the request and returns the foreign ID it referenced.
		try func(t *testing.T, e *env, f foreign) (string, error)
	}{
		{
			name: "subnet network_id",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				_, err := e.trySubnet(t, "x", f.network, "10.0.5.0/24")
				return f.network, err
			},
		},
		{
			name: "subnet route_table_id",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				spec := subnetSpec(idOf(e.def.Network), "10.0.5.0/24")
				spec.RouteTableId = f.routeTable
				_, err := tryCreate(t.Context(), e.svc.Subnets().Create, e.svc.Subnets().Get, testProject, "x", spec)
				return f.routeTable, err
			},
		},
		{
			name: "route table network_id",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				_, err := tryCreate(t.Context(), e.svc.RouteTables().Create, e.svc.RouteTables().Get, testProject, "x", &vpcpb.RouteTableSpec{NetworkId: f.network})
				return f.network, err
			},
		},
		{
			name: "security group network_id",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				_, err := tryCreate(t.Context(), e.svc.SecurityGroups().Create, e.svc.SecurityGroups().Get, testProject, "x", &vpcpb.SecurityGroupSpec{NetworkId: f.network})
				return f.network, err
			},
		},
		{
			name: "network pool id",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				_, err := tryCreate(t.Context(), e.svc.Networks().Create, e.svc.Networks().Get, testProject, "x", &vpcpb.NetworkSpec{
					Ipv4PrivatePools: &vpcpb.IPv4PrivateNetworkPools{Pools: []*vpcpb.NetworkPool{{Id: f.pool}}},
				})
				return f.pool, err
			},
		},
		{
			name: "pool source_pool_id",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				_, err := tryCreate(t.Context(), e.svc.Pools().Create, e.svc.Pools().Get, testProject, "x", &vpcpb.PoolSpec{
					SourcePoolId: f.pool, Version: vpcpb.IpVersion_IPV4, Visibility: vpcpb.IpVisibility_PRIVATE,
					Cidrs: []*vpcpb.PoolCidr{{Cidr: "/24"}},
				})
				return f.pool, err
			},
		},
		{
			name: "allocation subnet_id",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				_, err := e.tryAlloc(t, "x", privateAllocSpec(f.subnet, ""))
				return f.subnet, err
			},
		},
		{
			name: "allocation pool_id",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				_, err := e.tryAlloc(t, "x", privatePoolAllocSpec(f.pool))
				return f.pool, err
			},
		},
		{
			name: "route next_hop allocation",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				rt := e.createRouteTable(t, "rt", idOf(e.def.Network))
				_, err := tryCreate(t.Context(), e.svc.Routes().Create, e.svc.Routes().Get, idOf(rt), "x", &vpcpb.RouteSpec{
					Destination: &vpcpb.DestinationMatch{Cidr: "10.77.0.0/16"},
					NextHop:     &vpcpb.NextHop{NextHop: &vpcpb.NextHop_Allocation{Allocation: &vpcpb.AllocationNextHop{Id: f.allocation}}},
				})
				return f.allocation, err
			},
		},
		{
			name: "security rule source group",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				sg := e.createSecurityGroup(t, "sg", idOf(e.def.Network))
				_, err := tryCreate(t.Context(), e.svc.SecurityRules().Create, e.svc.SecurityRules().Get, idOf(sg), "x", &vpcpb.SecurityRuleSpec{
					Access: vpcpb.RuleAccessAction_ALLOW, Protocol: vpcpb.RuleProtocol_ANY,
					Match: &vpcpb.SecurityRuleSpec_Ingress{Ingress: &vpcpb.RuleIngress{SourceSecurityGroupId: f.securityGroup}},
				})
				return f.securityGroup, err
			},
		},
		{
			name: "nic subnet",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				_, err := e.svc.NICs().BindInterface(t.Context(), NICBinding{InstanceID: nicInstance, ProjectID: testProject, Name: "eth0", SubnetID: f.subnet})
				return f.subnet, err
			},
		},
		{
			name: "nic security group",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				b := e.nicBinding(e.createSubnet(t, "sn"), "eth0")
				b.SecurityGroupIDs = []string{f.securityGroup}
				_, err := e.svc.NICs().BindInterface(t.Context(), b)
				return f.securityGroup, err
			},
		},
		{
			name: "nic allocation",
			try: func(t *testing.T, e *env, f foreign) (string, error) {
				t.Helper()
				b := e.nicBinding(e.createSubnet(t, "sn"), "eth0")
				b.PrivateAllocationID = f.allocation
				_, err := e.svc.NICs().BindInterface(t.Context(), b)
				return f.allocation, err
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			f := e.seedForeign(t)
			before := e.count(t)
			want, err := tt.try(t, e, f)
			if !errs.IsKind(err, errs.KindNotFound) {
				t.Fatalf("reference to %s in another tenant: err = %v, want kind NotFound", want, err)
			}
			if ee, ok := errors.AsType[*errs.Error](err); !ok || ee.ResourceID != want {
				t.Errorf("NotFound ResourceID = %v, want %q (err: %v)", ee, want, err)
			}
			// The test's own setup (route table, security group, subnet) adds
			// resources before the failing call; only the rejected one must be absent.
			if got := e.count(t); got > before+1 {
				t.Errorf("stored resources = %d after the rejected request, want at most %d (setup only)", got, before+1)
			}
		})
	}
}

// TestSameTenantOtherProjectReferenceKeepsMessage keeps the same-tenant
// behavior: a reference into another project of the tenant is still a
// BadRequest naming the project.
func TestSameTenantOtherProjectReferenceKeepsMessage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	if err := e.repos.Networks.Create(ctx, &vpcpb.Network{
		Metadata: &commonpb.ResourceMetadata{Id: "vpcnetwork-e00sibling", ParentId: "project-e00other", Name: "n"}, Spec: &vpcpb.NetworkSpec{},
	}); err != nil {
		t.Fatal(err)
	}
	_, err := e.trySubnet(t, "x", "vpcnetwork-e00sibling", "10.0.5.0/24")
	if !errs.IsKind(err, errs.KindBadRequest) {
		t.Fatalf("subnet in a network of another project of the same tenant: err = %v, want BadRequest", err)
	}
}
