package domain

import (
	"testing"

	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

const testLB = "vpcloadbalancer-e00test"

func (e *env) bindLB(t *testing.T, b LBBinding) peer.LoadBalancerAddress {
	t.Helper()
	out, err := e.svc.LoadBalancers().BindLoadBalancer(t.Context(), b)
	if err != nil {
		t.Fatalf("BindLoadBalancer: %v", err)
	}
	return out
}

func wantLBAssigned(t *testing.T, a *vpcpb.Allocation, subnetID string) {
	t.Helper()
	if a.GetStatus().GetState() != vpcpb.AllocationStatus_ASSIGNED || a.GetStatus().GetAssignment().GetLoadBalancer().GetId() != testLB ||
		a.GetStatus().GetDetails().GetSubnetId() != subnetID {
		t.Errorf("allocation %s status = %v, want ASSIGNED to %s in %s", idOf(a), a.GetStatus(), testLB, subnetID)
	}
}

func TestLBEphemeralPublic(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sn := e.createSubnet(t, "lb", "10.0.0.0/24")
	b := LBBinding{LoadBalancerID: testLB, ProjectID: testProject, SubnetID: idOf(sn), Name: "k8s-default-web"}
	out := e.bindLB(t, b)
	a := e.alloc(t, out.AllocationID)
	wantLBAssigned(t, a, idOf(sn))
	if a.GetSpec().GetIpv4Public() == nil || a.GetStatus().GetStatic() || a.GetMetadata().GetName() != "k8s-default-web" || out.Address == "" {
		t.Errorf("allocation = %v, address %q, want an ephemeral public one", a, out.Address)
	}
	// Idempotent.
	if again := e.bindLB(t, b); again != out || len(e.allocs(t)) != 1 {
		t.Errorf("second bind = %+v, allocations %d", again, len(e.allocs(t)))
	}
	// Assigned: cannot be deleted by the user.
	wantKind(t, "delete assigned", tryDelete(t.Context(), e.svc.Allocations().Delete, out.AllocationID), errs.KindBadState)
	if err := e.svc.LoadBalancers().ReleaseLoadBalancer(t.Context(), testLB); err != nil {
		t.Fatal(err)
	}
	if n := len(e.allocs(t)); n != 0 {
		t.Errorf("allocations after release = %d, want 0", n)
	}
	// Releasing again is not an error.
	if err := e.svc.LoadBalancers().ReleaseLoadBalancer(t.Context(), testLB); err != nil {
		t.Errorf("second release: %v", err)
	}
}

func TestLBInternalFromSubnet(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sn := e.createSubnet(t, "lb", "10.0.0.0/24")
	b := LBBinding{LoadBalancerID: testLB, ProjectID: testProject, SubnetID: idOf(sn), Name: "lb", Internal: true}
	out := e.bindLB(t, b)
	if out.Address != "10.0.0.2" {
		t.Errorf("internal address = %s, want the subnet's first free 10.0.0.2", out.Address)
	}
	// Switching to public replaces the address.
	b.Internal = false
	pub := e.bindLB(t, b)
	if pub.AllocationID == out.AllocationID || len(e.allocs(t)) != 1 {
		t.Errorf("public = %+v, allocations %d, want the private one replaced", pub, len(e.allocs(t)))
	}
}

func TestLBExistingAllocationSurvivesRelease(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sn := e.createSubnet(t, "lb", "10.0.0.0/24")
	mine := e.createAlloc(t, "mine", idOf(sn), "10.0.0.50/32")
	b := LBBinding{LoadBalancerID: testLB, ProjectID: testProject, SubnetID: idOf(sn), Internal: true, AllocationID: idOf(mine)}
	if out := e.bindLB(t, b); out.Address != "10.0.0.50" || out.AllocationID != idOf(mine) {
		t.Fatalf("address = %+v, want the user's allocation", out)
	}
	wantLBAssigned(t, e.alloc(t, idOf(mine)), idOf(sn))
	if err := e.svc.LoadBalancers().ReleaseLoadBalancer(t.Context(), testLB); err != nil {
		t.Fatal(err)
	}
	a := e.alloc(t, idOf(mine))
	if a.GetStatus().GetState() != vpcpb.AllocationStatus_ALLOCATED || a.GetStatus().GetAssignment() != nil {
		t.Errorf("after release = %v, want ALLOCATED and unassigned", a.GetStatus())
	}
}

func TestLBRejections(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sn := e.createSubnet(t, "lb", "10.0.0.0/24")
	private := e.createAlloc(t, "priv", idOf(sn), "10.0.0.60/32")
	base := LBBinding{LoadBalancerID: testLB, ProjectID: testProject, SubnetID: idOf(sn)}
	tests := []struct {
		name string
		edit func(*LBBinding)
		want errs.Kind
	}{
		{"private allocation for a public LB", func(b *LBBinding) { b.AllocationID = idOf(private) }, errs.KindBadRequest},
		{"unknown allocation", func(b *LBBinding) { b.AllocationID = "vpcallocation-e00nope" }, errs.KindNotFound},
		{"pool on an internal LB", func(b *LBBinding) { b.Internal, b.PoolID = true, "vpcpool-e00any" }, errs.KindBadRequest},
		{"unknown subnet", func(b *LBBinding) { b.SubnetID = "vpcsubnet-e00nope" }, errs.KindNotFound},
	}
	for _, tt := range tests {
		b := base
		tt.edit(&b)
		_, err := e.svc.LoadBalancers().BindLoadBalancer(t.Context(), b)
		wantKind(t, tt.name, err, tt.want)
	}
	if n := len(e.allocs(t)); n != 1 {
		t.Errorf("allocations = %d, want only the user's (nothing created on errors)", n)
	}
}
