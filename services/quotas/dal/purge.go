package dal

import (
	"context"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/quotas/domain"
)

// PurgeParents removes every quota allowance under parentIDs, in one
// transaction. Allowances are parented by a tenant or a project, so callers
// pass both the tenant ID and its project IDs. Missing records are not an
// error, so a purge retried after a partial failure succeeds.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		return store.DeleteChildren(tx, parentIDs, domain.KindAllowance)
	})
}
