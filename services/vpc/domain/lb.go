package domain

import (
	"context"
	"fmt"
	"net/netip"

	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// LBService gives load balancers (mk8s LoadBalancer Services) their VPC
// address: one allocation whose status.assignment.load_balancer names the
// load balancer. It shares core.mu with the NIC service, so IPAM decisions
// stay atomic.
type LBService struct{ c *core }

// LoadBalancers returns the load balancer address service.
func (s *Service) LoadBalancers() *LBService { return &LBService{c: s.c} }

// LBBinding is the address a load balancer asks for. Violation fields name
// the mk8s Service annotations that carry the choice.
type LBBinding struct {
	LoadBalancerID string
	ProjectID      string
	SubnetID       string
	Name           string
	Internal       bool
	AllocationID   string
	PoolID         string
}

const (
	fieldLBAllocation = "nebius.com/load-balancer-allocation-id"
	fieldLBPool       = "nebius.com/load-balancer-pool-id"
)

// BindLoadBalancer assigns the load balancer an address and returns it. A
// load balancer that already has an address of the asked visibility (and,
// when given, the asked allocation) keeps it; otherwise the old one is
// released first. On any error nothing changes.
func (l *LBService) BindLoadBalancer(ctx context.Context, b LBBinding) (peer.LoadBalancerAddress, error) {
	l.c.mu.Lock()
	defer l.c.mu.Unlock()
	vis := vpcpb.IpVisibility_PUBLIC
	if b.Internal {
		vis = vpcpb.IpVisibility_PRIVATE
	}
	current, err := l.assigned(ctx, b.LoadBalancerID)
	if err != nil {
		return peer.LoadBalancerAddress{}, err
	}
	for _, a := range current {
		req, err := requestOf(a.GetSpec())
		if err == nil && req.vis == vis && (b.AllocationID == "" || b.AllocationID == a.GetMetadata().GetId()) {
			return lbAddress(a)
		}
	}
	sn, err := refIn(ctx, l.c, l.c.r.Subnets, "subnet_id", b.SubnetID, b.ProjectID)
	if err != nil {
		return peer.LoadBalancerAddress{}, err
	}
	if st := sn.GetStatus().GetState(); st != vpcpb.SubnetStatus_READY {
		return peer.LoadBalancerAddress{}, errs.BadState(b.SubnetID, fmt.Sprintf("subnet is %s, not READY", st))
	}
	var a *vpcpb.Allocation
	if b.AllocationID != "" {
		a, err = l.existing(ctx, b, sn, vis)
	} else {
		a, err = l.ephemeral(ctx, b, sn, vis)
	}
	if err != nil {
		return peer.LoadBalancerAddress{}, err
	}
	nics := &NICService{c: l.c}
	for _, old := range current {
		if err := nics.release(ctx, old); err != nil {
			return peer.LoadBalancerAddress{}, err
		}
	}
	if b.AllocationID != "" {
		if err := nics.touch(ctx, a); err != nil {
			return peer.LoadBalancerAddress{}, err
		}
		return lbAddress(a)
	}
	claim := peer.QuotaClaim{ContainerID: b.ProjectID, Amounts: allocationAmounts(a)}
	if err := l.c.gate.Admit(ctx, claim, func(ctx context.Context) error { return l.c.r.Allocations.Create(ctx, a) }); err != nil {
		return peer.LoadBalancerAddress{}, err
	}
	return lbAddress(a)
}

// ReleaseLoadBalancer frees the load balancer's address: an ephemeral
// allocation is deleted, one the user created is unassigned.
func (l *LBService) ReleaseLoadBalancer(ctx context.Context, loadBalancerID string) error {
	l.c.mu.Lock()
	defer l.c.mu.Unlock()
	current, err := l.assigned(ctx, loadBalancerID)
	if err != nil {
		return err
	}
	nics := &NICService{c: l.c}
	for _, a := range current {
		if err := nics.release(ctx, a); err != nil {
			return err
		}
	}
	return nil
}

func (l *LBService) assigned(ctx context.Context, id string) ([]*vpcpb.Allocation, error) {
	return l.c.r.Allocations.All(ctx, func(a *vpcpb.Allocation) bool {
		return a.GetStatus().GetAssignment().GetLoadBalancer().GetId() == id
	})
}

func lbAssignment(id string) *vpcpb.Assignment {
	return &vpcpb.Assignment{Type: &vpcpb.Assignment_LoadBalancer{LoadBalancer: &vpcpb.LoadBalancerAssignment{Id: id}}}
}

// existing validates and assigns (in memory) an allocation the user named:
// it must be in the project, unassigned, of the load balancer's visibility,
// and in (or associated with) the subnet.
func (l *LBService) existing(ctx context.Context, b LBBinding, sn *vpcpb.Subnet, vis vpcpb.IpVisibility) (*vpcpb.Allocation, error) {
	a, err := refIn(ctx, l.c, l.c.r.Allocations, fieldLBAllocation, b.AllocationID, b.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := sameParent(fieldLBAllocation, b.ProjectID, a); err != nil {
		return nil, err
	}
	if a.GetStatus().GetAssignment() != nil {
		return nil, errs.BadState(b.AllocationID, fmt.Sprintf("allocation %s is assigned to %s", b.AllocationID, assignedTo(a)))
	}
	req, err := requestOf(a.GetSpec())
	if err != nil || req.vis != vis {
		return nil, errs.BadRequest(errs.Violation{Field: fieldLBAllocation, Message: fmt.Sprintf(
			"allocation %s is not %s: its type must match the load balancer type", b.AllocationID, vis)})
	}
	if st := a.GetStatus().GetState(); st != vpcpb.AllocationStatus_ALLOCATED {
		return nil, errs.BadState(b.AllocationID, fmt.Sprintf("allocation %s is %s, not ALLOCATED", b.AllocationID, st))
	}
	if sid := a.GetStatus().GetDetails().GetSubnetId(); sid != "" && sid != b.SubnetID {
		return nil, errs.BadRequest(errs.Violation{Field: fieldLBAllocation, Message: fmt.Sprintf(
			"allocation %s belongs to subnet %s, not the cluster's control-plane subnet %s", b.AllocationID, sid, b.SubnetID)})
	}
	if a.GetStatus().GetDetails().GetSubnetId() == "" {
		nics := &NICService{c: l.c}
		space, err := nics.subnetAddressSpace(ctx, &nicPlan{b: NICBinding{ProjectID: b.ProjectID, SubnetID: b.SubnetID}, subnet: sn}, vis)
		if err != nil {
			return nil, err
		}
		pre, err := netip.ParsePrefix(a.GetStatus().GetDetails().GetAllocatedCidr())
		if err != nil || !contained(pre, space) {
			return nil, errs.BadRequest(errs.Violation{Field: fieldLBAllocation, Message: fmt.Sprintf(
				"allocation %s is outside the address space of subnet %s", b.AllocationID, b.SubnetID)})
		}
	}
	a.Status.State = vpcpb.AllocationStatus_ASSIGNED
	a.Status.Assignment = lbAssignment(b.LoadBalancerID)
	if a.GetStatus().GetDetails() == nil {
		a.Status.Details = &vpcpb.AllocationDetails{}
	}
	a.Status.Details.SubnetId = b.SubnetID
	return a, nil
}

// ephemeral places a new allocation owned by the load balancer: private
// from the subnet, public from PoolID, the subnet's public space or the
// project's default public pool.
func (l *LBService) ephemeral(ctx context.Context, b LBBinding, sn *vpcpb.Subnet, vis vpcpb.IpVisibility) (*vpcpb.Allocation, error) {
	var spec *vpcpb.AllocationSpec
	field := "spec.ipv4_private"
	switch {
	case vis == vpcpb.IpVisibility_PRIVATE:
		if b.PoolID != "" {
			return nil, errs.BadRequest(errs.Violation{Field: fieldLBPool, Message: "a pool applies to public load balancers only"})
		}
		spec = &vpcpb.AllocationSpec{IpSpec: &vpcpb.AllocationSpec_Ipv4Private{Ipv4Private: &vpcpb.IPv4PrivateAllocationSpec{
			Pool: &vpcpb.IPv4PrivateAllocationSpec_SubnetId{SubnetId: b.SubnetID},
		}}}
	case b.PoolID != "":
		field = fieldLBPool
		pool, err := refIn(ctx, l.c, l.c.r.Pools, fieldLBPool, b.PoolID, b.ProjectID)
		if err != nil {
			return nil, err
		}
		if pool.GetSpec().GetVisibility() != vpcpb.IpVisibility_PUBLIC {
			return nil, errs.BadRequest(errs.Violation{Field: fieldLBPool, Message: fmt.Sprintf("pool %s is not PUBLIC", b.PoolID)})
		}
		spec = &vpcpb.AllocationSpec{IpSpec: &vpcpb.AllocationSpec_Ipv4Public{Ipv4Public: &vpcpb.IPv4PublicAllocationSpec{
			Pool: &vpcpb.IPv4PublicAllocationSpec_PoolId{PoolId: b.PoolID},
		}}}
	default:
		field = "spec.ipv4_public"
		nics := &NICService{c: l.c}
		var err error
		if spec, err = nics.publicSpec(ctx, &nicPlan{b: NICBinding{ProjectID: b.ProjectID, SubnetID: b.SubnetID}, subnet: sn}); err != nil {
			return nil, err
		}
	}
	id, err := l.c.ids.New(KindAllocation)
	if err != nil {
		return nil, fmt.Errorf("new allocation id: %w", err)
	}
	a := &vpcpb.Allocation{Metadata: l.c.metadata(id, b.ProjectID, b.Name, nil), Spec: spec}
	req, err := requestOf(spec)
	if err != nil {
		return nil, err
	}
	details, err := l.c.allocations.place(ctx, a, req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	details.SubnetId = b.SubnetID
	a.Status = &vpcpb.AllocationStatus{State: vpcpb.AllocationStatus_ASSIGNED, Details: details, Static: false, Assignment: lbAssignment(b.LoadBalancerID)}
	return a, nil
}

func lbAddress(a *vpcpb.Allocation) (peer.LoadBalancerAddress, error) {
	cidr := a.GetStatus().GetDetails().GetAllocatedCidr()
	pre, err := netip.ParsePrefix(cidr)
	if err != nil {
		return peer.LoadBalancerAddress{}, errs.Internal(fmt.Sprintf("allocation %s has malformed allocated_cidr %q", a.GetMetadata().GetId(), cidr))
	}
	return peer.LoadBalancerAddress{Address: pre.Addr().String(), AllocationID: a.GetMetadata().GetId()}, nil
}
