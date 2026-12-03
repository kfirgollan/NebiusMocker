//go:build e2e_mk8s

package mk8s

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/test/internal/testca"
	"github.com/kfirgollan/NebiusMocker/test/internal/tfharness"
)

// containerHCL is one cluster with a one-node CPU group.
func containerHCL(project string) string {
	return fmt.Sprintf(`
resource "nebius_vpc_v1_network" "net" {
  parent_id = %[1]q
  name      = "k3s-container"
}

resource "nebius_vpc_v1_subnet" "sub" {
  parent_id          = %[1]q
  name               = "k3s-container"
  network_id         = nebius_vpc_v1_network.net.id
  ipv4_private_pools = { pools = [{ cidrs = [{ cidr = "/24" }] }] }
}

resource "nebius_mk8s_v1_cluster" "k" {
  parent_id = %[1]q
  name      = "k3s-container"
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
`, project)
}

// startContainerMocker runs the nebius-mocker image (make docker-image) the
// way a containerised deployment does: the Docker socket mounted, the k3s
// backend, required authn and enforced authz, and the three settings that
// make a mocker in a container work: the endpoint host and the admin host
// (host.docker.internal, where published ports are reachable from a
// container) and the webhook URL (the mocker's own published edge port).
func startContainerMocker(t *testing.T, settings map[string]string) *env {
	t.Helper()
	image, _ := os.LookupEnv("NEBIUS_MOCKER_E2E_IMAGE") //nolint:forbidigo // e2e wiring exported by make e2e-mk8s
	if image == "" {
		t.Skip("NEBIUS_MOCKER_E2E_IMAGE not set; run make e2e-mk8s")
	}
	d := newDocker(t)
	names := append([]string{"*.api.nebius.cloud", "*.iam.api.nebius.cloud", "localhost"}, apiHosts...)
	ca := testca.New(t, names, nil)
	port := freePort(t)
	webhook := fmt.Sprintf("https://host.docker.internal:%d", port)
	d.owner = webhook
	vars := map[string]string{
		"AUTHN": "required", "AUTHZ": "enforce",
		"TLS_CERT_FILE": "/tls/tls.crt", "TLS_KEY_FILE": "/tls/tls.key",
		"MK8S_BACKEND":           "k3s",
		"MK8S_K3S_ENDPOINT_HOST": "host.docker.internal",
		"MK8S_K3S_ADMIN_HOST":    "host.docker.internal",
		"MK8S_K3S_WEBHOOK_URL":   webhook,
		"MK8S_K3S_MAX_AGENTS":    fmt.Sprint(maxAgents),
	}
	for k, v := range settings {
		vars[k] = v
	}
	name := "nebius-mocker-mk8s-" + randomSuffix(t)
	args := []string{
		"run", "-d", "--name", name, "--label", testLabel, "--label", "nebius-mocker.owner=" + webhook,
		"-p", fmt.Sprintf("127.0.0.1:%d:4566", port),
		"-v", "/var/run/docker.sock:/var/run/docker.sock",
		"-v", ca.CertFile + ":/tls/tls.crt:ro", "-v", ca.KeyFile + ":/tls/tls.key:ro",
		"--add-host", "host.docker.internal:host-gateway",
	}
	for k, v := range vars {
		args = append(args, "-e", "NEBIUS_MOCKER_"+k+"="+v)
	}
	d.run(t, append(args, image)...)
	t.Cleanup(func() {
		// A graceful stop lets the mocker remove its k3s containers itself.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Minute)
		defer cancel()
		if t.Failed() {
			out, _ := d.try(ctx, "logs", "--tail", "60", name)
			t.Logf("mocker container logs:\n%s", out)
		}
		_, _ = d.try(ctx, "stop", "-t", "120", name)
		_, _ = d.try(ctx, "rm", "-f", "-v", name) // best-effort: make e2e-mk8s also sweeps by label
	})
	eventually(t, time.Minute, func() error {
		out, err := d.try(t.Context(), "logs", name)
		if err != nil || !strings.Contains(out, "nebius-mocker listening") {
			return fmt.Errorf("mocker container not listening yet (%v):\n%s", err, out)
		}
		return nil
	})
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	inst := &testkit.Instance{
		Addr: addr, Token: config.DefaultDevToken, TenantID: config.DefaultTenantID, ProjectID: config.DefaultProjectID,
	}
	return &env{d: d, inst: inst, ca: ca, addr: addr, port: port, sdk: tlsSDK(t, addr, ca, inst.Token)}
}

// TestK3sMockerInContainer is the containerised deployment: the mocker runs
// as a container with the Docker socket mounted, creates the k3s containers
// next to itself, dials their API servers as host.docker.internal, and a
// second container (the user machine) uses the cluster with kubectl.
func TestK3sMockerInContainer(t *testing.T) {
	e := startContainerMocker(t, nil)
	e.user = startUserMachine(t, e.d, e.ca)

	tf := tfharness.New(t, e.addr, e.inst.Token)
	tf.UseTLSWithoutVerify()
	tf.Write(t, containerHCL(e.inst.ProjectID))
	tf.Init(t)
	tf.ExpectPlan(t, map[string]string{
		"nebius_vpc_v1_network.net": "create", "nebius_vpc_v1_subnet.sub": "create",
		"nebius_mk8s_v1_cluster.k": "create", "nebius_mk8s_v1_node_group.cpu": "create",
	})
	tf.Apply(t)
	tf.ExpectNoChanges(t)
	st := tf.State(t)
	clusterID := st["nebius_mk8s_v1_cluster.k"]["id"].(string)
	cpuID := st["nebius_mk8s_v1_node_group.cpu"]["id"].(string)

	mk8s := e.sdk.Services().MK8S().V1()
	cluster, err := mk8s.Cluster().Get(t.Context(), &mk8spb.GetClusterRequest{Id: clusterID})
	if err != nil {
		t.Fatalf("Cluster.Get: %v", err)
	}
	if s := cluster.GetStatus().GetState(); s != mk8spb.ClusterStatus_RUNNING {
		t.Fatalf("cluster state = %v, want RUNNING", s)
	}
	ng := e.nodeGroup(t, cpuID, func(s *mk8spb.NodeGroupStatus) bool { return s.GetReadyNodeCount() == 1 })
	if ng.GetStatus().GetState() != mk8spb.NodeGroupStatus_RUNNING {
		t.Fatalf("node group status = %v, want RUNNING with one ready node", ng.GetStatus())
	}

	e.tokenProfile(t, "admin", e.inst.Token)
	e.user.sh(t, "nebius mk8s cluster get-credentials --id "+clusterID+" --external")
	nodes := waitNodes(t, e, "", 1)
	if want := e.nodeNames(t, cpuID); len(want) != 1 || nodes.ready()[0] != want[0] {
		t.Fatalf("ready nodes = %v, want the node group's instance %v", nodes.ready(), want)
	}
	e.user.sh(t, "kubectl run probe --image="+pauseImage+" --restart=Never >/dev/null")
	viewer(t, e, clusterID, "probe")

	tf.Destroy(t)
	if left := e.d.k3sContainers(t, "nebius-mocker.cluster="+clusterID); len(left) > 0 {
		t.Fatalf("k3s containers left after the cluster was destroyed: %v", left)
	}
}
