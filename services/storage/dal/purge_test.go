package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	storagepb "github.com/nebius/gosdk/proto/nebius/storage/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/storage/dal"
	"github.com/kfirgollan/NebiusMocker/services/storage/domain"
)

func TestPurgeParentsRemovesOnlyThePurgedProjectsRecords(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	buckets := dal.NewBucketRepo(st)
	invs := dal.NewInventoryRepo(st)
	xfers := dal.NewTransferRepo(st)
	access := dal.NewAccessLogRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		bid := "storagebucket-" + p
		if err := buckets.Create(ctx, &storagepb.Bucket{
			Metadata: &commonpb.ResourceMetadata{Id: bid, ParentId: p, Name: "name-" + p},
			Status:   &storagepb.BucketStatus{State: storagepb.BucketStatus_SCHEDULED_FOR_DELETION},
		}); err != nil {
			t.Fatal(err)
		}
		if err := invs.Create(ctx, invOf("inv-"+p, bid, "daily"), domain.InventoryState{NextRun: invT0}); err != nil {
			t.Fatal(err)
		}
		if err := access.Touch(ctx, bid, "key", invT0); err != nil {
			t.Fatal(err)
		}
		if err := dal.NewManagedRepo(st).MarkManaged(ctx, p, "nebius:eu-north1/b", "k", "etag"); err != nil {
			t.Fatal(err)
		}
		tr := trV1("storagetransfer-"+p, "t")
		tr.V1.Metadata.ParentId = p
		if err := xfers.Create(ctx, tr); err != nil {
			t.Fatal(err)
		}
		if err := xfers.PutIteration(ctx, tr.V1.GetMetadata().GetId(), domain.Iteration{Seq: 1}); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 { // a retried purge succeeds
		if err := dal.PurgeParents(ctx, st, []string{"project-a"}); err != nil {
			t.Fatalf("PurgeParents: %v", err)
		}
	}

	err := st.View(ctx, func(tx store.Tx) error {
		left, err := store.Subtree(tx, "project-a")
		if err != nil {
			return err
		}
		if len(left) != 0 {
			t.Errorf("project-a leftovers: %v", left)
		}
		if _, err := tx.Get("storagebucketname", "name-project-a"); err == nil {
			t.Error("the name index entry of project-a survived")
		}
		if _, err := tx.Get("storagebucketname", "name-project-b"); err != nil {
			t.Errorf("project-b name index entry: %v", err)
		}
		kept, err := store.Subtree(tx, "project-b")
		if err != nil {
			return err
		}
		if len(kept) < 6 { // bucket, inventory, its state, last access, transfer, iteration, managed mark
			t.Errorf("project-b has %d records, want >= 6: %v", len(kept), kept)
		}
		if ok, err := dal.NewManagedRepo(st).Managed(ctx, "project-b", "nebius:eu-north1/b", "k", "etag"); err != nil || !ok {
			t.Errorf("project-b's managed mark: %v, %v", ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
