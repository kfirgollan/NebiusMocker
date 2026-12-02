package dal

import (
	"context"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/vpc/domain"
)

// PurgeParents removes every VPC resource under parentIDs (the projects),
// including the seeded default network, subnet and pools that the API refuses
// to delete, together with their descendants such as the vpcnetwork.user
// bindings, in one transaction. Missing records are not an error, so a purge
// retried after a partial failure succeeds.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		return store.DeleteChildren(tx, parentIDs,
			domain.KindScope, domain.KindNetwork, domain.KindSubnet, domain.KindPool, domain.KindAllocation,
			domain.KindRouteTable, domain.KindRoute, domain.KindSecurityGroup, domain.KindSecurityRule)
	})
}
