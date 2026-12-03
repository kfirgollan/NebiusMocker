//go:build e2e_mk8s

package mk8s

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/test/internal/kubectl"
	"github.com/kfirgollan/NebiusMocker/test/internal/logcli"
	"github.com/kfirgollan/NebiusMocker/test/internal/tfharness"
)

// controlPlaneHCL is a cluster without nodes: audit logs on and the public
// endpoint restricted to cidrs.
func controlPlaneHCL(project, cidrs string) string {
	return fmt.Sprintf(`
resource "nebius_vpc_v1_network" "net" {
  parent_id = %[1]q
  name      = "k3s-cp"
}

resource "nebius_vpc_v1_subnet" "sub" {
  parent_id          = %[1]q
  name               = "k3s-cp"
  network_id         = nebius_vpc_v1_network.net.id
  ipv4_private_pools = { pools = [{ cidrs = [{ cidr = "/24" }] }] }
}

resource "nebius_mk8s_v1_cluster" "k" {
  parent_id = %[1]q
  name      = "k3s-cp"
  control_plane = {
    subnet_id  = nebius_vpc_v1_subnet.sub.id
    version    = "1.36"
    endpoints  = { public_endpoint = { allowed_cidrs = %[2]s } }
    audit_logs = {}
  }
}
`, project, cidrs)
}

// TestK3sControlPlane covers what a cluster's control plane does for its
// users, through Terraform, kubectl and logcli:
//   - public_endpoint.allowed_cidrs filters the public endpoint (not the
//     private one), and an update takes effect;
//   - audit_logs puts the API server's audit events in the project's
//     sp_mk8s_audit_logs bucket, read with Grafana's logcli;
//   - a LoadBalancer Service gets a VPC allocation, public or internal,
//     assigned to its load balancer and released with it.
func TestK3sControlPlane(t *testing.T) {
	e := startMocker(t)
	tf := tfharness.New(t, e.addr, e.inst.Token)
	tf.UseTLSWithoutVerify()
	tf.Write(t, controlPlaneHCL(e.inst.ProjectID, `["203.0.113.0/24"]`))
	tf.Init(t)
	tf.ExpectPlan(t, map[string]string{
		"nebius_vpc_v1_network.net": "create", "nebius_vpc_v1_subnet.sub": "create", "nebius_mk8s_v1_cluster.k": "create",
	})
	tf.Apply(t)
	tf.ExpectNoChanges(t)
	clusterID := tf.State(t)["nebius_mk8s_v1_cluster.k"]["id"].(string)
	cluster := e.cluster(t, clusterID)
	public, private := endpointKubectl(t, cluster, true), endpointKubectl(t, cluster, false)

	// allowed_cidrs: the public endpoint refuses this machine; the private
	// endpoint is not restricted.
	if out, err := public.Try(t, "get", "namespaces"); err == nil {
		t.Fatalf("public endpoint answered a client outside allowed_cidrs:\n%s", out)
	}
	private.Run(t, "get", "namespaces")
	// Every client of the Docker host reaches the API server from the
	// Docker network's gateway, a private address.
	tf.Write(t, controlPlaneHCL(e.inst.ProjectID, `["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]`))
	tf.ExpectPlan(t, map[string]string{
		"nebius_vpc_v1_network.net": "no-op", "nebius_vpc_v1_subnet.sub": "no-op", "nebius_mk8s_v1_cluster.k": "update",
	})
	tf.Apply(t)
	tf.ExpectNoChanges(t)
	eventually(t, time.Minute, func() error {
		if out, err := public.Try(t, "get", "namespaces"); err != nil {
			return fmt.Errorf("public endpoint after allowing the Docker gateway: %w\n%s", err, out)
		}
		return nil
	})

	checkAuditLogs(t, e, public, clusterID)
	checkLoadBalancers(t, e, public)

	tf.Destroy(t)
	if out := e.d.run(t, "ps", "-aq", "--filter", "label=nebius-mocker.cluster="+clusterID); strings.TrimSpace(out) != "" {
		t.Errorf("containers left after destroy: %s", out)
	}
}

// cluster gets a cluster with the Go SDK.
func (e *env) cluster(t *testing.T, id string) *mk8spb.Cluster {
	t.Helper()
	c, err := e.sdk.Services().MK8S().V1().Cluster().Get(t.Context(), &mk8spb.GetClusterRequest{Id: id})
	if err != nil {
		t.Fatalf("Cluster.Get %s: %v", id, err)
	}
	return c
}

// endpointKubectl is kubectl on this machine for the cluster's public or
// private endpoint, as the editor.
func endpointKubectl(t *testing.T, cluster *mk8spb.Cluster, public bool) *kubectl.Host {
	t.Helper()
	eps := cluster.GetStatus().GetControlPlane().GetEndpoints()
	ep := eps.GetPrivateEndpoint()
	if public {
		ep = eps.GetPublicEndpoint()
	}
	return kubectl.NewHost(t, ep[strings.LastIndex(ep, ":")+1:], cluster.GetStatus().GetControlPlane().GetAuth().GetClusterCaCertificate(),
		config.DefaultEditorToken)
}

// checkAuditLogs: creating a Deployment shows up in the audit bucket, as a
// create event of the editor; reads are not logged.
func checkAuditLogs(t *testing.T, e *env, k *kubectl.Host, clusterID string) {
	t.Helper()
	k.Run(t, "create", "deployment", "audit-probe", "--image="+pauseImage)
	cli := logcli.NewTLS(t, fmt.Sprintf("localhost:%d", e.port), e.ca.CAFile, e.inst.ProjectID, config.DefaultViewerToken)
	query := fmt.Sprintf(`{__bucket__="sp_mk8s_audit_logs", cluster_id=%q}`, clusterID)
	var lines []string
	eventually(t, time.Minute, func() error {
		res, err := cli.Run(t, "query", query, "--since=15m", "--limit=1000", "--quiet", "--output=raw")
		if err != nil {
			return err
		}
		lines = strings.Split(strings.TrimSpace(res.Stdout), "\n")
		for _, l := range lines {
			if strings.Contains(l, `"name":"audit-probe"`) {
				return nil
			}
		}
		return fmt.Errorf("no audit event of deployment audit-probe in %d lines", len(lines))
	})
	created := false
	for _, l := range lines {
		var ev struct {
			Verb      string `json:"verb"`
			Level     string `json:"level"`
			User      struct{ Groups []string } `json:"user"`
			ObjectRef struct{ Resource, Name string } `json:"objectRef"`
		}
		if err := json.Unmarshal([]byte(l), &ev); err != nil {
			t.Fatalf("audit line is not an audit.k8s.io Event: %v\n%s", err, l)
		}
		if ev.Verb == "get" || ev.Verb == "list" || ev.Verb == "watch" {
			t.Errorf("a %s is logged; the policy logs only writes: %s", ev.Verb, l)
		}
		if ev.ObjectRef.Name == "audit-probe" && ev.ObjectRef.Resource == "deployments" && ev.Verb == "create" &&
			ev.Level == "Metadata" && slices.Contains(ev.User.Groups, "nebius:editor") {
			created = true
		}
	}
	if !created {
		t.Errorf("no Metadata create event of deployment audit-probe by nebius:editor in:\n%s", strings.Join(lines, "\n"))
	}
}

// checkLoadBalancers: a LoadBalancer Service gets a public address, or an
// address of the control plane's subnet when internal; each is a VPC
// allocation assigned to the Service's load balancer, released when the
// Service is deleted.
func checkLoadBalancers(t *testing.T, e *env, k *kubectl.Host) {
	t.Helper()
	k.Run(t, "create", "service", "loadbalancer", "web", "--tcp=80:80")
	k.Run(t, "create", "service", "loadbalancer", "inner", "--tcp=80:80")
	k.Run(t, "annotate", "service", "inner", "nebius.com/load-balancer-type=internal")
	allocs := e.sdk.Services().VPC().V1().Allocation()
	for _, svc := range []string{"web", "inner"} {
		var ip, lb string
		eventually(t, time.Minute, func() error {
			out, err := k.Try(t, "get", "service", svc, "-o",
				`jsonpath={.status.loadBalancer.ingress[0].ip} {.metadata.annotations.nebius-mocker/load-balancer-id}`)
			if err != nil {
				return fmt.Errorf("%w: %s", err, out)
			}
			if ip, lb, _ = strings.Cut(strings.TrimSpace(out), " "); ip == "" || lb == "" {
				return fmt.Errorf("service %s: ingress %q, load balancer %q", svc, ip, lb)
			}
			return nil
		})
		list, err := allocs.List(t.Context(), &vpcpb.ListAllocationsRequest{ParentId: e.inst.ProjectID})
		if err != nil {
			t.Fatalf("Allocation.List: %v", err)
		}
		var found *vpcpb.Allocation
		for _, a := range list.GetItems() {
			if a.GetStatus().GetAssignment().GetLoadBalancer().GetId() == lb {
				found = a
			}
		}
		if found == nil {
			t.Fatalf("service %s: no allocation is assigned to load balancer %s", svc, lb)
		}
		if cidr := found.GetStatus().GetDetails().GetAllocatedCidr(); !strings.HasPrefix(cidr, ip+"/") {
			t.Errorf("service %s: ingress %s, allocation %s", svc, ip, cidr)
		}
		internal := found.GetSpec().GetIpv4Private() != nil
		if internal != (svc == "inner") {
			t.Errorf("service %s: allocation %v, want internal=%v", svc, found.GetSpec(), svc == "inner")
		}
		k.Run(t, "delete", "service", svc)
		eventually(t, time.Minute, func() error {
			if _, err := allocs.Get(t.Context(), &vpcpb.GetAllocationRequest{Id: found.GetMetadata().GetId()}); err == nil {
				return fmt.Errorf("allocation %s of service %s still exists", found.GetMetadata().GetId(), svc)
			}
			return nil
		})
	}
}
