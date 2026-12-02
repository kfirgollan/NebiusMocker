package dal

import (
	"context"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/ai/domain"
)

// PurgeParents removes every AI endpoint (in any state) under parentIDs, in
// one transaction. The data plane keeps no per-endpoint state (it resolves
// endpoints from the store on every call), so nothing else needs releasing.
// Missing records are not an error, so a retried purge succeeds.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		return store.DeleteChildren(tx, parentIDs, domain.KindEndpoint)
	})
}
