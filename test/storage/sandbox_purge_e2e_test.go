//go:build e2e_storage

package storage

import (
	"bytes"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	storagepb "github.com/nebius/gosdk/proto/nebius/storage/v1"
	storagesvc "github.com/nebius/gosdk/services/nebius/storage/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/objstore"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/test/internal/s3upload"
)

// sandboxBucket is a versioned bucket made in a sandbox through the Go SDK,
// filled through the S3 front with an access key of a sandbox service account.
type sandboxBucket struct {
	id, name string
	sdk      storagesvc.BucketService
	s3       *s3.Client
}

func (e *env) sandboxBucket(t *testing.T, sb testkit.Sandbox) sandboxBucket {
	t.Helper()
	sdk := e.inst.SDKAs(t, sb.Token)
	scoped := &testkit.Instance{TenantID: sb.TenantID, ProjectID: sb.ProjectID}
	keyID, secret := s3upload.AccessKey(t, sdk, scoped, "editor")
	b := sandboxBucket{name: unique("sbx-" + sb.Name), sdk: storagesvc.NewBucketService(sdk), s3: e.s3Client(keyID, secret)}
	b.id = wait(t)(b.sdk.Create(t.Context(), &storagepb.CreateBucketRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: sb.ProjectID, Name: b.name},
		Spec:     &storagepb.BucketSpec{VersioningPolicy: storagepb.VersioningPolicy_ENABLED},
	})).ResourceID()
	put := func(key, body string) {
		t.Helper()
		if _, err := b.s3.PutObject(t.Context(), &s3.PutObjectInput{
			Bucket: aws.String(b.name), Key: aws.String(key), Body: bytes.NewReader([]byte(body)),
		}); err != nil {
			t.Fatalf("PutObject %s: %v", key, err)
		}
	}
	for _, body := range []string{"one", "two", "three"} { // overwrite: several versions of one key
		put("data/key.txt", body)
	}
	put("other.txt", "other")
	return b
}

// startUpload leaves an incomplete multipart upload in the bucket.
func (b sandboxBucket) startUpload(t *testing.T) {
	t.Helper()
	if _, err := b.s3.CreateMultipartUpload(t.Context(), &s3.CreateMultipartUploadInput{
		Bucket: aws.String(b.name), Key: aws.String("big.bin"),
	}); err != nil {
		t.Fatalf("CreateMultipartUpload: %v", err)
	}
}

func TestSandboxPurgeRemovesBuckets(t *testing.T) {
	e := start(t)
	ctx := t.Context()
	store := e.rustfs.Client(t)
	sbA, sbB := e.inst.CreateSandbox(t, unique("a")), e.inst.CreateSandbox(t, unique("b"))
	a, b := e.sandboxBucket(t, sbA), e.sandboxBucket(t, sbB)
	a.startUpload(t)

	versions := func(bucket string) (n int) {
		t.Helper()
		for _, err := range store.ListVersions(ctx, bucket, "") {
			if err != nil {
				t.Fatalf("ListVersions %s: %v", bucket, err)
			}
			n++
		}
		return n
	}
	for _, bk := range []sandboxBucket{a, b} {
		if empty, err := store.BucketEmpty(ctx, bk.name); err != nil || empty {
			t.Fatalf("before purge: backend bucket %s empty=%v err=%v, want objects", bk.name, empty, err)
		}
		if n := versions(bk.name); n < 4 {
			t.Fatalf("before purge: %s has %d versions, want >= 4", bk.name, n)
		}
	}
	uploads := 0
	for _, err := range store.ListUploads(ctx, a.name) {
		if err != nil {
			t.Fatalf("ListUploads: %v", err)
		}
		uploads++
	}
	if uploads != 1 {
		t.Fatalf("before purge: %d incomplete uploads in A's bucket, want 1", uploads)
	}

	if left := e.inst.DeleteSandbox(t, sbA.Name); len(left) != 0 {
		t.Fatalf("delete sandbox A: leftovers %+v", left)
	}
	if _, err := store.BucketEmpty(ctx, a.name); !errors.Is(err, objstore.ErrBucketNotFound) {
		t.Fatalf("A's backend bucket after purge: err = %v, want ErrBucketNotFound", err)
	}
	if empty, err := store.BucketEmpty(ctx, b.name); err != nil || empty {
		t.Fatalf("B's backend bucket after A's purge: empty=%v err=%v", empty, err)
	}
	if n := versions(b.name); n < 4 {
		t.Fatalf("B lost versions: %d", n)
	}
	// B still works through the user path.
	if _, err := b.sdk.Get(ctx, &storagepb.GetBucketRequest{Id: b.id}); err != nil {
		t.Fatalf("Get B's bucket: %v", err)
	}
	if got := getObject(t, b.s3, b.name, "data/key.txt"); string(got) != "three" {
		t.Fatalf("B's object = %q, want three", got)
	}

	if left := e.inst.DeleteSandbox(t, sbB.Name); len(left) != 0 {
		t.Fatalf("delete sandbox B: leftovers %+v", left)
	}
	if _, err := store.BucketEmpty(ctx, b.name); !errors.Is(err, objstore.ErrBucketNotFound) {
		t.Fatalf("B's backend bucket after purge: err = %v, want ErrBucketNotFound", err)
	}
}
