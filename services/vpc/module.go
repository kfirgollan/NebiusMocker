// Package vpc is the NebiusMocker module for Nebius VPC (nebius.vpc.v1, plus
// nebius.vpc.v1alpha1 as a second view of the same resources).
//
// Implemented: pools, networks (with the seeded default network), subnets,
// allocations, route tables and routes, security groups and rules. IPAM is
// real (lowest-free placement, overlap and reference checks); security rules
// and routes are stored and validated, not enforced. See docs/services/vpc.md.
package vpc

import (
	"context"
	"fmt"

	"google.golang.org/grpc"

	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"
	vpcv1alpha1pb "github.com/nebius/gosdk/proto/nebius/vpc/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/vpc/api"
	"github.com/kfirgollan/NebiusMocker/services/vpc/dal"
	"github.com/kfirgollan/NebiusMocker/services/vpc/domain"
)

// Module is the VPC service module.
type Module struct {
	svc *domain.Service // set by Register
	st  store.Store     // set by Register
}

var (
	_ mocker.Module            = (*Module)(nil)
	_ mocker.TenantProvisioner = (*Module)(nil)
	_ mocker.TenantPurger      = (*Module)(nil)
)

// New returns the VPC module.
func New() *Module { return &Module{} }

// Name implements mocker.Module.
func (*Module) Name() string { return "vpc" }

// ProvisionTenant seeds the default pools, network and subnet of every
// project in scope, as for the default project (a sandbox's projects).
func (m *Module) ProvisionTenant(ctx context.Context, scope mocker.TenantScope) error {
	for _, p := range scope.ProjectIDs {
		if err := m.svc.Networks().SeedDefault(ctx, p); err != nil {
			return fmt.Errorf("vpc: seed default network of %s: %w", p, err)
		}
	}
	return nil
}

// PurgeTenant implements mocker.TenantPurger: it removes every VPC resource of
// the tenant's projects, including the seeded defaults and the public pool
// that the API refuses to delete.
func (m *Module) PurgeTenant(ctx context.Context, scope mocker.TenantScope) error {
	if m.st == nil {
		return nil
	}
	return dal.PurgeParents(ctx, m.st, scope.ProjectIDs)
}

// Register seeds the default network, registers resource kinds and
// authorization rules, and registers the VPC gRPC services.
func (m *Module) Register(ctx context.Context, reg grpc.ServiceRegistrar, deps mocker.Deps) error {
	repos := dal.NewRepos(deps.Store)
	svc, err := domain.New(domain.Deps{
		Repos: repos, Ops: deps.Ops, IDs: deps.IDs, Clock: deps.Clock, Hierarchy: deps.Authz,
		Quota: peer.QuotaGateFor(deps.Peers),
		Config: domain.Config{
			ProjectID:          deps.Config.ProjectID,
			DefaultPrivateCIDR: deps.Config.VPC.DefaultPrivateCIDR,
			PublicCIDR:         deps.Config.VPC.PublicCIDR,
		},
	})
	if err != nil {
		return fmt.Errorf("vpc: %w", err)
	}
	// Kinds first: seeding resolves references through the authz hierarchy.
	registerKinds(deps, repos)
	if err := svc.Networks().SeedDefault(ctx, deps.Config.ProjectID); err != nil {
		return fmt.Errorf("vpc: seed default network: %w", err)
	}
	m.svc = svc
	m.st = deps.Store
	if err := peer.Provide[peer.QuotaUsageSource](deps.Peers, peer.QuotaUsageKey("vpc"), svc); err != nil {
		return fmt.Errorf("vpc: %w", err)
	}
	api.RegisterAuthzRules(deps.Rules)
	if err := peer.Provide[peer.NetworkInterfaces](deps.Peers, peer.NetworkInterfacesKey, nicPeer{svc: svc.NICs()}); err != nil {
		return fmt.Errorf("vpc: %w", err)
	}
	if err := peer.Provide[peer.LoadBalancerAddresses](deps.Peers, peer.LoadBalancerAddressesKey, lbPeer{svc: svc.LoadBalancers()}); err != nil {
		return fmt.Errorf("vpc: %w", err)
	}
	if err := peer.Provide[peer.Networks](deps.Peers, peer.NetworksKey, networksPeer{b: svc.NetworkBindings()}); err != nil {
		return fmt.Errorf("vpc: %w", err)
	}
	if err := peer.Provide[peer.DefaultSubnets](deps.Peers, peer.DefaultSubnetsKey, defaultSubnetsPeer{n: svc.Networks(), nics: nicPeer{svc: svc.NICs()}}); err != nil {
		return fmt.Errorf("vpc: %w", err)
	}

	vpcpb.RegisterPoolServiceServer(reg, api.NewPoolHandler(svc.Pools()))
	vpcpb.RegisterNetworkServiceServer(reg, api.NewNetworkHandler(svc.Networks()))
	vpcpb.RegisterSubnetServiceServer(reg, api.NewSubnetHandler(svc.Subnets()))
	vpcpb.RegisterAllocationServiceServer(reg, api.NewAllocationHandler(svc.Allocations()))
	vpcpb.RegisterRouteTableServiceServer(reg, api.NewRouteTableHandler(svc.RouteTables()))
	vpcpb.RegisterRouteServiceServer(reg, api.NewRouteHandler(svc.Routes()))
	vpcpb.RegisterSecurityGroupServiceServer(reg, api.NewSecurityGroupHandler(svc.SecurityGroups()))
	vpcpb.RegisterSecurityRuleServiceServer(reg, api.NewSecurityRuleHandler(svc.SecurityRules()))
	vpcv1alpha1pb.RegisterPoolServiceServer(reg, api.NewAlphaPoolHandler(svc.Pools()))
	vpcv1alpha1pb.RegisterNetworkServiceServer(reg, api.NewAlphaNetworkHandler(svc.Networks()))
	vpcv1alpha1pb.RegisterSubnetServiceServer(reg, api.NewAlphaSubnetHandler(svc.Subnets()))
	vpcv1alpha1pb.RegisterAllocationServiceServer(reg, api.NewAlphaAllocationHandler(svc.Allocations()))
	vpcv1alpha1pb.RegisterScopeServiceServer(reg, api.NewAlphaScopeHandler(svc.Scopes()))
	return nil
}

// registerKinds tells the authorization engine how VPC resources nest.
func registerKinds(deps mocker.Deps, r domain.Repos) {
	e := deps.Authz
	e.RegisterKind(domain.KindPool, parentOf(r.Pools))
	e.RegisterKind(domain.KindNetwork, parentOf(r.Networks))
	e.RegisterKind(domain.KindSubnet, parentOf(r.Subnets))
	e.RegisterKind(domain.KindAllocation, parentOf(r.Allocations))
	e.RegisterKind(domain.KindRouteTable, parentOf(r.RouteTables))
	e.RegisterKind(domain.KindRoute, parentOf(r.Routes))
	e.RegisterKind(domain.KindSecurityGroup, parentOf(r.SecurityGroups))
	e.RegisterKind(domain.KindSecurityRule, parentOf(r.SecurityRules))
	e.RegisterKind(domain.KindScope, parentOf(r.Scopes))
}

func parentOf[T domain.Resource](repo domain.Repository[T]) func(context.Context, string) (string, error) {
	return func(ctx context.Context, id string) (string, error) {
		res, err := repo.Get(ctx, id)
		if err != nil {
			return "", err
		}
		return res.GetMetadata().GetParentId(), nil
	}
}
