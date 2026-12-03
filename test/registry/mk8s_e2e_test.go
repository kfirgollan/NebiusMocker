//go:build e2e_registry

package registry

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	iampb "github.com/nebius/gosdk/proto/nebius/iam/v1"
	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"
	iamsvc "github.com/nebius/gosdk/services/nebius/iam/v1"
	mk8ssvc "github.com/nebius/gosdk/services/nebius/mk8s/v1"
	registrysvc "github.com/nebius/gosdk/services/nebius/registry/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/test/internal/kubectl"
	"github.com/kfirgollan/NebiusMocker/test/internal/testca"
)

// k3sCleanupTimeout bounds the graceful stop in which the mocker removes
// its k3s containers.
const k3sCleanupTimeout = 120

// TestNodesPullAsServiceAccount follows the documented Managed Kubernetes
// workflow for Container Registry images: "pods hosted by the group's nodes
// can pull images from Container Registry without additional
// authentication" when the node group has a service account
// (spec.template.service_account_id) with at least the viewer role.
//
// The mocker image runs as a container with the Harbor backend and the k3s
// backend (Docker socket mounted, the containerised settings of
// docs/services/mk8s.md). The user pushes an image with the credential
// helper; the Go SDK creates a service account in the viewers group, a
// cluster and two node groups, A with that service account and B with one
// that has no role. kubectl on this machine runs pods of the image with no
// imagePullSecrets: on A it runs, on B the pull is denied.
func TestNodesPullAsServiceAccount(t *testing.T) {
	e := envFromMake(t)
	d := newDockerEnv(t)
	names := []string{crHost, "api.nebius.cloud", "cpl.iam.api.nebius.cloud", "registry.api.nebius.cloud"}
	ca := testca.New(t, append(slices.Clone(names), "localhost"), []net.IP{net.IPv4(127, 0, 0, 1)})
	grpcPort, frontPort := freePort(t), freePort(t)
	webhook := fmt.Sprintf("https://host.docker.internal:%d", grpcPort)
	args := []string{
		"-p", fmt.Sprintf("127.0.0.1:%d:4566", grpcPort), "-p", fmt.Sprintf("127.0.0.1:%d:443", frontPort),
		"-v", ca.Dir + ":/certs:ro", "-v", "/var/run/docker.sock:/var/run/docker.sock",
		"--add-host", "host.docker.internal:host-gateway", "--label", "nebius-mocker.owner=" + webhook,
	}
	for _, n := range names {
		args = append(args, "--network-alias", n)
	}
	mockerName := startMocker(t, d, e, map[string]string{
		"TLS_CERT_FILE": "/certs/tls.crt", "TLS_KEY_FILE": "/certs/tls.key",
		"REGISTRY_LISTEN": ":443", "REGISTRY_FQDN": crHost,
		"MK8S_BACKEND":           "k3s",
		"MK8S_K3S_ENDPOINT_HOST": "host.docker.internal",
		"MK8S_K3S_ADMIN_HOST":    "host.docker.internal",
		"MK8S_K3S_WEBHOOK_URL":   webhook,
		"MK8S_K3S_REGISTRY_URL":  fmt.Sprintf("https://host.docker.internal:%d", frontPort),
	}, args...)
	t.Cleanup(func() {
		// Runs before the container is removed: a graceful stop lets the
		// mocker remove its k3s containers itself.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), (k3sCleanupTimeout+30)*time.Second)
		defer cancel()
		_, _ = d.try(ctx, "stop", "-t", itoa(k3sCleanupTimeout), mockerName) // best-effort: make e2e-registry reaps k3s leftovers
	})
	sdk := tlsSDK(t, fmt.Sprintf("127.0.0.1:%d", grpcPort), ca, config.DefaultDevToken)

	// The user pushes an image the documented way (credential helper).
	reg := createRegistry(t, registrysvc.NewRegistryService(sdk), e.projectID)
	ref := fmt.Sprintf("%s/%s/app:v1", crHost, strings.TrimPrefix(reg.GetMetadata().GetId(), "registry-"))
	_, content := imageContext(t)
	digest := helperMachine(t, d, e, ca).push(t, "FROM registry.k8s.io/pause:3.10\nCOPY hello.txt /hello.txt\n", content, ref)

	// A puller service account in the viewers group, one without a role.
	puller := createServiceAccount(t, sdk, e.projectID, "puller-"+randomSuffix(t))
	viewers, err := iamsvc.NewGroupService(sdk).GetByName(t.Context(), &iampb.GetGroupByNameRequest{ParentId: config.DefaultTenantID, Name: "viewers"})
	if err != nil {
		t.Fatalf("get viewers group: %v", err)
	}
	wait(t)(iamsvc.NewGroupMembershipService(sdk).Create(t.Context(), &iampb.CreateGroupMembershipRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: viewers.GetMetadata().GetId()},
		Spec:     &iampb.GroupMembershipSpec{MemberId: puller},
	}))
	norole := createServiceAccount(t, sdk, e.projectID, "norole-"+randomSuffix(t))

	clusters, groups := mk8ssvc.NewClusterService(sdk), mk8ssvc.NewNodeGroupService(sdk)
	clusterID := wait(t)(clusters.Create(t.Context(), &mk8spb.CreateClusterRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: e.projectID, Name: "pull-" + randomSuffix(t)},
		Spec: &mk8spb.ClusterSpec{ControlPlane: &mk8spb.ControlPlaneSpec{
			Version: "1.36", Endpoints: &mk8spb.ControlPlaneEndpointsSpec{PublicEndpoint: &mk8spb.PublicEndpointSpec{}},
		}},
	}))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Minute)
		defer cancel()
		if op, err := clusters.Delete(ctx, &mk8spb.DeleteClusterRequest{Id: clusterID}); err == nil {
			_, _ = op.Wait(ctx) // best-effort: the mocker's graceful stop removes the rest
		}
	})
	groupA := createNodeGroup(t, groups, clusterID, "a", puller)
	groupB := createNodeGroup(t, groups, clusterID, "b", norole)
	cluster, err := clusters.Get(t.Context(), &mk8spb.GetClusterRequest{Id: clusterID})
	if err != nil {
		t.Fatalf("Cluster.Get: %v", err)
	}
	ep := cluster.GetStatus().GetControlPlane().GetEndpoints().GetPublicEndpoint()
	k := kubectl.NewHost(t, ep[strings.LastIndex(ep, ":")+1:], cluster.GetStatus().GetControlPlane().GetAuth().GetClusterCaCertificate(), config.DefaultDevToken)

	runOn := func(pod, group string) {
		t.Helper()
		k.Run(t, "run", pod, "--image="+ref, "--restart=Never",
			`--overrides={"spec":{"nodeSelector":{"nebius.com/node-group-id":"`+group+`"}}}`)
	}
	runOn("on-a", groupA)
	runOn("on-b", groupB)
	eventually(t, 3*time.Minute, func() error {
		out, err := k.Try(t, "get", "pod", "on-a", "-o", "jsonpath={.status.phase} {.status.containerStatuses[0].state.waiting.reason}")
		if err != nil {
			return fmt.Errorf("pod on-a: %w: %s", err, out)
		}
		if !strings.HasPrefix(out, "Running") {
			return fmt.Errorf("pod on-a: %s, want Running", out)
		}
		return nil
	})
	if id := k.Run(t, "get", "pod", "on-a", "-o", "jsonpath={.status.containerStatuses[0].imageID}"); !strings.HasSuffix(id, "@"+digest) {
		t.Errorf("on-a imageID = %q, want the pushed digest %s", id, digest)
	}
	eventually(t, 3*time.Minute, func() error {
		out, err := k.Try(t, "get", "pod", "on-b", "-o", "jsonpath={.status.containerStatuses[0].state.waiting.reason}")
		if err != nil {
			return fmt.Errorf("pod on-b: %w: %s", err, out)
		}
		if out != "ErrImagePull" && out != "ImagePullBackOff" {
			return fmt.Errorf("pod on-b waiting reason %q, want ErrImagePull or ImagePullBackOff", out)
		}
		return nil
	})
	if out := k.Run(t, "get", "pod", "on-b", "-o", "jsonpath={.status.phase}"); out != "Pending" {
		t.Errorf("on-b phase = %q, want Pending (the pull is denied)", out)
	}
}

// wait waits for an operation and returns its resource ID:
// wait(t)(client.Create(…)).
func wait(t *testing.T) func(operations.Operation, error) string {
	t.Helper()
	return func(op operations.Operation, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		if _, err := op.Wait(t.Context()); err != nil {
			t.Fatalf("operation: %v", err)
		}
		return op.ResourceID()
	}
}

func createServiceAccount(t *testing.T, sdk *gosdk.SDK, projectID, name string) string {
	t.Helper()
	return wait(t)(iamsvc.NewServiceAccountService(sdk).Create(t.Context(), &iampb.CreateServiceAccountRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: projectID, Name: name},
		Spec:     &iampb.ServiceAccountSpec{},
	}))
}

// createNodeGroup creates a one-node CPU group with service account sa and
// waits until its node is ready.
func createNodeGroup(t *testing.T, groups mk8ssvc.NodeGroupService, clusterID, name, sa string) string {
	t.Helper()
	id := wait(t)(groups.Create(t.Context(), &mk8spb.CreateNodeGroupRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: clusterID, Name: name},
		Spec: &mk8spb.NodeGroupSpec{
			Size: &mk8spb.NodeGroupSpec_FixedNodeCount{FixedNodeCount: 1},
			Template: &mk8spb.NodeTemplate{
				Resources:        &mk8spb.ResourcesSpec{Platform: "cpu-d3", Size: &mk8spb.ResourcesSpec_Preset{Preset: "4vcpu-16gb"}},
				ServiceAccountId: sa,
			},
		},
	}))
	eventually(t, 4*time.Minute, func() error {
		ng, err := groups.Get(t.Context(), &mk8spb.GetNodeGroupRequest{Id: id})
		if err != nil {
			return err
		}
		if ng.GetStatus().GetReadyNodeCount() != 1 {
			return fmt.Errorf("node group %s status: %v", name, ng.GetStatus())
		}
		return nil
	})
	return id
}
