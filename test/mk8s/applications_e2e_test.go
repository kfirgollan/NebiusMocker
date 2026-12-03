//go:build e2e_mk8s

package mk8s

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	applicationsv1alpha1pb "github.com/nebius/gosdk/proto/nebius/applications/v1alpha1"
	applicationssvc "github.com/nebius/gosdk/services/nebius/applications/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/test/internal/tfharness"
)

// rayHCL is a cluster with one CPU node and a Ray Cluster release, the way
// nebius-solutions-library's modules/kuberay writes it. The worker group is
// off (values) so that only the head pod's image has to be pulled; extraSet
// is the release's `set` map body.
func rayHCL(project, extraSet string) string { return rayConfig(project, extraSet, true) }

// rayConfig is rayHCL, without the release when withRelease is false.
func rayConfig(project, extraSet string, withRelease bool) string {
	release := ""
	if withRelease {
		release = fmt.Sprintf(releaseHCL, project, extraSet)
	}
	return fmt.Sprintf(`
resource "nebius_vpc_v1_network" "net" {
  parent_id = %[1]q
  name      = "k3s-apps"
}

resource "nebius_vpc_v1_subnet" "sub" {
  parent_id          = %[1]q
  name               = "k3s-apps"
  network_id         = nebius_vpc_v1_network.net.id
  ipv4_private_pools = { pools = [{ cidrs = [{ cidr = "/24" }] }] }
}

resource "nebius_mk8s_v1_cluster" "k" {
  parent_id = %[1]q
  name      = "k3s-apps"
  control_plane = {
    subnet_id = nebius_vpc_v1_subnet.sub.id
    version   = "1.36"
    endpoints = { public_endpoint = {} }
  }
}

resource "nebius_mk8s_v1_node_group" "cpu" {
  parent_id        = nebius_mk8s_v1_cluster.k.id
  name             = "cpu"
  fixed_node_count = 1
  template = {
    resources = { platform = "cpu-d3", preset = "4vcpu-16gb" }
    boot_disk = { type = "NETWORK_SSD", size_gibibytes = 64 }
    network_interfaces = [{ subnet_id = nebius_vpc_v1_subnet.sub.id }]
  }
}

%[2]s`, project, release)
}

const releaseHCL = `
resource "nebius_applications_v1alpha1_k8s_release" "ray" {
  parent_id        = %[1]q
  cluster_id       = nebius_mk8s_v1_cluster.k.id
  product_slug     = "nebius/ray-cluster"
  application_name = "ray"
  namespace        = "ray"
  values           = yamlencode({ worker = { replicas = 0, minReplicas = 0 } })
  set              = { %[2]s }
  # The release's Helm Jobs run on the cluster's nodes.
  depends_on = [nebius_mk8s_v1_node_group.cpu]
}
`

// kubeList is the part of `kubectl get <kind> -o json` the test reads.
type kubeList struct {
	Items []struct {
		Metadata struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Spec struct {
			NodeName string `json:"nodeName"`
			Ports    []struct {
				Name string `json:"name"`
				Port int    `json:"port"`
			} `json:"ports"`
		} `json:"spec"`
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
	} `json:"items"`
}

// releaseState reads the release through the Go SDK.
func releaseState(t *testing.T, e *env, id string) *applicationsv1alpha1pb.K8SReleaseStatus {
	t.Helper()
	r, err := applicationssvc.NewK8SReleaseService(e.sdk).Get(t.Context(), &applicationsv1alpha1pb.GetK8SReleaseRequest{Id: id})
	if err != nil {
		t.Fatalf("K8SRelease.Get: %v", err)
	}
	return r.GetStatus()
}

// TestK3sRayClusterRelease installs KubeRay with an Applications K8s release
// of nebius/ray-cluster: Terraform applies it, the release is DEPLOYED, and
// kubectl, on the user machine, finds the operator, a RayCluster, its head
// pod and the head Service that exposes the dashboard. Destroying the
// release removes the operator and the RayCluster.
//
// The head pod runs the multi-GB rayproject/ray image, pulled by the k3s
// agent; the test waits for it to run for a bounded time and only requires
// that it is created and scheduled.
func TestK3sRayClusterRelease(t *testing.T) {
	e := startEnv(t)
	tf := tfharness.New(t, e.addr, e.inst.Token)
	tf.UseTLSWithoutVerify()
	tf.Write(t, rayHCL(e.inst.ProjectID, ""))
	tf.Init(t)
	applyNow(t, tf)
	tf.ExpectNoChanges(t)
	st := tf.State(t)
	clusterID := st["nebius_mk8s_v1_cluster.k"]["id"].(string)
	releaseID := st["nebius_applications_v1alpha1_k8s_release.ray"]["id"].(string)

	if got := releaseState(t, e, releaseID); got.GetState() != applicationsv1alpha1pb.K8SReleaseStatus_DEPLOYED || got.GetErrorMessage() != "" {
		t.Fatalf("release status = %v, want DEPLOYED without an error", got)
	}

	e.tokenProfile(t, "admin", e.inst.Token)
	e.user.sh(t, "nebius mk8s cluster get-credentials --id "+clusterID+" --external")

	// KubeRay operator.
	eventually(t, 5*time.Minute, func() error {
		out, err := e.user.try(t.Context(), "kubectl -n ray rollout status deployment/kuberay-operator --timeout=10s")
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	})
	var deploy struct {
		Status struct {
			Conditions []struct{ Type, Status string } `json:"conditions"`
		} `json:"status"`
	}
	kubectlJSON(t, e, &deploy, "-n ray get deployment kuberay-operator")
	available := false
	for _, c := range deploy.Status.Conditions {
		available = available || (c.Type == "Available" && c.Status == "True")
	}
	if !available {
		t.Errorf("deployment kuberay-operator is not Available: %+v", deploy.Status)
	}

	// RayCluster custom resource, head pod and head Service.
	var rcs kubeList
	kubectlJSON(t, e, &rcs, "-n ray get raycluster")
	if len(rcs.Items) != 1 {
		t.Fatalf("RayClusters = %+v, want the one the release installs", rcs.Items)
	}
	rc := rcs.Items[0].Metadata.Name
	var head kubeList
	eventually(t, 3*time.Minute, func() error {
		head = kubeList{}
		raw, err := e.user.try(t.Context(), "kubectl -n ray get pods -l ray.io/node-type=head -o json")
		if err != nil {
			return fmt.Errorf("%w: %s", err, raw)
		}
		if err := json.Unmarshal([]byte(raw), &head); err != nil {
			return err
		}
		if len(head.Items) != 1 || head.Items[0].Spec.NodeName == "" {
			return fmt.Errorf("head pods = %+v, want one scheduled", head.Items)
		}
		return nil
	})
	var svcs kubeList
	eventually(t, 3*time.Minute, func() error {
		svcs = kubeList{}
		raw, err := e.user.try(t.Context(), "kubectl -n ray get svc -l ray.io/cluster="+rc+" -o json")
		if err != nil {
			return fmt.Errorf("%w: %s", err, raw)
		}
		if err := json.Unmarshal([]byte(raw), &svcs); err != nil {
			return err
		}
		if len(svcs.Items) == 0 {
			return fmt.Errorf("no Service of RayCluster %s yet", rc)
		}
		return nil
	})
	dashboard := false
	for _, s := range svcs.Items {
		for _, p := range s.Spec.Ports {
			dashboard = dashboard || (p.Port == 8265 && strings.HasSuffix(s.Metadata.Name, "head-svc"))
		}
	}
	if !dashboard {
		t.Errorf("no head Service exposes the dashboard port 8265: %+v", svcs.Items)
	}

	// Best effort: the Ray image is large.
	if out, err := e.user.try(t.Context(), "kubectl -n ray wait pod -l ray.io/node-type=head --for=condition=Ready --timeout=480s"); err != nil {
		t.Logf("head pod not Ready within 8 minutes (image pull): %v: %s", err, out)
		describe, _ := e.user.try(t.Context(), "kubectl -n ray get pods -l ray.io/node-type=head")
		t.Logf("head pod: %s", describe)
	}

	// Update: `set` reaches the ray-cluster chart (head pod label), the
	// release stays DEPLOYED and the plan stays empty.
	tf.Write(t, rayHCL(e.inst.ProjectID, `"head.labels.team" = "e2e"`))
	applyNow(t, tf)
	tf.ExpectNoChanges(t)
	if got := releaseState(t, e, releaseID); got.GetState() != applicationsv1alpha1pb.K8SReleaseStatus_DEPLOYED {
		t.Fatalf("release status after update = %v, want DEPLOYED", got)
	}
	eventually(t, 2*time.Minute, func() error {
		raw, err := e.user.try(t.Context(), "kubectl -n ray get raycluster "+rc+" -o jsonpath='{.spec.headGroupSpec.template.metadata.labels.team}'")
		if err != nil || strings.TrimSpace(raw) != "e2e" {
			return fmt.Errorf("RayCluster head label team = %q (%v), want e2e", raw, err)
		}
		return nil
	})

	// Destroy: the release's charts are uninstalled before the cluster goes.
	tf.Write(t, rayConfig(e.inst.ProjectID, "", false))
	applyNow(t, tf)
	eventually(t, 3*time.Minute, func() error {
		out, err := e.user.try(t.Context(), "kubectl -n ray get deployment,raycluster -o name")
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		if strings.TrimSpace(out) != "" {
			return fmt.Errorf("still installed: %s", out)
		}
		return nil
	})
	tf.Destroy(t)
	if left := e.d.k3sContainers(t, "nebius-mocker.cluster="+clusterID); len(left) > 0 {
		t.Fatalf("containers left after the cluster was destroyed: %v", left)
	}
}

// applyNow applies the configuration without a saved plan.
func applyNow(t *testing.T, tf *tfharness.Run) {
	t.Helper()
	if err := tf.ApplyError(t); err != nil {
		t.Fatalf("terraform apply: %v", err)
	}
}
