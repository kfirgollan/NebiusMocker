package dal

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/capacity/domain"
)

// PurgeParents removes every capacity allowance under projectIDs and every
// reservation (usage) those projects hold, in one transaction. Usage is keyed
// by block group, not by project, so it is found by the project ID stored in
// the record. Block groups and intervals are an in-memory catalog and hold no
// store state. Missing records are not an error, so a purge retried after a
// partial failure succeeds.
func PurgeParents(ctx context.Context, st store.Store, projectIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		if err := store.DeleteChildren(tx, projectIDs, domain.KindAllowance); err != nil {
			return err
		}
		recs, err := tx.List(store.ListQuery{Kind: kindUsage, AnyParent: true})
		if err != nil {
			return fmt.Errorf("list %s: %w", kindUsage, err)
		}
		for _, rec := range recs {
			var u domain.Usage
			if err := json.Unmarshal(rec.Data, &u); err != nil {
				return fmt.Errorf("decode %s %s: %w", rec.Kind, rec.ID, err)
			}
			if !slices.Contains(projectIDs, u.ProjectID) {
				continue
			}
			if err := store.DeleteTree(tx, rec.Kind, rec.ID); err != nil {
				return fmt.Errorf("delete %s %s: %w", rec.Kind, rec.ID, err)
			}
		}
		return nil
	})
}
