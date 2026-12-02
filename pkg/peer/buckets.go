package peer

import "context"

// BucketsKey is the capability provided by the storage module: Object
// Storage buckets created and resolved on behalf of other services, e.g. the
// artifact bucket of a Managed MLflow cluster.
var BucketsKey = NewKey[Buckets]("storage.buckets")

// Buckets resolves and creates buckets by name. It is an internal call: the
// provider runs no IAM checks, because the consumer has already authorized
// its own request. Created buckets are ordinary buckets (default settings),
// visible and deletable through BucketService.
type Buckets interface {
	// BucketByName returns the active bucket named name in the project, or
	// errs.NotFound.
	BucketByName(ctx context.Context, projectID, name string) (Bucket, error)
	// CreateBucket creates a bucket with default settings in the project and
	// returns it once active. Errors: errs.AlreadyExists when the name is
	// taken; errs.BadRequest for an invalid name; errs.NotFound for a missing
	// project.
	CreateBucket(ctx context.Context, projectID, name string) (Bucket, error)
}

// Bucket is a resolved bucket.
type Bucket struct {
	ID        string
	ProjectID string
	Name      string
}

// BucketOwnersKey is the capability provided by the storage module: which
// Object Storage bucket, of any project, has a global bucket name.
var BucketOwnersKey = NewKey[BucketOwners]("storage.bucketOwners")

// BucketOwners finds buckets by their global (S3) name, so that a service
// reading a user-named bucket can check that it belongs to the caller's
// tenant. It is an internal call: no IAM checks.
type BucketOwners interface {
	// BucketOwner returns the bucket with the global name, whatever its
	// state, or errs.NotFound when no Object Storage bucket has it.
	BucketOwner(ctx context.Context, name string) (Bucket, error)
}
