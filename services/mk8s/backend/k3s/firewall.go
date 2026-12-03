package k3s

import (
	"context"
	"crypto/hmac"
	"fmt"
	"strconv"
	"strings"

	"github.com/kfirgollan/NebiusMocker/pkg/dockerhost"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// The public endpoint is its own published port: inside the server
// container, iptables redirects it to the API server (6443) and filters its
// clients by public_endpoint.allowed_cidrs, the way Nebius filters the
// public endpoint with security groups on the control plane
// (docs.nebius.com/kubernetes/networking/limit-access-to-public-endpoint).
// The private endpoint (6443 published as is, and the agents' path) is not
// restricted: "The access restriction doesn't affect the private endpoint
// and internal traffic."
//
// The client address the filter sees is the one Docker presents: clients
// of a published port reach the container from the Docker network's
// gateway (e.g. 172.17.0.1), whatever machine they run on. So allowed_cidrs
// can open the public endpoint to every client of the Docker host (a CIDR
// containing the gateway, e.g. 0.0.0.0/0) or close it (any other list);
// it cannot tell two clients of the host apart.
const (
	// publicPort is the public endpoint's port inside the server container.
	publicPort = "7443/tcp"
	// publicChain holds the allowed_cidrs rules.
	publicChain = "NEBIUS-PUBLIC-ENDPOINT"
)

// firewallScript (re)applies the public endpoint's rules; it is idempotent.
func firewallScript(cidrs []string) string {
	var b strings.Builder
	b.WriteString("set -e\n")
	b.WriteString("iptables -t nat -C PREROUTING -p tcp --dport 7443 -j REDIRECT --to-ports 6443 2>/dev/null || " +
		"iptables -t nat -A PREROUTING -p tcp --dport 7443 -j REDIRECT --to-ports 6443\n")
	b.WriteString("iptables -N " + publicChain + " 2>/dev/null || true\n")
	b.WriteString("iptables -F " + publicChain + "\n")
	b.WriteString("iptables -C INPUT -p tcp --dport 6443 -m conntrack --ctorigdstport 7443 -j " + publicChain + " 2>/dev/null || " +
		"iptables -I INPUT -p tcp --dport 6443 -m conntrack --ctorigdstport 7443 -j " + publicChain + "\n")
	if len(cidrs) == 0 {
		return b.String()
	}
	for _, c := range cidrs {
		fmt.Fprintf(&b, "iptables -A %s -s %s -j RETURN\n", publicChain, c)
	}
	b.WriteString("iptables -A " + publicChain + " -p tcp -j REJECT --reject-with tcp-reset\n")
	return b.String()
}

// applyFirewall restricts the public endpoint to cidrs (empty: open).
func (b *Backend) applyFirewall(ctx context.Context, clusterID, serverID string, cidrs []string) error {
	res, err := b.docker.Exec(ctx, serverID, dockerhost.ExecSpec{Cmd: []string{"/bin/sh", "-c", firewallScript(cidrs)}})
	if err != nil {
		return fmt.Errorf("public endpoint firewall of %s: %w", clusterID, err)
	}
	if res.ExitCode != 0 {
		return errs.Internal(fmt.Sprintf("public endpoint firewall of %s: iptables exited %d: %s", clusterID, res.ExitCode,
			strings.TrimSpace(res.Stderr+res.Stdout)))
	}
	return nil
}

// hostPortOf returns the published host port of a container port.
func hostPortOf(c dockerhost.Container, port string) (string, error) {
	for _, pb := range c.Ports[port] {
		if _, err := strconv.Atoi(pb.HostPort); err == nil {
			return pb.HostPort, nil
		}
	}
	return "", fmt.Errorf("container %s publishes no %s port", c.Name, port)
}

// auditToken authenticates a cluster's API server to the mocker's audit
// webhook.
func auditToken(secret []byte, clusterID string) string {
	return mac(secret, "audit/"+clusterID)
}

// VerifyAuditToken reports whether token is the cluster's audit webhook
// credential (services/mk8s/api.AuditClusters).
func (b *Backend) VerifyAuditToken(clusterID, token string) bool {
	return token != "" && hmac.Equal([]byte(token), []byte(auditToken(b.secret, clusterID)))
}
