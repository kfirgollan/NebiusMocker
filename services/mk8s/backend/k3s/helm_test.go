package k3s

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// helmKube is the fake API server plus a helm-controller: applying a
// HelmChart creates its install Job, deleting it removes the object.
type helmKube struct {
	*fakeKube

	mu      sync.Mutex
	objects map[string]map[string]any
	uids    int
	// outcome is what the install Job of a chart ends as: "ok" (default),
	// "fail" or "hang" (never finishes).
	outcome map[string]string
	// applied and deleted record the HelmChart names in call order.
	applied, deleted []string
	// stuck charts are not removed by DeleteObject.
	stuck map[string]bool
}

func newHelmKube(d *recDocker) *helmKube {
	return &helmKube{fakeKube: newFakeKube(d), objects: map[string]map[string]any{}, outcome: map[string]string{}, stuck: map[string]bool{}}
}

func (k *helmKube) GetObject(_ context.Context, path string) (map[string]any, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if strings.Contains(path, "/helmcharts?") {
		items := []any{}
		for p, o := range k.objects {
			if strings.Contains(p, "/helmcharts/") && strings.Contains(path, "labelSelector=") {
				id := nested[string](o, "metadata", "labels", labelRelease)
				if strings.HasSuffix(path, "="+id) || strings.HasSuffix(path, "%3D"+id) {
					items = append(items, o)
				}
			}
		}
		return map[string]any{"items": items}, nil
	}
	if strings.Contains(path, "/pods?") {
		return map[string]any{"items": []any{map[string]any{"metadata": map[string]any{"name": "helm-pod", "creationTimestamp": "2026-01-01T00:00:00Z"}}}}, nil
	}
	o, ok := k.objects[path]
	if !ok {
		return nil, fmt.Errorf("GET %s: %w", path, errKubeNotFound)
	}
	return o, nil
}

func (k *helmKube) ApplyObject(_ context.Context, path string, obj map[string]any) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	name := nested[string](obj, "metadata", "name")
	k.applied = append(k.applied, name)
	k.objects[path] = obj
	k.uids++
	status := map[string]any{}
	switch k.outcome[name] {
	case "fail":
		status["conditions"] = []any{map[string]any{"type": "Failed", "status": "True", "message": "BackoffLimitExceeded"}}
	case "hang":
	default:
		status["succeeded"] = float64(1)
	}
	k.objects[helmJobPath(name)] = map[string]any{
		"metadata": map[string]any{"uid": fmt.Sprintf("uid-%d", k.uids)}, "status": status,
	}
	return nil
}

func (k *helmKube) DeleteObject(_ context.Context, path string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	name := path[strings.LastIndex(path, "/")+1:]
	k.deleted = append(k.deleted, name)
	if !k.stuck[name] {
		delete(k.objects, path)
		delete(k.objects, helmJobPath(name))
	}
	return nil
}

func (k *helmKube) GetText(context.Context, string) (string, error) {
	return "Error: INSTALLATION FAILED: boom\n", nil
}

func (k *helmKube) chart(name string) map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.objects[helmChartPath(name)]
}

func (k *helmKube) appliedNames() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.applied)
}

func newHelmHarness(t *testing.T) (*harness, *helmKube) {
	t.Helper()
	var hk *helmKube
	h := newHarness(t, func(o *Options) {
		hk = newHelmKube(o.Docker.(*recDocker))
		o.newKube = func(string, adminKubeconfig) (kubeAPI, error) { return hk, nil }
	})
	h.ensureCluster(t, testCluster)
	return h, hk
}

func twoCharts() peer.K8sRelease {
	return peer.K8sRelease{
		ID: "applicationrelease-1", ClusterID: testCluster, Namespace: "ray",
		Charts: []peer.HelmChart{
			{Name: "kuberay-operator", Chart: []byte("operator-tgz")},
			{Name: "ray", Chart: []byte("cluster-tgz"), Values: "head: {}\n", Set: map[string]string{"image.tag": "x"}},
		},
	}
}

func TestInstallReleaseInOrder(t *testing.T) {
	t.Parallel()
	h, k := newHelmHarness(t)
	res, err := h.b.InstallRelease(t.Context(), twoCharts())
	if err != nil || !res.Installed || res.Error != "" {
		t.Fatalf("InstallRelease = %+v, %v", res, err)
	}
	if got := k.appliedNames(); !slices.Equal(got, []string{"kuberay-operator", "ray"}) {
		t.Fatalf("applied = %v, want operator then cluster", got)
	}
	c := k.chart("ray")
	spec := nested[map[string]any](c, "spec")
	if spec["targetNamespace"] != "ray" || spec["createNamespace"] != true || spec["valuesContent"] != "head: {}\n" ||
		nested[string](spec, "set", "image.tag") != "x" || spec["chartContent"] == "" {
		t.Errorf("HelmChart spec = %v", spec)
	}
	if nested[string](c, "metadata", "labels", labelRelease) != "applicationrelease-1" || nested[string](c, "metadata", "annotations", annotationOrder) != "1" {
		t.Errorf("HelmChart metadata = %v", c["metadata"])
	}
}

func TestInstallReleaseIsIdempotentAndUpdates(t *testing.T) {
	t.Parallel()
	h, k := newHelmHarness(t)
	r := twoCharts()
	if _, err := h.b.InstallRelease(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if res, err := h.b.InstallRelease(t.Context(), r); err != nil || res.Error != "" {
		t.Fatalf("second install = %+v, %v", res, err)
	}
	if got := len(k.appliedNames()); got != 2 {
		t.Errorf("an unchanged release applied %d charts, want no new apply", got-2)
	}
	r.Charts[1].Values = "head: {a: 1}\n"
	if res, err := h.b.InstallRelease(t.Context(), r); err != nil || res.Error != "" {
		t.Fatalf("update = %+v, %v", res, err)
	}
	if got := k.appliedNames(); !slices.Equal(got[2:], []string{"ray"}) {
		t.Errorf("update applied %v, want only the changed chart", got[2:])
	}
}

func TestInstallReleaseFailure(t *testing.T) {
	t.Parallel()
	h, k := newHelmHarness(t)
	k.outcome["kuberay-operator"] = "fail"
	res, err := h.b.InstallRelease(t.Context(), twoCharts())
	if err != nil || !res.Installed {
		t.Fatalf("InstallRelease = %+v, %v", res, err)
	}
	for _, want := range []string{"kuberay-operator", "BackoffLimitExceeded", "INSTALLATION FAILED: boom"} {
		if !strings.Contains(res.Error, want) {
			t.Errorf("error %q lacks %q", res.Error, want)
		}
	}
	if got := k.appliedNames(); !slices.Equal(got, []string{"kuberay-operator"}) {
		t.Errorf("applied = %v, want the install to stop at the failed chart", got)
	}
	// A retry of the unchanged release installs again instead of staying failed.
	k.outcome["kuberay-operator"] = "ok"
	res, err = h.b.InstallRelease(t.Context(), twoCharts())
	if err != nil || res.Error != "" {
		t.Fatalf("retry = %+v, %v", res, err)
	}
}

func TestInstallReleaseTimesOut(t *testing.T) {
	t.Parallel()
	h, k := newHelmHarness(t)
	k.outcome["kuberay-operator"] = "hang"
	res, err := h.b.InstallRelease(t.Context(), twoCharts())
	if err != nil || !strings.Contains(res.Error, "did not finish") {
		t.Fatalf("InstallRelease = %+v, %v; want a timeout message", res, err)
	}
}

func TestInstallReleaseRefusesAnotherReleasesChart(t *testing.T) {
	t.Parallel()
	h, _ := newHelmHarness(t)
	if _, err := h.b.InstallRelease(t.Context(), twoCharts()); err != nil {
		t.Fatal(err)
	}
	other := twoCharts()
	other.ID = "applicationrelease-2"
	res, err := h.b.InstallRelease(t.Context(), other)
	if err != nil || !strings.Contains(res.Error, "already installed by release applicationrelease-1") {
		t.Fatalf("InstallRelease = %+v, %v; want the owner named", res, err)
	}
}

func TestInstallReleaseRejectsLongNames(t *testing.T) {
	t.Parallel()
	h, _ := newHelmHarness(t)
	r := twoCharts()
	r.Charts[1].Name = strings.Repeat("a", maxHelmName+1)
	res, err := h.b.InstallRelease(t.Context(), r)
	if err != nil || !strings.Contains(res.Error, "longer than") {
		t.Fatalf("InstallRelease = %+v, %v", res, err)
	}
}

func TestInstallReleaseUnknownCluster(t *testing.T) {
	t.Parallel()
	h, _ := newHelmHarness(t)
	r := twoCharts()
	r.ClusterID = "mk8scluster-gone"
	if _, err := h.b.InstallRelease(t.Context(), r); !errs.IsKind(err, errs.KindNotFound) {
		t.Fatalf("InstallRelease error = %v, want not found", err)
	}
	if err := h.b.UninstallRelease(t.Context(), "mk8scluster-gone", "applicationrelease-1"); err != nil {
		t.Fatalf("UninstallRelease of a gone cluster: %v", err)
	}
}

func TestUninstallRelease(t *testing.T) {
	t.Parallel()
	h, k := newHelmHarness(t)
	if _, err := h.b.InstallRelease(t.Context(), twoCharts()); err != nil {
		t.Fatal(err)
	}
	if err := h.b.UninstallRelease(t.Context(), testCluster, "applicationrelease-1"); err != nil {
		t.Fatalf("UninstallRelease: %v", err)
	}
	if !slices.Equal(k.deleted, []string{"ray", "kuberay-operator"}) {
		t.Errorf("deleted = %v, want the last installed chart first", k.deleted)
	}
	if k.chart("ray") != nil || k.chart("kuberay-operator") != nil {
		t.Error("HelmCharts remain")
	}
	if err := h.b.UninstallRelease(t.Context(), testCluster, "applicationrelease-1"); err != nil {
		t.Errorf("second UninstallRelease: %v", err)
	}
}

func TestUninstallReleaseTimesOut(t *testing.T) {
	t.Parallel()
	h, k := newHelmHarness(t)
	if _, err := h.b.InstallRelease(t.Context(), twoCharts()); err != nil {
		t.Fatal(err)
	}
	k.stuck["ray"] = true
	err := h.b.UninstallRelease(t.Context(), testCluster, "applicationrelease-1")
	if err == nil || !strings.Contains(err.Error(), "was not removed") {
		t.Fatalf("UninstallRelease = %v, want a timeout", err)
	}
}
