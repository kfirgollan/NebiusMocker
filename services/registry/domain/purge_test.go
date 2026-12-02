package domain

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	registrypb "github.com/nebius/gosdk/proto/nebius/registry/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

func TestPurgeProjects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	a := e.create(t, "a")
	// A registry of another project, seeded directly.
	other := &registrypb.Registry{Metadata: &commonpb.ResourceMetadata{Id: "registry-e00other", ParentId: "project-other", Name: "o"}}
	if err := e.regs.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := e.backend.EnsureNamespace(ctx, Namespace("registry-e00other")); err != nil {
		t.Fatal(err)
	}
	if err := e.index.Assign(ctx, "artifact-1", ArtifactRef{RegistryID: a.GetMetadata().GetId(), Repository: "app", Digest: "sha256:1"}); err != nil {
		t.Fatal(err)
	}
	if err := e.index.Assign(ctx, "artifact-2", ArtifactRef{RegistryID: "registry-e00other", Repository: "app", Digest: "sha256:1"}); err != nil {
		t.Fatal(err)
	}

	for range 2 { // the second run proves idempotence
		if err := e.registry.PurgeProjects(ctx, []string{testProject}); err != nil {
			t.Fatalf("PurgeProjects: %v", err)
		}
	}
	if _, err := e.regs.Get(ctx, a.GetMetadata().GetId()); !errs.IsKind(err, errs.KindNotFound) {
		t.Errorf("purged registry still there: %v", err)
	}
	if e.backend.has(Namespace(a.GetMetadata().GetId())) {
		t.Error("backend namespace of purged registry not deleted")
	}
	if _, err := e.index.Get(ctx, "artifact-1"); !errs.IsKind(err, errs.KindNotFound) {
		t.Errorf("artifact index entry survived: %v", err)
	}
	if _, err := e.regs.Get(ctx, "registry-e00other"); err != nil {
		t.Errorf("other project's registry touched: %v", err)
	}
	if !e.backend.has(Namespace("registry-e00other")) {
		t.Error("other project's namespace deleted")
	}
	if _, err := e.index.Get(ctx, "artifact-2"); err != nil {
		t.Errorf("other project's artifact index entry touched: %v", err)
	}
}

func TestPurgeProjectsToleratesGoneNamespace(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.create(t, "a")
	delete(e.backend.ns, Namespace(a.GetMetadata().GetId()))
	if err := e.registry.PurgeProjects(t.Context(), []string{testProject}); err != nil {
		t.Fatalf("PurgeProjects with missing namespace: %v", err)
	}
}
