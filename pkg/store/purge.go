package store

import "fmt"

// DeleteChildren deletes every record of the given kinds whose parent is one
// of parentIDs, each with all its descendants (DeleteTree). Modules use it to
// purge a tenant's projects; nothing to delete is not an error, so a retried
// purge succeeds.
func DeleteChildren(tx Tx, parentIDs []string, kinds ...string) error {
	for _, parentID := range parentIDs {
		for _, kind := range kinds {
			recs, err := tx.List(ListQuery{Kind: kind, ParentID: parentID})
			if err != nil {
				return fmt.Errorf("list %s in %s: %w", kind, parentID, err)
			}
			for _, rec := range recs {
				if err := DeleteTree(tx, rec.Kind, rec.ID); err != nil {
					return fmt.Errorf("delete %s %s: %w", rec.Kind, rec.ID, err)
				}
			}
		}
	}
	return nil
}
