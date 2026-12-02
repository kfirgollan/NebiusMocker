package dal_test

import (
	"testing"

	auditv2pb "github.com/nebius/gosdk/proto/nebius/audit/v2"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/audit/dal"
)

func TestPurgeParentsRemovesOnlyThePurgedParentsExports(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	repo := dal.NewExportRepo(st)
	for _, p := range []string{"project-a", "tenant-a", "project-b"} {
		for _, state := range []auditv2pb.AuditEventExportState{
			auditv2pb.AuditEventExportState_AUDIT_EVENT_EXPORT_STATE_RUNNING,
			auditv2pb.AuditEventExportState_AUDIT_EVENT_EXPORT_STATE_FAILED,
		} {
			e := export("auditeventexport-"+p+state.String(), "e-"+state.String())
			e.Metadata.ParentId = p
			e.Status.State = state
			if err := repo.Create(ctx, inRegion(e, "eu-north1")); err != nil {
				t.Fatal(err)
			}
		}
	}

	for range 2 { // a retried purge succeeds
		if err := dal.PurgeParents(ctx, st, []string{"project-a", "tenant-a"}); err != nil {
			t.Fatalf("PurgeParents: %v", err)
		}
	}

	err := st.View(ctx, func(tx store.Tx) error {
		for _, p := range []string{"project-a", "tenant-a"} {
			left, err := store.Subtree(tx, p)
			if err != nil {
				return err
			}
			if len(left) != 0 {
				t.Errorf("%s leftovers: %v", p, left)
			}
		}
		kept, err := store.Subtree(tx, "project-b")
		if err != nil {
			return err
		}
		if len(kept) != 2 {
			t.Errorf("project-b has %d records, want 2", len(kept))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
