package domain_test

import (
	"context"
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/nid"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/domain"
)

// releaseBackend is the fake backend that also installs releases.
type releaseBackend struct {
	*backend
	installed   []peer.K8sRelease
	uninstalled []string
	result      peer.K8sReleaseResult
}

func (b *releaseBackend) InstallRelease(_ context.Context, r peer.K8sRelease) (peer.K8sReleaseResult, error) {
	b.installed = append(b.installed, r)
	return b.result, nil
}

func (b *releaseBackend) UninstallRelease(_ context.Context, clusterID, releaseID string) error {
	b.uninstalled = append(b.uninstalled, clusterID+"/"+releaseID)
	return nil
}

// withReleaseBackend is a Service over e's repositories whose backend installs.
func withReleaseBackend(t *testing.T, e *env, rb *releaseBackend) *domain.Service {
	t.Helper()
	ids, err := nid.NewGenerator(nid.Sequential, "e00", 0)
	if err != nil {
		t.Fatalf("nid.NewGenerator: %v", err)
	}
	svc, err := domain.New(domain.Deps{
		Clusters: e.clusters, NodeGroups: e.groups, Bindings: &fakeBindings{}, Backend: rb,
		Peers: fakePeers{compute: e.compute, vpc: e.vpc, releases: e.releases}, Hierarchy: fakeHierarchy{vpc: e.vpc}, Quota: e.quota,
		Ops: inlineOps{}, IDs: ids, Clock: clock.NewManual(t0),
		Config: domain.Config{ProjectID: projectID, Versions: []string{"1.36"}},
	})
	if err != nil {
		t.Fatalf("domain.New: %v", err)
	}
	return svc
}

func TestInstallWithoutKubernetes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.createCluster(t, "main", "")
	res, err := e.svc.Install(t.Context(), peer.K8sRelease{ID: "applicationrelease-1", ClusterID: c.GetMetadata().GetId()})
	if err != nil || res.Installed || res.Error != "" {
		t.Fatalf("Install = %+v, %v; want inventory only", res, err)
	}
	if err := e.svc.Uninstall(t.Context(), c.GetMetadata().GetId(), "applicationrelease-1"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
}

func TestInstallCluster(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rb := &releaseBackend{backend: e.backend, result: peer.K8sReleaseResult{Installed: true}}
	svc := withReleaseBackend(t, e, rb)
	c := e.createCluster(t, "main", "")
	id := c.GetMetadata().GetId()

	_, err := svc.Install(t.Context(), peer.K8sRelease{ID: "r1", ClusterID: "mk8scluster-missing"})
	if got := errs.KindOf(err); got != errs.KindNotFound {
		t.Errorf("unknown cluster: kind = %v, want not found (%v)", got, err)
	}
	res, err := svc.Install(t.Context(), peer.K8sRelease{ID: "r1", ClusterID: id, Namespace: "ray"})
	if err != nil || !res.Installed {
		t.Fatalf("Install = %+v, %v", res, err)
	}
	if len(rb.installed) != 1 || rb.installed[0].Namespace != "ray" {
		t.Errorf("backend installs = %+v", rb.installed)
	}
	if err := svc.Uninstall(t.Context(), id, "r1"); err != nil || len(rb.uninstalled) != 1 {
		t.Errorf("Uninstall = %v, calls %v", err, rb.uninstalled)
	}
	if err := svc.Uninstall(t.Context(), "mk8scluster-gone", "r1"); err != nil || len(rb.uninstalled) != 1 {
		t.Errorf("Uninstall of a gone cluster = %v, calls %v; want a no-op", err, rb.uninstalled)
	}
}
