package dal

import (
	"context"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/audit/domain"
)

// PurgeParents removes every audit event export (in any state) under
// parentIDs, in one transaction. Exports are children of a tenant or a
// project, so callers pass both. The exported objects live in the user's
// storage bucket and are purged with it. Missing records are not an error,
// so a retried purge succeeds.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		return store.DeleteChildren(tx, parentIDs, domain.KindExport)
	})
}
