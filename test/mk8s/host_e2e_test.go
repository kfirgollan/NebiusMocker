//go:build e2e_mk8s

package mk8s

import (
	"strings"
	"testing"

	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/test/internal/kubectl"
)

// hostKubectl is kubectl on this machine (not in a container) against the
// cluster's API server: its published 127.0.0.1 port, the cluster CA from
// the cluster status, and the Nebius IAM token.
func hostKubectl(t *testing.T, cluster *mk8spb.Cluster, token string) *kubectl.Host {
	t.Helper()
	ep := cluster.GetStatus().GetControlPlane().GetEndpoints().GetPublicEndpoint()
	port := ep[strings.LastIndex(ep, ":")+1:]
	return kubectl.NewHost(t, port, cluster.GetStatus().GetControlPlane().GetAuth().GetClusterCaCertificate(), token)
}

// hostCheck is the host side of the user path: kubectl on this machine
// reaches the API server and authenticates with a Nebius IAM token (the
// editor dev token, which the webhook maps to nebius:editor). The exec
// plugin is not used here: on macOS the CLI only trusts the system
// keychain, which a test must not change; the user machine container
// covers it.
func hostCheck(t *testing.T, e *env, cluster *mk8spb.Cluster, nodes int) {
	t.Helper()
	k := hostKubectl(t, cluster, config.DefaultEditorToken)
	if out, err := k.Try(t, "get", "nodes", "-o", "name"); err != nil || strings.Count(out, "node/") != nodes {
		t.Fatalf("host kubectl get nodes (want %d): %v\n%s", nodes, err, out)
	}
	if out, _ := k.Try(t, "auth", "can-i", "create", "deployments"); lastLine(out) != "yes" {
		t.Fatalf("editor: can-i create deployments = %q, want yes", out)
	}
	if out, _ := k.Try(t, "auth", "can-i", "create", "clusterrolebindings"); lastLine(out) != "no" {
		t.Fatalf("editor: can-i create clusterrolebindings = %q, want no (only nebius:admin is cluster-admin)", out)
	}
	_ = e
}

// lastLine is kubectl's answer without the warnings printed before it.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
