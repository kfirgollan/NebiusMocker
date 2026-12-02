package domain_test

import (
	"slices"
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	storagepb "github.com/nebius/gosdk/proto/nebius/storage/v1"

	"github.com/kfirgollan/NebiusMocker/services/storage/domain"
)

func TestPurgeProjectsRemovesBackendOfEveryStateOnlyForThePurgedProjects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFixture(t)
	active := f.create(t, "purge-active", &storagepb.BucketSpec{})
	doomed := f.create(t, "purge-doomed", &storagepb.BucketSpec{})
	if _, err := f.svc.Delete(ctx, domain.DeleteBucketCmd{ID: doomed.GetMetadata().GetId()}); err != nil {
		t.Fatal(err)
	}
	// A bucket of another project whose backend must survive.
	other := &storagepb.Bucket{Metadata: &commonpb.ResourceMetadata{Id: "storagebucket-other", ParentId: "project-other", Name: "keep-me"}}
	if err := f.buckets.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := f.backend.EnsureBucket(ctx, "keep-me"); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a retried purge succeeds
		if err := f.svc.PurgeProjects(ctx, []string{projectID}); err != nil {
			t.Fatalf("PurgeProjects: %v", err)
		}
	}

	for _, b := range []*storagepb.Bucket{active, doomed} {
		if !slices.Contains(f.backend.deleteHits, b.GetMetadata().GetName()) {
			t.Errorf("backing bucket %s was not deleted (hits %v)", b.GetMetadata().GetName(), f.backend.deleteHits)
		}
	}
	if slices.Contains(f.backend.deleteHits, "keep-me") {
		t.Error("the other project's backing bucket was deleted")
	}
}
