package dal

import (
	"context"
	"errors"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/compute/domain"
)

// PurgeParents removes every compute resource under parentIDs (instances,
// disks, snapshots, images, filesystems, GPU clusters, NVL instance groups,
// in any state) in one transaction, with their descendants (filesystem
// exposures) and the operation-index entries. Managed-node records hang under
// an mk8s node group, which may already be purged, so they are found through
// the instances (node ID = instance ID), as are the stop-time markers. Missing records are not an error, so
// a retried purge succeeds. The object-store data is removed beforehand by
// domain.PurgeBackends.
func PurgeParents(ctx context.Context, st store.Store, parentIDs []string) error {
	return st.Update(ctx, func(tx store.Tx) error {
		for _, parentID := range parentIDs {
			insts, err := tx.List(store.ListQuery{Kind: domain.KindInstance, ParentID: parentID})
			if err != nil {
				return fmt.Errorf("list instances in %s: %w", parentID, err)
			}
			for _, inst := range insts {
				for _, kind := range []string{kindNode, kindInstanceStopped} {
					if err := tx.Delete(kind, inst.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
						return fmt.Errorf("delete %s %s: %w", kind, inst.ID, err)
					}
				}
			}
		}
		return store.DeleteChildren(tx, parentIDs,
			domain.KindInstance, kindInstanceOp, domain.KindDisk, kindDiskOp, domain.KindDiskSnapshot,
			domain.KindImage, kindImageOp, domain.KindFilesystem, kindFilesystemOp,
			domain.KindGpuCluster, kindGpuClusterOp, domain.KindNVLInstanceGroup)
	})
}
