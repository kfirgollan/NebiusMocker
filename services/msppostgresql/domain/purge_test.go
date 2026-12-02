package domain_test

import (
	"slices"
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	pgpb "github.com/nebius/gosdk/proto/nebius/msp/postgresql/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/services/msppostgresql/domain"
)

func TestPurgeProjectsRemovesClustersAndOrphanedBackups(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	live := e.create(t, "live", nil)
	gone := e.create(t, "gone", nil)
	liveID, goneID := live.GetMetadata().GetId(), gone.GetMetadata().GetId()
	done(t)(e.svc.CreateBackup(ctx, liveID, nil))
	done(t)(e.svc.CreateBackup(ctx, goneID, nil))
	done(t)(e.svc.DeleteCluster(ctx, goneID, nil)) // its backups outlive it

	// Another project's cluster and backup, seeded directly.
	other := &pgpb.Cluster{Metadata: &commonpb.ResourceMetadata{Id: "postgresql-e00other", ParentId: "project-other", Name: "o"}}
	if err := e.clusters.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	otherBackup := domain.BackupRecord{Backup: &pgpb.Backup{Id: "postgresqlbackup-e00other", SourceClusterId: "postgresql-e00other"}, ProjectID: "project-other"}
	if err := e.backups.Put(ctx, otherBackup); err != nil {
		t.Fatal(err)
	}
	e.backend.mu.Lock()
	e.backend.deleted, e.backend.purgedArchives = nil, nil
	e.backend.mu.Unlock()

	for range 2 { // the second run proves idempotence
		if err := e.svc.PurgeProjects(ctx, []string{projectID}); err != nil {
			t.Fatalf("PurgeProjects: %v", err)
		}
	}
	if !slices.Contains(e.backend.deleted, liveID) {
		t.Errorf("backend cluster %s not deleted: %v", liveID, e.backend.deleted)
	}
	for _, id := range []string{liveID, goneID} {
		if !slices.Contains(e.backend.purgedArchives, id) {
			t.Errorf("archive of %s not purged: %v", id, e.backend.purgedArchives)
		}
	}
	for _, c := range append(slices.Clone(e.backend.deleted), e.backend.purgedArchives...) {
		if c == "postgresql-e00other" {
			t.Errorf("other project's cluster touched in the backend: %s", c)
		}
	}
	if _, err := e.clusters.Get(ctx, liveID); !errs.IsKind(err, errs.KindNotFound) {
		t.Errorf("cluster survived: %v", err)
	}
	if all, _ := e.backups.All(ctx); len(all) != 1 || all[0].ProjectID != "project-other" {
		t.Errorf("backups left = %v, want only the other project's", all)
	}
	if _, err := e.clusters.Get(ctx, "postgresql-e00other"); err != nil {
		t.Errorf("other project's cluster removed: %v", err)
	}
}
