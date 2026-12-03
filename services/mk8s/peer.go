package mk8s

import (
	"context"

	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/api"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/domain"
)

// The domain service resolves clusters for other areas in-process, without
// RPC authorization: the consumer authorizes its own request.
var _ peer.MK8sClusters = (*domain.Service)(nil)

// peers finds the capabilities mk8s uses at call time (module order is not
// guaranteed; a provider may be disabled).
type peers struct{ d *peer.Directory }

var _ domain.Peers = peers{}

func (p peers) ComputeNodes() (peer.ComputeNodes, bool) {
	return peer.Lookup(p.d, peer.ComputeNodesKey)
}

func (p peers) DefaultSubnets() (peer.DefaultSubnets, bool) {
	return peer.Lookup(p.d, peer.DefaultSubnetsKey)
}

func (p peers) NetworkInterfaces() (peer.NetworkInterfaces, bool) {
	return peer.Lookup(p.d, peer.NetworkInterfacesKey)
}

func (p peers) Networks() (peer.Networks, bool) { return peer.Lookup(p.d, peer.NetworksKey) }

func (p peers) Logs() (peer.Logs, bool) { return peer.Lookup(p.d, peer.LogsKey) }

func (p peers) ClusterReleases() (peer.ClusterReleases, bool) {
	return peer.Lookup(p.d, peer.ClusterReleasesKey)
}

// auditTokens is a backend whose API servers post audit events with a
// per-cluster token (the k3s backend).
type auditTokens interface {
	VerifyAuditToken(clusterID, token string) bool
}

// auditClusters joins the domain (which clusters log) and the backend (the
// tokens their API servers present) for the audit webhook.
type auditClusters struct {
	svc    *domain.Service
	tokens auditTokens
}

var _ api.AuditClusters = auditClusters{}

func (a auditClusters) AuditTarget(ctx context.Context, clusterID string) (string, bool) {
	return a.svc.AuditTarget(ctx, clusterID)
}

func (a auditClusters) VerifyAuditToken(clusterID, token string) bool {
	return a.tokens.VerifyAuditToken(clusterID, token)
}
