package domain_test

import (
	"slices"
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	mlflowpb "github.com/nebius/gosdk/proto/nebius/msp/mlflow/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

func TestPurgeProjectsDeletesBackendClustersOfThoseProjectsOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	a := e.create(t, "a", validSpec())
	id := a.GetMetadata().GetId()
	other := &mlflowpb.Cluster{Metadata: &commonpb.ResourceMetadata{Id: "mlflowcluster-e00other", ParentId: "project-other", Name: "o"}}
	if err := e.clusters.Create(ctx, other); err != nil {
		t.Fatal(err)
	}

	for range 2 { // the second run proves idempotence
		if err := e.svc.PurgeProjects(ctx, []string{projectID}); err != nil {
			t.Fatalf("PurgeProjects: %v", err)
		}
	}
	if !slices.Contains(e.backend.deleted, id) {
		t.Errorf("backend cluster %s not deleted: %v", id, e.backend.deleted)
	}
	if slices.Contains(e.backend.deleted, "mlflowcluster-e00other") {
		t.Error("other project's cluster deleted in the backend")
	}
	if _, err := e.clusters.Get(ctx, id); !errs.IsKind(err, errs.KindNotFound) {
		t.Errorf("cluster survived: %v", err)
	}
	if _, err := e.internal.Get(ctx, id); !errs.IsKind(err, errs.KindNotFound) {
		t.Errorf("internals survived: %v", err)
	}
	if len(e.peers.keys.live) != 0 {
		t.Errorf("access keys left: %v", e.peers.keys.live)
	}
	if _, err := e.clusters.Get(ctx, "mlflowcluster-e00other"); err != nil {
		t.Errorf("other project's cluster removed: %v", err)
	}
}
