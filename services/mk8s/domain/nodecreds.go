package domain

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"

	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// NodeCredentialPrefix starts every node credential.
//
//nolint:gosec // G101: a format prefix, not a credential.
const NodeCredentialPrefix = "nmock-node."

var _ peer.NodeCredentials = (*Service)(nil)

// nodeCredential is the Container Registry credential of one node:
// "nmock-node.<node group ID>.<instance ID>.<base64url HMAC-SHA256>". Nebius
// nodes pull from Container Registry as their node group's service account
// (spec.template.service_account_id) with no imagePullSecrets; the backend
// hands this credential to the node's container runtime and the registry
// front resolves it through Principal. The secret is per process, so a
// credential dies with the mocker that issued it (its nodes do too).
func (s *Service) nodeCredential(nodeGroupID, instanceID string) string {
	return NodeCredentialPrefix + nodeGroupID + "." + instanceID + "." + s.nodeMAC(nodeGroupID, instanceID)
}

func (s *Service) nodeMAC(nodeGroupID, instanceID string) string {
	h := hmac.New(sha256.New, s.nodeSecret)
	h.Write([]byte(nodeGroupID + "/" + instanceID))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// Principal implements peer.NodeCredentials: the service account a node
// credential acts as, the node group's spec.template.service_account_id.
// ok is false for a forged or malformed credential, a node group that is
// gone or being deleted, or one without a service account.
func (s *Service) Principal(ctx context.Context, credential string) (string, bool) {
	rest, ok := strings.CutPrefix(credential, NodeCredentialPrefix)
	if !ok {
		return "", false
	}
	parts := strings.Split(rest, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	groupID, instanceID, mac := parts[0], parts[1], parts[2]
	if !hmac.Equal([]byte(mac), []byte(s.nodeMAC(groupID, instanceID))) {
		return "", false
	}
	g, err := s.d.NodeGroups.Get(ctx, groupID)
	if err != nil || g.GetStatus().GetState() == mk8spb.NodeGroupStatus_DELETING {
		return "", false
	}
	sa := g.GetSpec().GetTemplate().GetServiceAccountId()
	return sa, sa != ""
}
