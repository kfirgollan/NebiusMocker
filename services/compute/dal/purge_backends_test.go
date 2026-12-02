package dal_test

import (
	"strings"
	"testing"
	"time"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/objstore"
	"github.com/kfirgollan/NebiusMocker/pkg/objstore/memory"
	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/compute/backend/blobstore"
	"github.com/kfirgollan/NebiusMocker/services/compute/backend/fsstore"
	"github.com/kfirgollan/NebiusMocker/services/compute/dal"
	"github.com/kfirgollan/NebiusMocker/services/compute/domain"
)

func TestPurgeBackendsDeletesPayloadsAndFilesystemBucketsOfThePurgedProjectsOnly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	obj := memory.New(clock.NewManual(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	blobs, err := blobstore.New(ctx, obj)
	if err != nil {
		t.Fatal(err)
	}
	data := fsstore.New(obj)
	st := store.NewMemory()
	images, filesystems := dal.NewImageRepo(st), dal.NewFilesystemRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		imgID, fsID := "computeimage-"+p, "computefilesystem-"+p
		if err := images.Create(ctx, &computepb.Image{
			Metadata: &commonpb.ResourceMetadata{Id: imgID, ParentId: p, Name: "img"}, Spec: &computepb.ImageSpec{}, Status: &computepb.ImageStatus{},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := blobs.PutImage(ctx, imgID, strings.NewReader("payload"), 7, nil); err != nil {
			t.Fatal(err)
		}
		if err := filesystems.Create(ctx, &computepb.Filesystem{
			Metadata: &commonpb.ResourceMetadata{Id: fsID, ParentId: p, Name: "fs"}, Spec: &computepb.FilesystemSpec{}, Status: &computepb.FilesystemStatus{},
		}); err != nil {
			t.Fatal(err)
		}
		if err := data.Provision(ctx, fsID); err != nil {
			t.Fatal(err)
		}
		if _, err := obj.Put(ctx, data.Bucket(fsID), "file", strings.NewReader("x"), 1, objstore.PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	deps := domain.PurgeDeps{Images: images, Blobs: blobs, Filesystems: filesystems, Data: data}

	for range 2 { // a retried purge succeeds
		if err := domain.PurgeBackends(ctx, deps, []string{"project-a"}); err != nil {
			t.Fatalf("PurgeBackends: %v", err)
		}
	}

	if _, err := blobs.StatImage(ctx, "computeimage-project-a"); err == nil {
		t.Error("the purged project's image payload survived")
	}
	if _, err := blobs.StatImage(ctx, "computeimage-project-b"); err != nil {
		t.Errorf("the other project's image payload: %v", err)
	}
	if _, err := obj.BucketEmpty(ctx, data.Bucket("computefilesystem-project-a")); err == nil {
		t.Error("the purged project's filesystem bucket survived")
	}
	if empty, err := obj.BucketEmpty(ctx, data.Bucket("computefilesystem-project-b")); err != nil || empty {
		t.Errorf("the other project's filesystem bucket: empty=%v err=%v", empty, err)
	}
}
