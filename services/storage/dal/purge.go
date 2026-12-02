package dal

import (
	"context"
	"errors"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/storage/domain"
)

// PurgeParents removes every bucket (in any state) and transfer (and the project's managed-object marks) under
// parentIDs, in one transaction, with their descendants (inventories and
// their state, last-access records, transfer iterations) and the buckets'
// entries in the global name index. Missing records are not an error, so a
// retried purge succeeds. The backend data is torn down beforehand by the
// domain services.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		for _, parentID := range parentIDs {
			buckets, err := tx.List(store.ListQuery{Kind: domain.KindBucket, ParentID: parentID})
			if err != nil {
				return fmt.Errorf("list buckets in %s: %w", parentID, err)
			}
			for _, b := range buckets {
				if err := tx.Delete(kindBucketName, b.Name); err != nil && !errors.Is(err, store.ErrNotFound) {
					return fmt.Errorf("delete bucket name %s: %w", b.Name, err)
				}
			}
		}
		return store.DeleteChildren(tx, parentIDs, domain.KindBucket, domain.KindTransfer, kindTransferManaged)
	})
}
