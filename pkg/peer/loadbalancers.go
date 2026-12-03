package peer

import "context"

// LoadBalancerAddressesKey is the capability provided by the vpc module: the
// VPC addresses of load balancers (mk8s LoadBalancer Services).
var LoadBalancerAddressesKey = NewKey[LoadBalancerAddresses]("vpc.load-balancer-addresses")

// LoadBalancerAddresses gives load balancers their VPC address. The address
// is a vpcallocation whose status.assignment.load_balancer.id is the load
// balancer ID, state ASSIGNED. An allocation BindLoadBalancer creates is
// ephemeral (status.static=false) and is deleted on release; one the user
// created beforehand is only unassigned. Internal, privileged calls: no IAM
// checks. Errors are pkg/errs kinds.
type LoadBalancerAddresses interface {
	// BindLoadBalancer assigns the load balancer an address and returns it.
	// It is idempotent: a load balancer that already has an address keeps it.
	BindLoadBalancer(ctx context.Context, b LoadBalancerBinding) (LoadBalancerAddress, error)
	// ReleaseLoadBalancer frees the load balancer's address; a load balancer
	// without one is not an error.
	ReleaseLoadBalancer(ctx context.Context, loadBalancerID string) error
}

// LoadBalancerBinding is the address a load balancer asks for.
type LoadBalancerBinding struct {
	// LoadBalancerID is a vpcloadbalancer NID.
	LoadBalancerID string
	ProjectID      string
	// SubnetID is where the listener lives (the cluster's control-plane
	// subnet); private addresses come from it.
	SubnetID string
	// Name names a created allocation.
	Name string
	// Internal asks for a private address; otherwise a public one.
	Internal bool
	// AllocationID is an existing allocation to use (its visibility must
	// match Internal); "" creates one.
	AllocationID string
	// PoolID is the pool a created public address comes from; "" is the
	// subnet's public pool.
	PoolID string
}

// LoadBalancerAddress is a load balancer's effective address.
type LoadBalancerAddress struct {
	// Address is the IPv4 address without a prefix length.
	Address      string
	AllocationID string
}
