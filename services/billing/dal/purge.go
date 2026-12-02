package dal

import (
	"context"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/billing/domain"
)

// PurgeParents removes every pricing policy under parentIDs, in any state, in
// one transaction. Pricing policies are the only records billing stores (SKUs
// are computed IDs). Missing records are not an error, so a purge retried
// after a partial failure succeeds.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		return store.DeleteChildren(tx, parentIDs, domain.KindPricingPolicy)
	})
}
