package dal

import (
	"context"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/kms/domain"
)

// PurgeParents removes every KMS key (in any state) under parentIDs together
// with its secret material (a child record), in one transaction. Missing
// records are not an error, so a purge retried after a partial failure
// succeeds.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		return store.DeleteChildren(tx, parentIDs, domain.KindSymmetricKey, domain.KindAsymmetricKey)
	})
}
