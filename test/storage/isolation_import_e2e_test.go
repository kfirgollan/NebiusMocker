//go:build e2e_storage

package storage

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"
	computesvc "github.com/nebius/gosdk/services/nebius/compute/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/services/compute"
	"github.com/kfirgollan/NebiusMocker/services/iam"
	"github.com/kfirgollan/NebiusMocker/services/storage"
	"github.com/kfirgollan/NebiusMocker/test/rustfsfixture"
)

// TestSandboxImageImportIsolation imports compute images from objects that
// sandboxes uploaded through the S3 front: a sandbox imports from its own
// bucket, while importing another sandbox's object, or an object of the
// mock's internal image bucket (every tenant's image payloads), fails exactly
// like importing a missing object.
func TestSandboxImageImportIsolation(t *testing.T) {
	srv := rustfsfixture.Start(t)
	mod := storage.New(storage.WithS3Listen("127.0.0.1:0"))
	inst := testkit.StartT(t, []mocker.Module{iam.New(), mod, compute.New()},
		testkit.WithObjStore(srv.Client(t)), testkit.WithAuthnRequired(), testkit.WithAuthz(authz.ModeEnforce))
	e := &env{inst: inst, sdk: inst.SDK(t), s3Addr: mod.S3Addr(), rustfs: srv}
	ctx := t.Context()

	a, b := createSandbox(t, e, unique("imp-a")), createSandbox(t, e, unique("imp-b"))
	bucketA, bucketB := unique("imp-bucket-a"), unique("imp-bucket-b")
	a.createBucket(t, bucketA)
	b.createBucket(t, bucketB)
	for _, s := range []struct {
		sb     *sandbox
		bucket string
	}{{a, bucketA}, {b, bucketB}} {
		key, secret := s.sb.editorKey(t)
		_, err := e.s3Client(key, secret).PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(s.bucket), Key: aws.String("disk.raw"), Body: strings.NewReader(strings.Repeat("x", 4096)),
		})
		if err != nil {
			t.Fatalf("PutObject %s: %v", s.bucket, err)
		}
	}

	importAs := func(sb *sandbox, name, bucket, object string) (string, error) {
		op, err := computesvc.NewImageService(sb.sdk).Create(ctx, &computepb.CreateImageRequest{
			Metadata: &commonpb.ResourceMetadata{ParentId: sb.projectID, Name: name},
			Spec: &computepb.ImageSpec{Source: &computepb.ImageSpec_SourceStorage_{
				SourceStorage: &computepb.ImageSpec_SourceStorage{BucketName: bucket, ObjectName: object},
			}},
		})
		if err != nil {
			return "", err
		}
		_, err = op.Wait(ctx)
		return op.ResourceID(), err
	}
	importFrom := func(name, bucket, object string) error {
		_, err := importAs(a, name, bucket, object)
		return err
	}
	// B's image payload lands in the mock's internal image bucket.
	imageB, err := importAs(b, "b-image", bucketB, "disk.raw")
	if err != nil {
		t.Fatalf("B imports from its own bucket: %v", err)
	}

	if err := importFrom("own", bucketA, "disk.raw"); err != nil {
		t.Fatalf("import from A's own bucket: %v", err)
	}
	missing := importFrom("missing", bucketA, "nope.raw")
	if status.Code(missing) != codes.InvalidArgument {
		t.Fatalf("import of a missing object = %v, want InvalidArgument", missing)
	}
	for name, src := range map[string][2]string{
		"foreign":  {bucketB, "disk.raw"},
		"internal": {"nebius-mocker-compute-images", "images/" + imageB},
	} {
		err := importFrom(name, src[0], src[1])
		if status.Code(err) != status.Code(missing) {
			t.Errorf("import from %s bucket %s = %v, want %v like a missing object", name, src[0], err, status.Code(missing))
		}
		if msg := status.Convert(err).Message(); strings.Contains(msg, b.projectID) || strings.Contains(msg, b.tenantID) {
			t.Errorf("import error names the other tenant: %s", msg)
		}
	}
}
