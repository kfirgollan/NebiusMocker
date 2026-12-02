package compute

import (
	"context"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/services/compute/domain"
)

// sourceBuckets implements domain.SourceBuckets over the storage module's
// peer.BucketOwners, looked up at call time.
type sourceBuckets struct {
	dir   *peer.Directory
	roots authz.RootResolver
}

var _ domain.SourceBuckets = sourceBuckets{}

// CheckSourceBucket allows a raw object-store bucket (no Object Storage
// bucket has the name, or no storage module runs) and an Object Storage
// bucket of the project's tenant; another tenant's bucket is errs.NotFound.
func (s sourceBuckets) CheckSourceBucket(ctx context.Context, projectID, bucket string) error {
	owners, ok := peer.Lookup(s.dir, peer.BucketOwnersKey)
	if !ok {
		return nil
	}
	b, err := owners.BucketOwner(ctx, bucket)
	if errs.IsKind(err, errs.KindNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("owner of bucket %s: %w", bucket, err)
	}
	if err := authz.RequireSameTenant(ctx, s.roots, b.ID, projectID); err != nil {
		if errs.IsKind(err, errs.KindNotFound) {
			return errs.NotFound(bucket)
		}
		return err
	}
	return nil
}
