//go:build e2e_storage

package rustfs_test

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/kfirgollan/NebiusMocker/pkg/objstore"
	"github.com/kfirgollan/NebiusMocker/pkg/objstore/rustfs"
	"github.com/kfirgollan/NebiusMocker/test/rustfsfixture"
)

// TestDeleteBucketAbortsUploads: DeleteBucket removes a versioned bucket that
// still holds object versions and an incomplete multipart upload.
func TestDeleteBucketAbortsUploads(t *testing.T) {
	srv := rustfsfixture.Start(t)
	ctx := t.Context()
	store := srv.Client(t)
	raw := s3.New(s3.Options{
		Region:       rustfs.DefaultRegion,
		BaseEndpoint: aws.String(srv.Endpoint),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(srv.AccessKey, srv.SecretKey, ""),
	})
	const bucket = "delete-uploads-bucket"
	if err := store.EnsureBucket(ctx, bucket); err != nil {
		t.Fatal(err)
	}
	if err := store.SetVersioning(ctx, bucket, objstore.VersioningEnabled); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"one", "two"} {
		if _, err := store.Put(ctx, bucket, "k", strings.NewReader(body), int64(len(body)), objstore.PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	create, err := raw.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("pending")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: aws.String(bucket), Key: aws.String("pending"), UploadId: create.UploadId, PartNumber: aws.Int32(1),
		Body: strings.NewReader("part"),
	}); err != nil {
		t.Fatal(err)
	}

	if err := store.DeleteBucket(ctx, bucket); err != nil {
		t.Fatalf("DeleteBucket: %v", err)
	}
	if _, err := raw.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)}); err == nil {
		t.Fatal("bucket still exists after DeleteBucket")
	}
	if err := store.DeleteBucket(ctx, bucket); err != nil {
		t.Fatalf("DeleteBucket (gone) = %v, want nil", err)
	}
}
