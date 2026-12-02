package domain_test

import (
	"slices"
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"
)

func TestPurgeProjectsDeletesBackendClustersOfThoseProjectsOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	a := e.createCluster(t, "a", "")
	b := e.createCluster(t, "b", "")
	other := &mk8spb.Cluster{Metadata: &commonpb.ResourceMetadata{Id: "mk8scluster-e00other", ParentId: otherProjectID, Name: "o"}}
	if err := e.clusters.Create(ctx, other); err != nil {
		t.Fatal(err)
	}

	for range 2 { // the second run proves idempotence
		if err := e.svc.PurgeProjects(ctx, []string{projectID}); err != nil {
			t.Fatalf("PurgeProjects: %v", err)
		}
	}
	for _, id := range []string{a.GetMetadata().GetId(), b.GetMetadata().GetId()} {
		if !slices.Contains(e.backend.deleted, id) {
			t.Errorf("backend cluster %s not deleted (deleted: %v)", id, e.backend.deleted)
		}
	}
	if slices.Contains(e.backend.deleted, "mk8scluster-e00other") {
		t.Error("other project's cluster deleted in the backend")
	}
	if got := e.clusters.len(); got != 1 {
		t.Errorf("clusters left = %d, want only the other project's", got)
	}
}
