package dal_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	pgpb "github.com/nebius/gosdk/proto/nebius/msp/postgresql/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/msppostgresql/dal"
	"github.com/kfirgollan/NebiusMocker/services/msppostgresql/domain"
)

func TestDeleteInProjectsRemovesOnlyThePurgedProjects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.NewMemory()
	clusters, backups, binds := dal.NewClusterRepo(st), dal.NewBackupRepo(st), dal.NewNetworkBindingRepo(st)
	for _, p := range []string{"project-a", "project-b"} {
		cid := "postgresql-" + p
		if err := clusters.Create(ctx, &pgpb.Cluster{Metadata: &commonpb.ResourceMetadata{Id: cid, ParentId: p, Name: "c"}}); err != nil {
			t.Fatal(err)
		}
		if err := binds.Set(ctx, cid, "vpcnetwork-1"); err != nil {
			t.Fatal(err)
		}
		put := func(id, cluster string) {
			t.Helper()
			if err := backups.Put(ctx, domain.BackupRecord{Backup: &pgpb.Backup{Id: id, SourceClusterId: cluster}, ProjectID: p}); err != nil {
				t.Fatal(err)
			}
		}
		put("postgresqlbackup-"+p, cid)
		put("postgresqlbackup-orphan-"+p, "postgresql-deleted-"+p) // its cluster record is gone
	}
	for range 2 {
		if err := backups.DeleteInProjects(ctx, []string{"project-a"}); err != nil {
			t.Fatalf("backups: %v", err)
		}
		if err := clusters.DeleteInProjects(ctx, []string{"project-a"}); err != nil {
			t.Fatalf("clusters: %v", err)
		}
	}
	err := st.View(ctx, func(tx store.Tx) error {
		if left, err := store.Subtree(tx, "project-a"); err != nil || len(left) != 0 {
			t.Errorf("project-a leftovers %v (err %v)", left, err)
		}
		for _, id := range []string{"postgresqlbackup-orphan-project-a", "postgresqlbackup-project-a"} {
			if _, err := tx.Get("postgresqlbackup", id); err == nil {
				t.Errorf("backup %s survived", id)
			}
		}
		if kept, err := store.Subtree(tx, "project-b"); err != nil || len(kept) != 3 { // cluster, binding, its backup
			t.Errorf("project-b has %d records, want 3 (err %v)", len(kept), err)
		}
		if _, err := tx.Get("postgresqlbackup", "postgresqlbackup-orphan-project-b"); err != nil {
			t.Errorf("project-b orphan backup removed: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
