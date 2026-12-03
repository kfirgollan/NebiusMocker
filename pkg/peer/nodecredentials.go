package peer

import "context"

// NodeCredentialsKey is the capability provided by the mk8s module: the
// identity of mk8s nodes. Nodes pull from Container Registry as their node
// group's service account (spec.template.service_account_id) with no
// imagePullSecrets; the registry front asks this capability who a node
// credential stands for.
var NodeCredentialsKey = NewKey[NodeCredentials]("mk8s.node-credentials")

// NodeCredentials resolves node credentials.
type NodeCredentials interface {
	// Principal returns the service account a node credential acts as.
	// ok is false when the credential is not a valid node credential, or
	// the node's group has no service account.
	Principal(ctx context.Context, credential string) (principalID string, ok bool)
}
