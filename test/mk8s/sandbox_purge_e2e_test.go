//go:build e2e_mk8s

package mk8s

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebius/gosdk"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"
	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
)

// sandboxAPI calls the sandbox admin API over https, trusting the test CA:
// curl --cacert, as a user does.
func (e *env) sandboxAPI(t *testing.T, method, path string, body, out any) int {
	t.Helper()
	url := fmt.Sprintf("https://localhost:%d%s", e.port, mocker.SandboxesPath)
	if path != "" {
		url += "/" + path
	}
	var rd io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: e.ca.Pool, MinVersion: tls.VersionTLS12}}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }() // read fully below
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode < http.StatusBadRequest && out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("decode %s %s reply %s: %v", method, url, data, err)
		}
	}
	return resp.StatusCode
}

func (e *env) createSandbox(t *testing.T, name string) mocker.SandboxView {
	t.Helper()
	var v mocker.SandboxView
	if st := e.sandboxAPI(t, http.MethodPost, "", mocker.CreateSandboxRequest{Name: name}, &v); st != http.StatusCreated && st != http.StatusOK {
		t.Fatalf("create sandbox %s: status %d", name, st)
	}
	return v
}

func (e *env) deleteSandbox(t *testing.T, name string) {
	t.Helper()
	var v mocker.DeleteSandboxView
	if st := e.sandboxAPI(t, http.MethodDelete, name, nil, &v); st != http.StatusOK {
		t.Fatalf("delete sandbox %s: status %d", name, st)
	}
	if len(v.Leftovers) != 0 {
		t.Fatalf("sandbox %s purge left records behind: %+v", name, v.Leftovers)
	}
}

// dockerObjects lists the names of this mocker's Docker objects of one
// cluster; kind is container, network or volume.
func (d *docker) dockerObjects(t *testing.T, kind, clusterID string) []string {
	t.Helper()
	args := []string{"ps", "-a", "--format", "{{.Names}}"}
	if kind != "container" {
		args = []string{kind, "ls", "--format", "{{.Name}}"}
	}
	args = append(args, "--filter", "label=nebius-mocker.backend=k3s", "--filter", "label=nebius-mocker.owner="+d.owner,
		"--filter", "label=nebius-mocker.cluster="+clusterID)
	names := strings.Fields(d.run(t, args...))
	slices.Sort(names)
	return names
}

// sandboxCluster is a cluster with one node group in a sandbox.
type sandboxCluster struct {
	sb        mocker.SandboxView
	sdk       *gosdk.SDK // authenticated with the sandbox admin token
	clusterID string
	groupID   string
}

// createCluster creates a cluster and a one-node group on the sandbox's
// default subnet with the Go SDK and the sandbox token, and waits for them.
func createCluster(t *testing.T, e *env, sb mocker.SandboxView) sandboxCluster {
	t.Helper()
	project := sb.ProjectIDs[0]
	sdk := tlsSDK(t, e.addr, e.ca, sb.Token)
	subnets, err := sdk.Services().VPC().V1().Subnet().List(t.Context(), &vpcpb.ListSubnetsRequest{ParentId: project})
	if err != nil || len(subnets.GetItems()) == 0 {
		t.Fatalf("sandbox %s default subnet: %v (%d subnets)", sb.Name, err, len(subnets.GetItems()))
	}
	subnet := subnets.GetItems()[0].GetMetadata().GetId()
	op, err := sdk.Services().MK8S().V1().Cluster().Create(t.Context(), &mk8spb.CreateClusterRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: project, Name: "purge-" + sb.Name},
		Spec: &mk8spb.ClusterSpec{ControlPlane: &mk8spb.ControlPlaneSpec{
			Version: "1.36", SubnetId: subnet,
			Endpoints: &mk8spb.ControlPlaneEndpointsSpec{PublicEndpoint: &mk8spb.PublicEndpointSpec{}},
		}},
	})
	if err != nil {
		t.Fatalf("Cluster.Create in %s: %v", sb.Name, err)
	}
	if op, err = op.Wait(t.Context()); err != nil {
		t.Fatalf("wait cluster create in %s: %v", sb.Name, err)
	}
	c := sandboxCluster{sb: sb, sdk: sdk, clusterID: op.ResourceID()}
	eventually(t, 10*time.Minute, func() error {
		cl, err := sdk.Services().MK8S().V1().Cluster().Get(t.Context(), &mk8spb.GetClusterRequest{Id: c.clusterID})
		if err != nil {
			return err
		}
		if cl.GetStatus().GetState() != mk8spb.ClusterStatus_RUNNING {
			return fmt.Errorf("cluster state %v", cl.GetStatus().GetState())
		}
		return nil
	})

	op, err = sdk.Services().MK8S().V1().NodeGroup().Create(t.Context(), &mk8spb.CreateNodeGroupRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: c.clusterID, Name: "cpu"},
		Spec: &mk8spb.NodeGroupSpec{
			Size: &mk8spb.NodeGroupSpec_FixedNodeCount{FixedNodeCount: 1},
			Template: &mk8spb.NodeTemplate{
				Resources:         &mk8spb.ResourcesSpec{Platform: "cpu-d3", Size: &mk8spb.ResourcesSpec_Preset{Preset: "4vcpu-16gb"}},
				BootDisk:          &mk8spb.DiskSpec{Type: mk8spb.DiskSpec_NETWORK_SSD, Size: &mk8spb.DiskSpec_SizeGibibytes{SizeGibibytes: 64}},
				NetworkInterfaces: []*mk8spb.NetworkInterfaceTemplate{{SubnetId: subnet}},
			},
		},
	})
	if err != nil {
		t.Fatalf("NodeGroup.Create in %s: %v", sb.Name, err)
	}
	if op, err = op.Wait(t.Context()); err != nil {
		t.Fatalf("wait node group create in %s: %v", sb.Name, err)
	}
	c.groupID = op.ResourceID()
	eventually(t, 10*time.Minute, func() error {
		ng, err := sdk.Services().MK8S().V1().NodeGroup().Get(t.Context(), &mk8spb.GetNodeGroupRequest{Id: c.groupID})
		if err != nil {
			return err
		}
		if ng.GetStatus().GetReadyNodeCount() != 1 {
			return fmt.Errorf("node group status: %v", ng.GetStatus())
		}
		return nil
	})
	return c
}

// nodeInstances are the compute instances of the sandbox's node group.
func (c sandboxCluster) nodeInstances(t *testing.T) []string {
	t.Helper()
	list, err := c.sdk.Services().Compute().V1().Instance().List(t.Context(), &computepb.ListInstancesRequest{ParentId: c.sb.ProjectIDs[0]})
	if err != nil {
		t.Fatalf("Instance.List in %s: %v", c.sb.Name, err)
	}
	var names []string
	for _, in := range list.GetItems() {
		if in.GetMetadata().GetLabels()["mk8s.nebius.ai/node-group-id"] == c.groupID {
			names = append(names, in.GetMetadata().GetName())
		}
	}
	return names
}

// backend returns the cluster's Docker containers, networks and volumes.
func (c sandboxCluster) backend(t *testing.T, d *docker) (containers, networks, volumes []string) {
	t.Helper()
	return d.dockerObjects(t, "container", c.clusterID), d.dockerObjects(t, "network", c.clusterID), d.dockerObjects(t, "volume", c.clusterID)
}

// TestSandboxPurge deletes a sandbox with a running k3s cluster: its
// containers, volume, network and node instances go; the other sandbox's
// stay and keep working.
func TestSandboxPurge(t *testing.T) {
	e := startMocker(t)
	a := createCluster(t, e, e.createSandbox(t, "purge-a"))
	b := createCluster(t, e, e.createSandbox(t, "purge-b"))
	if a.clusterID == b.clusterID {
		t.Fatalf("both sandboxes have cluster ID %s", a.clusterID)
	}

	for _, c := range []sandboxCluster{a, b} {
		cs, ns, vs := c.backend(t, e.d)
		// One server and one agent, one network and one volume per cluster.
		if len(cs) != 2 || len(ns) != 1 || len(vs) != 1 {
			t.Fatalf("sandbox %s backend: containers %v, networks %v, volumes %v; want 2, 1, 1", c.sb.Name, cs, ns, vs)
		}
		if got := c.nodeInstances(t); len(got) != 1 {
			t.Fatalf("sandbox %s node instances = %v, want 1", c.sb.Name, got)
		}
	}
	bContainers, bNetworks, bVolumes := b.backend(t, e.d)

	e.deleteSandbox(t, a.sb.Name)

	cs, ns, vs := a.backend(t, e.d)
	if len(cs)+len(ns)+len(vs) != 0 {
		t.Fatalf("sandbox A's backend objects survive its deletion: containers %v, networks %v, volumes %v", cs, ns, vs)
	}

	cs, ns, vs = b.backend(t, e.d)
	if !slices.Equal(cs, bContainers) || !slices.Equal(ns, bNetworks) || !slices.Equal(vs, bVolumes) {
		t.Fatalf("sandbox B's backend changed: containers %v -> %v, networks %v -> %v, volumes %v -> %v",
			bContainers, cs, bNetworks, ns, bVolumes, vs)
	}
	cl, err := b.sdk.Services().MK8S().V1().Cluster().Get(t.Context(), &mk8spb.GetClusterRequest{Id: b.clusterID})
	if err != nil || cl.GetStatus().GetState() != mk8spb.ClusterStatus_RUNNING {
		t.Fatalf("sandbox B's cluster after A's deletion: %v, %v", cl.GetStatus().GetState(), err)
	}
	if got := b.nodeInstances(t); len(got) != 1 {
		t.Fatalf("sandbox B node instances = %v, want 1", got)
	}

	e.deleteSandbox(t, b.sb.Name)
	cs, ns, vs = b.backend(t, e.d)
	if len(cs)+len(ns)+len(vs) != 0 {
		t.Fatalf("sandbox B's backend objects survive its deletion: containers %v, networks %v, volumes %v", cs, ns, vs)
	}
}
