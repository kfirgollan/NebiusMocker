package domain

import (
	"context"
	"testing"
	"time"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// fakeSourceBuckets knows which source buckets belong to another tenant.
type fakeSourceBuckets struct{ foreign map[string]bool }

func (f fakeSourceBuckets) CheckSourceBucket(_ context.Context, _, bucket string) error {
	if f.foreign[bucket] {
		return errs.NotFound(bucket)
	}
	return nil
}

// An import may read only objects the image's tenant can see: a bucket of
// another tenant, or one of the mock's internal buckets (other tenants'
// image payloads), answers exactly like a missing object.
func TestImportRefusesForeignAndInternalBuckets(t *testing.T) {
	t.Parallel()
	f := &fixture{
		images: newFakeImages(), blobs: newFakeBlobs(), ops: &fakeOps{}, disks: newStubDiskReader(),
		clk: clock.NewManual(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
	}
	svc, err := NewImageService(ImageDeps{
		Images: f.images, OpIndex: &fakeOpIndex{}, Blobs: f.blobs, Projects: fakeProjects{testProject: true}, Disks: f.disks, DiskLocks: f.disks,
		Ops: f.ops, IDs: &fakeIDs{}, Clock: f.clk, Regions: testRegions,
		SourceBuckets: fakeSourceBuckets{foreign: map[string]bool{"theirs": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	payload := SyntheticQCOW2(1<<30, 100, "x")
	for _, src := range []string{"mine/o", "theirs/o", "nebius-mocker-compute-images/images/computeimage-1"} {
		f.blobs.sources[src] = payload
	}
	if _, err := f.create(t, "own", storageSpec("mine", "o")); err != nil {
		t.Fatalf("import from an own bucket: %v", err)
	}
	for _, bucket := range []string{"theirs", "nebius-mocker-compute-images"} {
		object := "o"
		if bucket != "theirs" {
			object = "images/computeimage-1"
		}
		_, err := f.svc.Create(t.Context(), CreateImageCmd{
			Metadata: &commonpb.ResourceMetadata{ParentId: testProject, Name: "img-" + bucket}, Spec: storageSpec(bucket, object),
		})
		if !errs.IsKind(err, errs.KindBadRequest) {
			t.Errorf("import from %s: err = %v, want the missing-object BadRequest", bucket, err)
		}
	}
}
