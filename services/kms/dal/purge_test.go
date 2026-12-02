package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	kmspb "github.com/nebius/gosdk/proto/nebius/kms/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/kms/dal"
)

func TestPurgeParentsRemovesOnlyThePurgedProjectsKeys(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	sym := dal.NewSymmetricKeyRepo(st)
	asym := dal.NewAsymmetricKeyRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		if err := sym.Create(ctx, &kmspb.SymmetricKey{
			Metadata: &commonpb.ResourceMetadata{Id: "sym-" + p, ParentId: p, Name: "k"},
			Status:   &kmspb.SymmetricKeyStatus{State: kmspb.KeyState_ACTIVE},
		}, []byte("m")); err != nil {
			t.Fatal(err)
		}
		if err := asym.Create(ctx, &kmspb.AsymmetricKey{
			Metadata: &commonpb.ResourceMetadata{Id: "asym-" + p, ParentId: p, Name: "k"},
			Status:   &kmspb.AsymmetricKeyStatus{State: kmspb.KeyState_SCHEDULED_FOR_DELETION},
		}, []byte("m")); err != nil {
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
		if len(kept) != 4 { // two keys and their material
			t.Errorf("project-b has %d records, want 4: %v", len(kept), kept)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
