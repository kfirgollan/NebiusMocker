package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	dnspb "github.com/nebius/gosdk/proto/nebius/dns/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/dns/dal"
)

func TestPurgeParentsRemovesOnlyThePurgedProjectsZones(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	zones := dal.NewZoneRepo(st)
	records := dal.NewRecordRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		zone := "dnszone-" + p
		if err := zones.Create(ctx, &dnspb.Zone{Metadata: &commonpb.ResourceMetadata{Id: zone, ParentId: p, Name: "z"}}); err != nil {
			t.Fatal(err)
		}
		if err := records.Create(ctx, &dnspb.Record{Metadata: &commonpb.ResourceMetadata{Id: "dnsrecord-" + p, ParentId: zone, Name: "r"}}); err != nil {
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
		kept, err := store.Subtree(tx, "project-b")
		if err != nil {
			return err
		}
		if len(kept) != 2 { // zone and record
			t.Errorf("project-b has %d records, want 2: %v", len(kept), kept)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
