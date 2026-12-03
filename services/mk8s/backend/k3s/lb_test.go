package k3s

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// fakeServices is a serviceAPI over an in-memory Service list.
type fakeServices struct {
	mu     sync.Mutex
	svcs   map[string]*kubeService
	events []string
}

func (f *fakeServices) add(s kubeService) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.svcs == nil {
		f.svcs = map[string]*kubeService{}
	}
	f.svcs[s.Namespace+"/"+s.Name] = &s
}

func (f *fakeServices) get(name string) kubeService {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.svcs["default/"+name]
}

func (f *fakeServices) Services(context.Context) ([]kubeService, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []kubeService
	for _, s := range f.svcs {
		c := *s
		c.Annotations = map[string]string{}
		for k, v := range s.Annotations {
			c.Annotations[k] = v
		}
		c.Finalizers = slices.Clone(s.Finalizers)
		out = append(out, c)
	}
	return out, nil
}

func (f *fakeServices) PatchServiceMeta(_ context.Context, ns, name string, ann map[string]*string, fins []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.svcs[ns+"/"+name]
	if s.Annotations == nil {
		s.Annotations = map[string]string{}
	}
	for k, v := range ann {
		if v == nil {
			delete(s.Annotations, k)
		} else {
			s.Annotations[k] = *v
		}
	}
	s.Finalizers = slices.Clone(fins)
	if s.Deleting && len(s.Finalizers) == 0 {
		delete(f.svcs, ns+"/"+name)
	}
	return nil
}

func (f *fakeServices) SetServiceIngress(_ context.Context, ns, name string, ips []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.svcs[ns+"/"+name].Ingress = slices.Clone(ips)
	return nil
}

func (f *fakeServices) ServiceEvent(_ context.Context, s *kubeService, _, reason, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, s.Name+":"+reason)
	return nil
}

// fakeAddresses is peer.LoadBalancerAddresses handing out 203.0.113.N.
type fakeAddresses struct {
	mu    sync.Mutex
	bound map[string]peer.LoadBalancerBinding
	next  int
	fail  error
}

func (f *fakeAddresses) BindLoadBalancer(_ context.Context, b peer.LoadBalancerBinding) (peer.LoadBalancerAddress, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return peer.LoadBalancerAddress{}, f.fail
	}
	if f.bound == nil {
		f.bound = map[string]peer.LoadBalancerBinding{}
	}
	if _, ok := f.bound[b.LoadBalancerID]; !ok {
		f.next++
	}
	f.bound[b.LoadBalancerID] = b
	return peer.LoadBalancerAddress{Address: fmt.Sprintf("203.0.113.%d", f.next), AllocationID: "vpcallocation-" + b.LoadBalancerID}, nil
}

func (f *fakeAddresses) ReleaseLoadBalancer(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.bound, id)
	return nil
}

func (f *fakeAddresses) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bound)
}

func newTestLB(t *testing.T, addrs *fakeAddresses) *lbController {
	t.Helper()
	n := 0
	return newLBController(
		func() (peer.LoadBalancerAddresses, bool) { return addrs, true },
		func(kind string) (string, error) { n++; return fmt.Sprintf("%s-e00lb%d", kind, n), nil },
		clock.Real{}, slog.New(slog.DiscardHandler))
}

func TestLBServiceLifecycle(t *testing.T) {
	t.Parallel()
	addrs := &fakeAddresses{}
	l := newTestLB(t, addrs)
	api := &fakeServices{}
	c := lbCluster{projectID: "project-e00p", subnetID: "vpcsubnet-e00s", api: api}
	l.track(testCluster, c)
	api.add(kubeService{Namespace: "default", Name: "web", UID: "u1", Type: "LoadBalancer"})
	api.add(kubeService{Namespace: "default", Name: "plain", UID: "u2", Type: "ClusterIP"})
	api.add(kubeService{Namespace: "default", Name: "inner", UID: "u3", Type: "LoadBalancer", Annotations: map[string]string{annLBType: "internal"}})
	ctx := t.Context()
	l.syncAll(ctx)
	l.syncAll(ctx) // idempotent

	web := api.get("web")
	if !slices.Equal(web.Ingress, []string{"203.0.113.1"}) && !slices.Equal(web.Ingress, []string{"203.0.113.2"}) {
		t.Fatalf("web ingress = %v, want a VPC address", web.Ingress)
	}
	if web.Annotations[annLBID] == "" || !slices.Contains(web.Finalizers, lbFinalizer) {
		t.Errorf("web = %+v, want the load balancer ID and the cleanup finalizer", web)
	}
	b := addrs.bound[web.Annotations[annLBID]]
	if b.ProjectID != "project-e00p" || b.SubnetID != "vpcsubnet-e00s" || b.Internal {
		t.Errorf("web binding = %+v", b)
	}
	if !addrs.bound[api.get("inner").Annotations[annLBID]].Internal {
		t.Error("inner service was not bound as internal")
	}
	if plain := api.get("plain"); len(plain.Ingress) != 0 || plain.Annotations[annLBID] != "" {
		t.Errorf("ClusterIP service got a load balancer: %+v", plain)
	}
	if addrs.count() != 2 {
		t.Fatalf("bound = %d, want 2", addrs.count())
	}

	// Type change releases; deletion releases and drops the finalizer.
	api.mu.Lock()
	api.svcs["default/inner"].Type = "ClusterIP"
	api.svcs["default/web"].Deleting = true
	api.mu.Unlock()
	l.syncAll(ctx)
	if addrs.count() != 0 {
		t.Errorf("bound after delete and type change = %d, want 0", addrs.count())
	}
	if inner := api.get("inner"); len(inner.Ingress) != 0 || len(inner.Finalizers) != 0 {
		t.Errorf("inner after type change = %+v, want no ingress and no finalizer", inner)
	}
	api.mu.Lock()
	_, stillThere := api.svcs["default/web"]
	api.mu.Unlock()
	if stillThere {
		t.Error("deleted service kept its finalizer")
	}
}

func TestLBUnsupportedAndFailures(t *testing.T) {
	t.Parallel()
	addrs := &fakeAddresses{}
	l := newTestLB(t, addrs)
	api := &fakeServices{}
	l.track(testCluster, lbCluster{projectID: "p", subnetID: "s", api: api})
	api.add(kubeService{Namespace: "default", Name: "local", UID: "u1", Type: "LoadBalancer", ExternalTrafficPolicy: "Local"})
	api.add(kubeService{Namespace: "default", Name: "odd", UID: "u2", Type: "LoadBalancer", Annotations: map[string]string{annLBType: "weird"}})
	l.syncAll(t.Context())
	if addrs.count() != 0 {
		t.Errorf("unsupported services got addresses: %d", addrs.count())
	}
	if !slices.Contains(api.events, "local:UnsupportedLoadBalancer") || !slices.Contains(api.events, "odd:UnsupportedLoadBalancer") {
		t.Errorf("events = %v, want UnsupportedLoadBalancer for both", api.events)
	}

	addrs.fail = errs.BadRequest(errs.Violation{Field: annLBAllocation, Message: "not PUBLIC"})
	api.add(kubeService{Namespace: "default", Name: "bad", UID: "u3", Type: "LoadBalancer"})
	l.syncAll(t.Context())
	l.syncAll(t.Context())
	n := 0
	for _, e := range api.events {
		if e == "bad:SyncLoadBalancerFailed" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("events = %v, want one SyncLoadBalancerFailed (deduplicated)", api.events)
	}
}

func TestLBForgetReleasesEverything(t *testing.T) {
	t.Parallel()
	addrs := &fakeAddresses{}
	l := newTestLB(t, addrs)
	api := &fakeServices{}
	l.track(testCluster, lbCluster{projectID: "p", subnetID: "s", api: api})
	api.add(kubeService{Namespace: "a", Name: "one", UID: "u1", Type: "LoadBalancer"})
	api.add(kubeService{Namespace: "b", Name: "two", UID: "u2", Type: "LoadBalancer"})
	l.syncAll(t.Context())
	if addrs.count() != 2 {
		t.Fatalf("bound = %d, want 2", addrs.count())
	}
	if err := l.forget(t.Context(), testCluster); err != nil {
		t.Fatal(err)
	}
	if addrs.count() != 0 {
		t.Errorf("bound after forget = %d, want 0", addrs.count())
	}
}
