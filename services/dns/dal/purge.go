package dal

import (
	"context"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/dns/domain"
)

// PurgeParents removes every zone under parentIDs together with its records
// (descendants of the zone), in one transaction. Missing records are not an
// error, so a purge retried after a partial failure succeeds.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		return store.DeleteChildren(tx, parentIDs, domain.KindZone)
	})
}
