package domain_test

import (
	"strings"
	"testing"

	applicationsv1alpha1pb "github.com/nebius/gosdk/proto/nebius/applications/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

func raySpec(product string) *applicationsv1alpha1pb.K8SReleaseSpec {
	sp := spec()
	sp.ProductSlug, sp.Namespace, sp.ApplicationName = product, "ray", "ray"
	return sp
}

func TestRayClusterInstallsBothCharts(t *testing.T) {
	t.Parallel()
	for _, product := range []string{"nebius/ray-cluster", "nebius/kuberay"} {
		t.Run(product, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			id := e.newRelease(t, raySpec(product))
			e.ops.finish()
			if len(e.installer.installs) != 1 {
				t.Fatalf("installs = %d, want 1", len(e.installer.installs))
			}
			r := e.installer.installs[0]
			if r.ID != id || r.ClusterID != runningID || r.Namespace != "ray" || len(r.Charts) != 2 {
				t.Fatalf("install = %+v", r)
			}
			op, cl := r.Charts[0], r.Charts[1]
			if op.Name != "kuberay-operator" || cl.Name != "ray" || len(op.Chart) == 0 || len(cl.Chart) == 0 {
				t.Errorf("charts = %q %q", op.Name, cl.Name)
			}
			if op.Values != "" || len(op.Set) != 0 || cl.Values != "replicas: 2\n" || cl.Set["image.tag"] != "v1" {
				t.Errorf("values go to the ray-cluster chart only: operator %q %v, cluster %q %v", op.Values, op.Set, cl.Values, cl.Set)
			}
			if got := e.state(t, id); got != applicationsv1alpha1pb.K8SReleaseStatus_DEPLOYED {
				t.Errorf("state = %v, want DEPLOYED", got)
			}
		})
	}
}

func TestInstallFailureFailsTheRelease(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.installer.result = peer.K8sReleaseResult{Installed: true, Error: "chart ray: INSTALLATION FAILED: boom"}
	op, err := e.create(t.Context(), raySpec("nebius/ray-cluster"))
	if err != nil {
		t.Fatal(err)
	}
	e.ops.finish()
	wantKind(t, "operation", op.Err, errs.KindBadState)
	r, err := e.svc.Get(t.Context(), op.ResourceID)
	if err != nil {
		t.Fatal(err)
	}
	if r.GetStatus().GetState() != applicationsv1alpha1pb.K8SReleaseStatus_FAILED || !strings.Contains(r.GetStatus().GetErrorMessage(), "boom") {
		t.Errorf("status = %v, want FAILED with Helm's message", r.GetStatus())
	}
}

func TestInstallerErrorFailsTheRelease(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.installer.installErr = errs.NotFound(runningID)
	op, err := e.create(t.Context(), raySpec("nebius/ray-cluster"))
	if err != nil {
		t.Fatal(err)
	}
	e.ops.finish()
	if op.Err == nil {
		t.Fatal("operation succeeded")
	}
	if got := e.state(t, op.ResourceID); got != applicationsv1alpha1pb.K8SReleaseStatus_FAILED {
		t.Errorf("state = %v, want FAILED", got)
	}
}

func TestNoKubernetesIsInventoryOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.installer.result = peer.K8sReleaseResult{} // Installed=false: the mock backend
	id := e.newRelease(t, raySpec("nebius/ray-cluster"))
	e.ops.finish()
	if got := e.state(t, id); got != applicationsv1alpha1pb.K8SReleaseStatus_DEPLOYED {
		t.Errorf("state = %v, want DEPLOYED", got)
	}
}

func TestProductWithoutChartsInstallsNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.newRelease(t, spec()) // nebius/mlflow
	e.ops.finish()
	if _, err := e.svc.Delete(t.Context(), id, nil); err != nil {
		t.Fatal(err)
	}
	e.ops.finish()
	if len(e.installer.installs) != 0 || len(e.installer.uninstalls) != 0 {
		t.Errorf("installer called: %v %v", e.installer.installs, e.installer.uninstalls)
	}
}

func TestDeleteUninstalls(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.newRelease(t, raySpec("nebius/ray-cluster"))
	e.ops.finish()
	if _, err := e.svc.Delete(t.Context(), id, nil); err != nil {
		t.Fatal(err)
	}
	e.ops.finish()
	if want := runningID + "/" + id; len(e.installer.uninstalls) != 1 || e.installer.uninstalls[0] != want {
		t.Errorf("uninstalls = %v, want [%s]", e.installer.uninstalls, want)
	}
}

func TestClusterDeleteDoesNotUninstall(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.installer.uninstallEr = errs.NotFound(runningID)
	id := e.newRelease(t, raySpec("nebius/ray-cluster"))
	e.ops.finish()
	if err := e.svc.DeleteClusterReleases(t.Context(), runningID); err != nil {
		t.Fatalf("DeleteClusterReleases: %v", err)
	}
	if _, err := e.svc.Get(t.Context(), id); !errs.IsKind(err, errs.KindNotFound) || len(e.installer.uninstalls) != 0 {
		t.Errorf("release kept or uninstalled: %v %v", err, e.installer.uninstalls)
	}
}

func TestChartProductNames(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, name := range []string{strings.Repeat("a", 51), "kuberay-operator"} {
		sp := raySpec("nebius/ray-cluster")
		sp.ApplicationName = name
		_, err := e.create(t.Context(), sp)
		wantKind(t, "application_name "+name, err, errs.KindBadRequest)
	}
}
