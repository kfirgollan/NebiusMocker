package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	mysteryboxpb "github.com/nebius/gosdk/proto/nebius/mysterybox/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/mysterybox/dal"
)

func TestPurgeParentsRemovesOnlyThePurgedProjectsSecrets(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	secrets := dal.NewSecretRepo(st)
	versions := dal.NewVersionRepo(st)
	payloads := dal.NewPayloadRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		sec, ver := "mbsec-"+p, "mbsecver-"+p
		if err := secrets.Create(ctx, &mysteryboxpb.Secret{
			Metadata: &commonpb.ResourceMetadata{Id: sec, ParentId: p, Name: "s"},
		}); err != nil {
			t.Fatal(err)
		}
		if err := versions.Create(ctx, &mysteryboxpb.SecretVersion{
			Metadata: &commonpb.ResourceMetadata{Id: ver, ParentId: sec},
		}); err != nil {
			t.Fatal(err)
		}
		if err := payloads.Put(ctx, ver, sec, []byte("sealed")); err != nil {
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
		if len(kept) != 3 { // secret, version, payload
			t.Errorf("project-b has %d records, want 3: %v", len(kept), kept)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
