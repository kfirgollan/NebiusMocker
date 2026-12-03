package k3s

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// LoadBalancer Services, the way MK8s serves them
// (docs.nebius.com/kubernetes/clusters/load-balancer): every Service of type
// LoadBalancer gets a VPC address in the cluster's project, an allocation
// assigned to a load balancer (status.assignment.load_balancer), public by
// default, private with nebius.com/load-balancer-type: internal; an existing
// allocation with nebius.com/load-balancer-allocation-id, a public pool with
// nebius.com/load-balancer-pool-id. The address goes to the Service's
// status.loadBalancer.ingress. k3s's own service load balancer (klipper-lb)
// is disabled. Traffic to the address is not routed (the VPC is a model):
// reach the Service through its node ports.
const (
	annLBType       = "nebius.com/load-balancer-type"
	annLBAllocation = "nebius.com/load-balancer-allocation-id"
	annLBPool       = "nebius.com/load-balancer-pool-id"
	// annLBID records the load balancer (vpcloadbalancer NID) of a Service.
	annLBID = "nebius-mocker/load-balancer-id"
	// lbFinalizer keeps a deleted Service until its address is released,
	// as cloud controllers do.
	lbFinalizer = "service.kubernetes.io/load-balancer-cleanup"
	// lbKind is the NID type of load balancers.
	lbKind = "vpcloadbalancer"
	// lbInterval is how often Services are reconciled.
	lbInterval = 2 * time.Second
)

// kubeService is the part of a Service the controller reads.
type kubeService struct {
	Namespace, Name, UID  string
	Type                  string
	ExternalTrafficPolicy string
	Annotations           map[string]string
	Finalizers            []string
	Deleting              bool
	Ingress               []string
}

// serviceAPI is what the controller asks of a cluster's API server
// (implemented by *restKube).
type serviceAPI interface {
	Services(ctx context.Context) ([]kubeService, error)
	// PatchServiceMeta sets (nil value: removes) annotations and replaces the
	// finalizers.
	PatchServiceMeta(ctx context.Context, namespace, name string, annotations map[string]*string, finalizers []string) error
	// SetServiceIngress replaces status.loadBalancer.ingress with ips.
	SetServiceIngress(ctx context.Context, namespace, name string, ips []string) error
	// ServiceEvent records a core/v1 Event on the Service.
	ServiceEvent(ctx context.Context, s *kubeService, typ, reason, message string) error
}

// startLB starts the LoadBalancer Service loop; Close stops it. Without a
// load balancer address provider (unit tests) there is no loop.
func (b *Backend) startLB(ctx context.Context, o Options) {
	ids := o.IDs
	if ids == nil {
		ids = func(string) (string, error) { return "", errors.New("no ID generator") }
	}
	b.lbDone = make(chan struct{})
	if o.LoadBalancers == nil {
		b.lb = newLBController(func() (peer.LoadBalancerAddresses, bool) { return nil, false }, ids, b.clk, b.log)
		b.stopLB = func() {}
		close(b.lbDone)
		return
	}
	b.lb = newLBController(o.LoadBalancers, ids, b.clk, b.log)
	lctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	b.stopLB = cancel
	go func() {
		defer close(b.lbDone)
		b.lb.run(lctx)
	}()
}

// lbCluster is a cluster the controller serves.
type lbCluster struct {
	projectID, subnetID string
	api                 serviceAPI
}

// lbController reconciles the LoadBalancer Services of every running
// cluster on a timer, through peer.LoadBalancerAddresses.
type lbController struct {
	addresses func() (peer.LoadBalancerAddresses, bool)
	ids       func(kind string) (string, error)
	clk       clock.Clock
	log       *slog.Logger

	mu       sync.Mutex
	clusters map[string]lbCluster
	// owned are the load balancers seen per cluster, released when the
	// cluster goes even if its API server no longer answers.
	owned map[string]map[string]bool
	// events dedups Events: the last message per Service.
	events map[string]string
}

func newLBController(addresses func() (peer.LoadBalancerAddresses, bool), ids func(string) (string, error), clk clock.Clock, log *slog.Logger) *lbController {
	return &lbController{
		addresses: addresses, ids: ids, clk: clk, log: log,
		clusters: map[string]lbCluster{}, owned: map[string]map[string]bool{}, events: map[string]string{},
	}
}

// track starts serving a cluster's Services.
func (l *lbController) track(clusterID string, c lbCluster) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clusters[clusterID] = c
}

// forget stops serving a cluster and releases every address it held.
func (l *lbController) forget(ctx context.Context, clusterID string) error {
	l.mu.Lock()
	c, ok := l.clusters[clusterID]
	delete(l.clusters, clusterID)
	owned := l.owned[clusterID]
	delete(l.owned, clusterID)
	l.mu.Unlock()
	ids := map[string]bool{}
	for id := range owned {
		ids[id] = true
	}
	if ok && c.api != nil {
		if svcs, err := c.api.Services(ctx); err == nil {
			for i := range svcs {
				if id := svcs[i].Annotations[annLBID]; id != "" {
					ids[id] = true
				}
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	addrs, ok := l.addresses()
	if !ok {
		return nil
	}
	var errs []error
	for _, id := range slices.Sorted(mapsKeys(ids)) {
		if err := addrs.ReleaseLoadBalancer(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("release load balancer %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func mapsKeys(m map[string]bool) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// run reconciles every lbInterval until ctx is done.
func (l *lbController) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.clk.After(lbInterval):
		}
		l.syncAll(ctx)
	}
}

func (l *lbController) syncAll(ctx context.Context) {
	l.mu.Lock()
	clusters := make(map[string]lbCluster, len(l.clusters))
	for id, c := range l.clusters {
		clusters[id] = c
	}
	l.mu.Unlock()
	for id, c := range clusters {
		if err := l.sync(ctx, id, c); err != nil && ctx.Err() == nil {
			l.log.DebugContext(ctx, "mk8s k3s: load balancer sync", "cluster", id, "error", err)
		}
	}
}

// sync reconciles one cluster's Services.
func (l *lbController) sync(ctx context.Context, clusterID string, c lbCluster) error {
	addrs, ok := l.addresses()
	if !ok {
		return errors.New("no VPC module: LoadBalancer Services get no address")
	}
	svcs, err := c.api.Services(ctx)
	if err != nil {
		return err
	}
	for i := range svcs {
		s := &svcs[i]
		if err := l.syncService(ctx, clusterID, c, addrs, s); err != nil {
			l.event(ctx, c.api, s, eventWarning, "SyncLoadBalancerFailed", err.Error())
		}
	}
	return nil
}

func (l *lbController) syncService(ctx context.Context, clusterID string, c lbCluster, addrs peer.LoadBalancerAddresses, s *kubeService) error {
	internal, wanted := l.wants(ctx, c.api, s)
	if !wanted {
		return l.cleanup(ctx, clusterID, c, addrs, s)
	}
	id, err := l.mark(ctx, c.api, s)
	if err != nil {
		return err
	}
	l.own(clusterID, id)
	addr, err := addrs.BindLoadBalancer(ctx, peer.LoadBalancerBinding{
		LoadBalancerID: id, ProjectID: c.projectID, SubnetID: c.subnetID,
		Name:     fmt.Sprintf("%s-%s-%s", clusterID, s.Namespace, s.Name),
		Internal: internal, AllocationID: s.Annotations[annLBAllocation], PoolID: s.Annotations[annLBPool],
	})
	if err != nil {
		return err
	}
	if !slices.Equal(s.Ingress, []string{addr.Address}) {
		if err := c.api.SetServiceIngress(ctx, s.Namespace, s.Name, []string{addr.Address}); err != nil {
			return err
		}
		l.event(ctx, c.api, s, eventNormal, "EnsuredLoadBalancer", fmt.Sprintf("load balancer %s has address %s (allocation %s)", id, addr.Address, addr.AllocationID))
	}
	return nil
}

// wants reports whether the Service gets a load balancer, and whether an
// internal one; unsupported settings are reported as Events.
func (l *lbController) wants(ctx context.Context, api serviceAPI, s *kubeService) (internal, wanted bool) {
	if s.Type != "LoadBalancer" || s.Deleting {
		return false, false
	}
	if s.ExternalTrafficPolicy == "Local" {
		l.event(ctx, api, s, eventWarning, "UnsupportedLoadBalancer",
			"externalTrafficPolicy: Local is not supported by Nebius load balancers; use Cluster")
		return false, false
	}
	switch t := s.Annotations[annLBType]; t {
	case "", "external", "public":
		return false, true
	case "internal":
		return true, true
	default:
		l.event(ctx, api, s, eventWarning, "UnsupportedLoadBalancer", fmt.Sprintf("%s: %q is not a load balancer type; use internal or leave it unset", annLBType, t))
		return false, false
	}
}

// mark gives the Service its load balancer ID and the cleanup finalizer,
// and returns the ID.
func (l *lbController) mark(ctx context.Context, api serviceAPI, s *kubeService) (string, error) {
	id := s.Annotations[annLBID]
	if id != "" && slices.Contains(s.Finalizers, lbFinalizer) {
		return id, nil
	}
	if id == "" {
		var err error
		if id, err = l.ids(lbKind); err != nil {
			return "", fmt.Errorf("new load balancer ID: %w", err)
		}
	}
	fins := s.Finalizers
	if !slices.Contains(fins, lbFinalizer) {
		fins = append(slices.Clone(fins), lbFinalizer)
	}
	if err := api.PatchServiceMeta(ctx, s.Namespace, s.Name, map[string]*string{annLBID: &id}, fins); err != nil {
		return "", err
	}
	return id, nil
}

// cleanup releases a Service's address once it no longer wants one (deleted,
// another type, an unsupported setting) and drops the controller's marks.
func (l *lbController) cleanup(ctx context.Context, clusterID string, c lbCluster, addrs peer.LoadBalancerAddresses, s *kubeService) error {
	id := s.Annotations[annLBID]
	hasFin := slices.Contains(s.Finalizers, lbFinalizer)
	if id == "" && !hasFin {
		return nil
	}
	if id != "" {
		if err := addrs.ReleaseLoadBalancer(ctx, id); err != nil {
			return err
		}
		l.disown(clusterID, id)
	}
	if !s.Deleting && len(s.Ingress) > 0 {
		if err := c.api.SetServiceIngress(ctx, s.Namespace, s.Name, nil); err != nil {
			return err
		}
	}
	fins := slices.DeleteFunc(slices.Clone(s.Finalizers), func(f string) bool { return f == lbFinalizer })
	return c.api.PatchServiceMeta(ctx, s.Namespace, s.Name, map[string]*string{annLBID: nil}, fins)
}

func (l *lbController) own(clusterID, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owned[clusterID] == nil {
		l.owned[clusterID] = map[string]bool{}
	}
	l.owned[clusterID][id] = true
}

func (l *lbController) disown(clusterID, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.owned[clusterID], id)
}

// Event types of core/v1 Events.
const (
	eventNormal  = "Normal"
	eventWarning = "Warning"
)

// event records an Event unless the same message was the Service's last.
func (l *lbController) event(ctx context.Context, api serviceAPI, s *kubeService, typ, reason, msg string) {
	key := s.UID + "/" + reason
	l.mu.Lock()
	dup := l.events[key] == msg
	l.events[key] = msg
	l.mu.Unlock()
	if dup {
		return
	}
	if err := api.ServiceEvent(ctx, s, typ, reason, msg); err != nil {
		l.log.DebugContext(ctx, "mk8s k3s: record service event", "service", s.Namespace+"/"+s.Name, "error", err)
	}
}

// Services implements serviceAPI.
func (k *restKube) Services(ctx context.Context) ([]kubeService, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Namespace         string            `json:"namespace"`
				Name              string            `json:"name"`
				UID               string            `json:"uid"`
				Annotations       map[string]string `json:"annotations"`
				Finalizers        []string          `json:"finalizers"`
				DeletionTimestamp *string           `json:"deletionTimestamp"`
			} `json:"metadata"`
			Spec struct {
				Type                  string `json:"type"`
				ExternalTrafficPolicy string `json:"externalTrafficPolicy"`
			} `json:"spec"`
			Status struct {
				LoadBalancer struct {
					Ingress []struct {
						IP string `json:"ip"`
					} `json:"ingress"`
				} `json:"loadBalancer"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := k.do(ctx, "GET", "/api/v1/services", "", nil, &list); err != nil {
		return nil, err
	}
	out := make([]kubeService, 0, len(list.Items))
	for i := range list.Items {
		it := &list.Items[i]
		s := kubeService{
			Namespace: it.Metadata.Namespace, Name: it.Metadata.Name, UID: it.Metadata.UID,
			Type: it.Spec.Type, ExternalTrafficPolicy: it.Spec.ExternalTrafficPolicy,
			Annotations: it.Metadata.Annotations, Finalizers: it.Metadata.Finalizers, Deleting: it.Metadata.DeletionTimestamp != nil,
		}
		for _, in := range it.Status.LoadBalancer.Ingress {
			s.Ingress = append(s.Ingress, in.IP)
		}
		out = append(out, s)
	}
	return out, nil
}

func servicePath(namespace, name string) string {
	return "/api/v1/namespaces/" + url.PathEscape(namespace) + "/services/" + url.PathEscape(name)
}

// PatchServiceMeta implements serviceAPI.
func (k *restKube) PatchServiceMeta(ctx context.Context, namespace, name string, annotations map[string]*string, finalizers []string) error {
	if finalizers == nil {
		finalizers = []string{}
	}
	patch := map[string]any{"metadata": map[string]any{"annotations": annotations, "finalizers": finalizers}}
	return k.do(ctx, "PATCH", servicePath(namespace, name), "application/merge-patch+json", patch, nil)
}

// SetServiceIngress implements serviceAPI.
func (k *restKube) SetServiceIngress(ctx context.Context, namespace, name string, ips []string) error {
	ingress := make([]map[string]string, 0, len(ips))
	for _, ip := range ips {
		ingress = append(ingress, map[string]string{"ip": ip})
	}
	patch := map[string]any{"status": map[string]any{"loadBalancer": map[string]any{"ingress": ingress}}}
	return k.do(ctx, "PATCH", servicePath(namespace, name)+"/status", "application/merge-patch+json", patch, nil)
}

// ServiceEvent implements serviceAPI.
func (k *restKube) ServiceEvent(ctx context.Context, s *kubeService, typ, reason, message string) error {
	ev := map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"generateName": s.Name + ".", "namespace": s.Namespace},
		"involvedObject": map[string]any{
			"apiVersion": "v1", "kind": "Service", "namespace": s.Namespace, "name": s.Name, "uid": s.UID,
		},
		"reason": reason, "message": message, "type": typ,
		"source": map[string]any{"component": "nebius-mocker-load-balancer"},
	}
	return k.do(ctx, "POST", "/api/v1/namespaces/"+url.PathEscape(s.Namespace)+"/events", "application/json", ev, nil)
}
