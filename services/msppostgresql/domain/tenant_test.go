package domain_test

import (
	"errors"
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/services/msppostgresql/domain"
)

// TestRestoreForeignTenantBackup: restoring from a backup of another tenant is
// answered exactly like restoring from a missing backup, and creates nothing.
func TestRestoreForeignTenantBackup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	src := e.create(t, "main", nil)
	srcID := src.GetMetadata().GetId()
	auto := e.backupsOf(t, srcID)[0]
	// The backup now lives in a project of another tenant.
	rec := auto
	rec.ProjectID = foreignProjectID
	if err := e.backups.Put(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	before := len(e.clusters.items)

	restore := func(backupID string) error {
		op, err := e.svc.RestoreCluster(t.Context(), domain.RestoreClusterCmd{
			Metadata: &commonpb.ResourceMetadata{ParentId: projectID, Name: "restored"}, Spec: validSpec(),
			SourceClusterID: srcID, BackupID: backupID,
		})
		if err != nil {
			return err
		}
		return op.Err
	}
	err := restore(auto.Backup.GetId())
	e1, ok := errors.AsType[*errs.Error](err)
	if !ok || e1.Kind != errs.KindNotFound || e1.ResourceID != auto.Backup.GetId() {
		t.Fatalf("restore from a foreign backup = %v, want NotFound(%s)", err, auto.Backup.GetId())
	}
	missing := restore("postgresqlbackup-e00x")
	e2, _ := errors.AsType[*errs.Error](missing)
	if e2 == nil || e1.Message != e2.Message || e1.Kind != e2.Kind {
		t.Errorf("foreign = %v, missing = %v, want the same answer", err, missing)
	}
	if n := len(e.clusters.items); n != before {
		t.Errorf("clusters = %d, want %d: nothing created", n, before)
	}
}
