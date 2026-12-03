//go:build e2e_mk8s

package mk8s

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"
	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/services/compute"
	"github.com/kfirgollan/NebiusMocker/services/iam"
	"github.com/kfirgollan/NebiusMocker/services/mk8s"
	"github.com/kfirgollan/NebiusMocker/services/vpc"
	"github.com/kfirgollan/NebiusMocker/test/internal/testca"
	"github.com/kfirgollan/NebiusMocker/test/internal/tfharness"
)

// mirrorImage is the open-source registry the test mirrors images from.
const mirrorImage = "registry:2"

// startMockerWithRegistries is startMocker with
// NEBIUS_MOCKER_MK8S_K3S_REGISTRIES set to path.
func startMockerWithRegistries(t *testing.T, path string) *env {
	t.Helper()
	d := newDocker(t)
	names := append([]string{"*.api.nebius.cloud", "*.iam.api.nebius.cloud", "localhost"}, apiHosts...)
	ca := testca.New(t, names, nil)
	port := freePort(t)
	d.owner = fmt.Sprintf("https://host.docker.internal:%d", port) // the k3s backend's default webhook URL
	inst := testkit.StartT(t, []mocker.Module{iam.New(), vpc.New(), compute.New(), mk8s.New()},
		testkit.WithAuthnRequired(), testkit.WithAuthz(authz.ModeEnforce), testkit.WithLogs(),
		testkit.WithConfig(func(c *config.Config) {
			c.Listen = fmt.Sprintf("127.0.0.1:%d", port)
			c.TLS = config.TLSConfig{CertFile: ca.CertFile, KeyFile: ca.KeyFile}
			c.MK8s.Backend = config.MK8sBackendK3s
			c.MK8sK3s.DockerHost = d.host
			c.MK8sK3s.EndpointHost = "host.docker.internal"
			c.MK8sK3s.MaxAgents = maxAgents
			c.MK8sK3s.Registries = path
		}))
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	return &env{d: d, inst: inst, ca: ca, addr: addr, port: port, sdk: tlsSDK(t, addr, ca, inst.Token)}
}

// TestK3sRegistryMirrors follows the k3s private-registry setup
// (NEBIUS_MOCKER_MK8S_K3S_REGISTRIES, a k3s registries.yaml): a local
// registry:2 on 127.0.0.1:<port> holds an image pushed with the host's
// docker; the registries.yaml mirrors that host to host.docker.internal,
// where the nodes reach it; a pod of that image runs on the cluster's node
// with the pushed digest. It also checks every Node's spec.providerID and
// node group label.
func TestK3sRegistryMirrors(t *testing.T) {
	rport := freePort(t)
	host := fmt.Sprintf("127.0.0.1:%d", rport)
	path := filepath.Join(t.TempDir(), "registries.yaml")
	regs := fmt.Sprintf("mirrors:\n  %q:\n    endpoint:\n      - \"http://host.docker.internal:%d\"\n", host, rport)
	if err := os.WriteFile(path, []byte(regs), 0o600); err != nil {
		t.Fatal(err)
	}
	e := startMockerWithRegistries(t, path)

	// The user's registry, and an image pushed to it with docker.
	name := "nebius-mocker-mk8s-mirror-" + randomSuffix(t)
	e.d.run(t, "run", "-d", "--name", name, "--label", testLabel, "--label", "nebius-mocker.owner="+e.d.owner,
		"-p", host+":5000", mirrorImage)
	t.Cleanup(func() { _, _ = e.d.try(context.WithoutCancel(t.Context()), "rm", "-f", "-v", name) }) // best-effort: make e2e-mk8s also sweeps by label
	ref := host + "/mirror/pause:e2e"
	e.d.run(t, "pull", "--quiet", pauseImage)
	e.d.run(t, "tag", pauseImage, ref)
	t.Cleanup(func() { _, _ = e.d.try(context.WithoutCancel(t.Context()), "rmi", ref) }) // best-effort: the tag only
	eventually(t, time.Minute, func() error {
		out, err := e.d.try(t.Context(), "push", ref)
		if err != nil {
			return fmt.Errorf("docker push %s: %w\n%s", ref, err, out)
		}
		return nil
	})
	digest := manifestDigest(t, "http://"+host+"/v2/mirror/pause/manifests/e2e")

	tf := tfharness.New(t, e.addr, e.inst.Token)
	tf.UseTLSWithoutVerify()
	tf.Write(t, containerHCL(e.inst.ProjectID))
	tf.Init(t)
	tf.ExpectPlan(t, map[string]string{
		"nebius_vpc_v1_network.net": "create", "nebius_vpc_v1_subnet.sub": "create",
		"nebius_mk8s_v1_cluster.k": "create", "nebius_mk8s_v1_node_group.cpu": "create",
	})
	tf.Apply(t)
	st := tf.State(t)
	clusterID := st["nebius_mk8s_v1_cluster.k"]["id"].(string)
	cpuID := st["nebius_mk8s_v1_node_group.cpu"]["id"].(string)
	e.nodeGroup(t, cpuID, func(s *mk8spb.NodeGroupStatus) bool { return s.GetReadyNodeCount() == 1 })
	cluster, err := e.sdk.Services().MK8S().V1().Cluster().Get(t.Context(), &mk8spb.GetClusterRequest{Id: clusterID})
	if err != nil {
		t.Fatalf("Cluster.Get: %v", err)
	}
	k := hostKubectl(t, cluster, e.inst.Token)
	checkNodeIdentity(t, e, k.Run(t, "get", "nodes", "-o", "json"), cpuID)

	k.Run(t, "run", "mirrored", "--image="+ref, "--restart=Never")
	eventually(t, 3*time.Minute, func() error {
		out, err := k.Try(t, "get", "pod", "mirrored", "-o", "jsonpath={.status.phase} {.status.containerStatuses[0].state.waiting.reason}")
		if err != nil {
			return fmt.Errorf("pod mirrored: %w: %s", err, out)
		}
		if !strings.HasPrefix(out, "Running") {
			return fmt.Errorf("pod mirrored: %s, want Running", out)
		}
		return nil
	})
	if id := k.Run(t, "get", "pod", "mirrored", "-o", "jsonpath={.status.containerStatuses[0].imageID}"); !strings.HasSuffix(id, "@"+digest) {
		t.Errorf("imageID = %q, want the digest the mirror registry reports (%s)", id, digest)
	}
	tf.Destroy(t)
}

// manifestDigest is the Docker-Content-Digest a registry reports for a
// manifest URL (what a container runtime resolves the tag to).
func manifestDigest(t *testing.T, url string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", strings.Join([]string{
		"application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json", "application/vnd.docker.distribution.manifest.v2+json",
	}, ", "))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HEAD %s: %v", url, err)
	}
	_ = resp.Body.Close() // best-effort: HEAD has no body
	d := resp.Header.Get("Docker-Content-Digest")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(d, "sha256:") {
		t.Fatalf("HEAD %s: %s, digest %q", url, resp.Status, d)
	}
	return d
}

// checkNodeIdentity checks that every Node names its compute instance in
// spec.providerID (nebius://<instance ID>, the mock's format) and carries
// the node group label nebius.com/node-group-id.
func checkNodeIdentity(t *testing.T, e *env, nodesJSON, ngID string) {
	t.Helper()
	var nodes struct {
		Items []struct {
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				ProviderID string `json:"providerID"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(nodesJSON), &nodes); err != nil {
		t.Fatalf("kubectl get nodes: %v", err)
	}
	list, err := e.sdk.Services().Compute().V1().Instance().List(t.Context(), &computepb.ListInstancesRequest{ParentId: e.inst.ProjectID})
	if err != nil {
		t.Fatalf("Instance.List: %v", err)
	}
	ids := map[string]string{} // instance name → ID
	for _, in := range list.GetItems() {
		ids[in.GetMetadata().GetName()] = in.GetMetadata().GetId()
	}
	if len(nodes.Items) == 0 {
		t.Fatal("no nodes")
	}
	for _, n := range nodes.Items {
		if want := "nebius://" + ids[n.Metadata.Name]; ids[n.Metadata.Name] == "" || n.Spec.ProviderID != want {
			t.Errorf("node %s providerID = %q, want %q", n.Metadata.Name, n.Spec.ProviderID, want)
		}
		if got := n.Metadata.Labels["nebius.com/node-group-id"]; got != ngID {
			t.Errorf("node %s label nebius.com/node-group-id = %q, want %s", n.Metadata.Name, got, ngID)
		}
		if got := n.Metadata.Labels["mk8s.nebius.ai/node-group-id"]; got != ngID {
			t.Errorf("node %s label mk8s.nebius.ai/node-group-id = %q, want %s", n.Metadata.Name, got, ngID)
		}
	}
}
