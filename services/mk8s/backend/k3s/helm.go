package k3s

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/domain"
)

// Applications releases are installed with k3s's built-in helm-controller: a
// helm.cattle.io/v1 HelmChart object in kube-system makes it run a
// helm-install-<name> Job, and deleting the object runs a helm-delete-<name>
// Job. The HelmChart's name is the Helm release name.
const (
	helmNamespace = "kube-system"
	// labelRelease marks the HelmCharts of one Applications release.
	labelRelease = "nebius-mocker/release"
	// annotationOrder is the position of the chart in its release.
	annotationOrder = "nebius-mocker/order"
	// helmBackOffLimit is how many times the install Job's pod may fail
	// before the Job (and so the chart) is failed; helm-controller's own
	// default is 1000.
	helmBackOffLimit = 3
	// helmTimeout bounds the wait for one chart to install or be removed
	// (image pulls of the Helm Job and of the chart's own pods may be slow).
	helmTimeout = 10 * time.Minute
	// maxHelmName is the longest chart (Helm release) name: the Job
	// "helm-install-<name>" is labeled with its name, at most 63 characters.
	maxHelmName = 50
)

var _ domain.ReleaseBackend = (*Backend)(nil)

// objectKube is what release installs ask of a cluster's API server beyond
// kubeAPI: generic objects by API path.
type objectKube interface {
	kubeAPI
	// GetObject reads the object or list at path; errKubeNotFound if missing.
	GetObject(ctx context.Context, path string) (map[string]any, error)
	// ApplyObject creates or updates the object at path (server-side apply).
	ApplyObject(ctx context.Context, path string, obj map[string]any) error
	// DeleteObject deletes the object at path; a missing one is not an error.
	DeleteObject(ctx context.Context, path string) error
	// GetText reads a plain-text subresource (pod logs).
	GetText(ctx context.Context, path string) (string, error)
}

func helmChartPath(name string) string {
	return "/apis/helm.cattle.io/v1/namespaces/" + helmNamespace + "/helmcharts/" + url.PathEscape(name)
}

func helmJobPath(name string) string {
	return "/apis/batch/v1/namespaces/" + helmNamespace + "/jobs/helm-install-" + url.PathEscape(name)
}

// releaseKube returns the cluster's API client for release work.
func (b *Backend) releaseKube(clusterID string) (objectKube, error) {
	st, ok := b.cluster(clusterID)
	if !ok {
		return nil, errs.NotFound(clusterID)
	}
	k, ok := st.kube.(objectKube)
	if !ok {
		return nil, fmt.Errorf("k3s cluster %s: the Kubernetes client cannot install releases", clusterID)
	}
	return retryKube{objectKube: k, b: b}, nil
}

// retryKube retries the calls of release work that fail for a reason other
// than "not found" (the API server restarts while a cluster settles: right
// after its nodes join, connections are refused for a moment) until
// retryWindow passes, on the backend clock.
type retryKube struct {
	objectKube
	b *Backend
}

const retryWindow = 2 * time.Minute

func retry[T any](ctx context.Context, b *Backend, call func() (T, error)) (T, error) {
	deadline := b.clk.Now().Add(retryWindow)
	for {
		v, err := call()
		if err == nil || errors.Is(err, errKubeNotFound) || !b.clk.Now().Before(deadline) {
			return v, err
		}
		if serr := b.sleep(ctx, b.poll); serr != nil {
			return v, serr
		}
	}
}

func (r retryKube) GetObject(ctx context.Context, path string) (map[string]any, error) {
	return retry(ctx, r.b, func() (map[string]any, error) { return r.objectKube.GetObject(ctx, path) })
}

func (r retryKube) ApplyObject(ctx context.Context, path string, obj map[string]any) error {
	_, err := retry(ctx, r.b, func() (struct{}, error) { return struct{}{}, r.objectKube.ApplyObject(ctx, path, obj) })
	return err
}

func (r retryKube) DeleteObject(ctx context.Context, path string) error {
	_, err := retry(ctx, r.b, func() (struct{}, error) { return struct{}{}, r.objectKube.DeleteObject(ctx, path) })
	return err
}

// InstallRelease implements domain.ReleaseBackend: one HelmChart per chart,
// each installed and waited for before the next.
func (b *Backend) InstallRelease(ctx context.Context, r peer.K8sRelease) (peer.K8sReleaseResult, error) {
	k, err := b.releaseKube(r.ClusterID)
	if err != nil {
		return peer.K8sReleaseResult{}, err
	}
	for i, c := range r.Charts {
		if len(c.Name) > maxHelmName {
			return peer.K8sReleaseResult{Installed: true, Error: fmt.Sprintf("chart name %q is longer than %d characters", c.Name, maxHelmName)}, nil
		}
		msg, err := b.installChart(ctx, k, r, i, c)
		if err != nil {
			return peer.K8sReleaseResult{}, err
		}
		if msg != "" {
			b.log.WarnContext(ctx, "mk8s k3s: release install failed", "cluster", r.ClusterID, "release", r.ID, "chart", c.Name, "error", msg)
			return peer.K8sReleaseResult{Installed: true, Error: fmt.Sprintf("chart %s: %s", c.Name, msg)}, nil
		}
	}
	return peer.K8sReleaseResult{Installed: true}, nil
}

// installChart applies one HelmChart and waits for its install Job. It
// returns Helm's failure message, "" on success.
func (b *Backend) installChart(ctx context.Context, k objectKube, r peer.K8sRelease, order int, c peer.HelmChart) (string, error) {
	path, want := helmChartPath(c.Name), helmChartObject(r, order, c)
	have, err := k.GetObject(ctx, path)
	switch {
	case errors.Is(err, errKubeNotFound):
		have = nil
	case err != nil:
		return "", err
	}
	if have != nil {
		if owner := nested[string](have, "metadata", "labels", labelRelease); owner != r.ID {
			return "a Helm release named " + c.Name + " is already installed by " + ownerName(owner), nil
		}
	}
	oldUID := ""
	job, err := k.GetObject(ctx, helmJobPath(c.Name))
	switch {
	case err == nil:
		oldUID = nested[string](job, "metadata", "uid")
		if have != nil && sameChart(have, want) {
			switch outcome, _ := jobOutcome(job); outcome {
			case jobSucceeded:
				return "", nil // nothing changed since the last install
			case jobFailed:
				// helm-controller does not retry a failed Job of an unchanged chart.
				if err := b.removeChart(ctx, k, c.Name); err != nil {
					return "", err
				}
				oldUID = ""
			case jobRunning:
			}
		}
	case !errors.Is(err, errKubeNotFound):
		return "", err
	}
	if err := k.ApplyObject(ctx, path, want); err != nil {
		return "", fmt.Errorf("apply HelmChart %s: %w", c.Name, err)
	}
	return b.waitInstall(ctx, k, c.Name, oldUID)
}

func ownerName(owner string) string {
	if owner == "" {
		return "something else"
	}
	return "release " + owner
}

// waitInstall polls the install Job of a chart until it succeeded or failed;
// a Job whose UID is oldUID is the previous install's, not this one.
func (b *Backend) waitInstall(ctx context.Context, k objectKube, name, oldUID string) (string, error) {
	deadline := b.clk.Now().Add(helmTimeout)
	for {
		job, err := k.GetObject(ctx, helmJobPath(name))
		switch {
		case errors.Is(err, errKubeNotFound):
		case err != nil:
			return "", err
		case oldUID == "" || nested[string](job, "metadata", "uid") != oldUID:
			switch outcome, msg := jobOutcome(job); outcome {
			case jobSucceeded:
				return "", nil
			case jobFailed:
				return strings.TrimSpace(msg + "; " + b.jobLogs(ctx, k, "install", name)), nil
			case jobRunning:
			}
		}
		if !b.clk.Now().Before(deadline) {
			return fmt.Sprintf("helm did not finish within %s", helmTimeout), nil
		}
		if err := b.sleep(ctx, b.poll); err != nil {
			return "", err
		}
	}
}

type jobResult int

const (
	jobRunning jobResult = iota
	jobSucceeded
	jobFailed
)

// jobOutcome reads a Job's status: succeeded, failed (with the condition's
// message), or still running.
func jobOutcome(job map[string]any) (result jobResult, message string) {
	if nested[float64](job, "status", "succeeded") >= 1 {
		return jobSucceeded, ""
	}
	for _, c := range nested[[]any](job, "status", "conditions") {
		m, _ := c.(map[string]any)
		if m["type"] == "Failed" && m["status"] == "True" {
			msg, _ := m["message"].(string)
			return jobFailed, "helm job failed: " + msg
		}
	}
	return jobRunning, ""
}

// jobLogs returns the last log lines of the Job's newest pod (Helm's own
// error), "" when they cannot be read.
func (b *Backend) jobLogs(ctx context.Context, k objectKube, kind, name string) string {
	q := url.Values{"labelSelector": {"job-name=helm-" + kind + "-" + name}}
	pods, err := k.GetObject(ctx, "/api/v1/namespaces/"+helmNamespace+"/pods?"+q.Encode())
	if err != nil {
		b.log.WarnContext(ctx, "mk8s k3s: list helm job pods", "job", name, "error", err)
		return ""
	}
	items, _ := pods["items"].([]any)
	var newest, newestAt string
	for _, it := range items {
		m, _ := it.(map[string]any)
		n, at := nested[string](m, "metadata", "name"), nested[string](m, "metadata", "creationTimestamp")
		if newest == "" || at > newestAt {
			newest, newestAt = n, at
		}
	}
	if newest == "" {
		return "no pod of the job is left; events: " + b.jobEvents(ctx, k, kind, name)
	}
	logs, err := k.GetText(ctx, "/api/v1/namespaces/"+helmNamespace+"/pods/"+url.PathEscape(newest)+"/log?tailLines=15")
	if err != nil {
		b.log.WarnContext(ctx, "mk8s k3s: read helm job logs", "pod", newest, "error", err)
		return ""
	}
	return "last helm log lines: " + strings.TrimSpace(logs)
}

// helmChartObject is the HelmChart that installs c for the release.
func helmChartObject(r peer.K8sRelease, order int, c peer.HelmChart) map[string]any {
	spec := map[string]any{
		"chartContent":    base64.StdEncoding.EncodeToString(c.Chart),
		"targetNamespace": r.Namespace,
		"createNamespace": true,
		"backOffLimit":    helmBackOffLimit,
	}
	if c.Values != "" {
		spec["valuesContent"] = c.Values
	}
	if len(c.Set) > 0 {
		set := make(map[string]any, len(c.Set))
		for k, v := range c.Set {
			set[k] = v
		}
		spec["set"] = set
	}
	return map[string]any{
		"apiVersion": "helm.cattle.io/v1", "kind": "HelmChart",
		"metadata": map[string]any{
			"name": c.Name, "namespace": helmNamespace,
			"labels":      map[string]any{labelRelease: r.ID},
			"annotations": map[string]any{annotationOrder: strconv.Itoa(order)},
		},
		"spec": spec,
	}
}

// sameChart reports whether the stored HelmChart already has the spec fields
// we manage.
func sameChart(have, want map[string]any) bool {
	for _, f := range []string{"chartContent", "targetNamespace", "valuesContent"} {
		if nested[string](have, "spec", f) != nested[string](want, "spec", f) {
			return false
		}
	}
	return reflect.DeepEqual(setOf(have), setOf(want))
}

// setOf is spec.set with every value as a string (nil when empty).
func setOf(obj map[string]any) map[string]string {
	m := nested[map[string]any](obj, "spec", "set")
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = fmt.Sprint(v)
	}
	return out
}

// nested reads a typed value at a path of keys; the zero value if absent or
// of another type.
func nested[T any](obj map[string]any, keys ...string) T {
	var zero T
	var cur any = obj
	for _, key := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return zero
		}
		cur = m[key]
	}
	v, _ := cur.(T)
	return v
}

// UninstallRelease implements domain.ReleaseBackend: it deletes the
// release's HelmCharts, last installed first (the operator goes after the
// custom resources it finalizes), and waits for helm-controller's delete Jobs.
func (b *Backend) UninstallRelease(ctx context.Context, clusterID, releaseID string) error {
	k, err := b.releaseKube(clusterID)
	if err != nil {
		if errs.IsKind(err, errs.KindNotFound) {
			return nil
		}
		return err
	}
	q := url.Values{"labelSelector": {labelRelease + "=" + releaseID}}
	list, err := k.GetObject(ctx, "/apis/helm.cattle.io/v1/namespaces/"+helmNamespace+"/helmcharts?"+q.Encode())
	if err != nil {
		return fmt.Errorf("list the HelmCharts of release %s: %w", releaseID, err)
	}
	type chart struct {
		name  string
		order int
	}
	var charts []chart
	items, _ := list["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		n, _ := strconv.Atoi(nested[string](m, "metadata", "annotations", annotationOrder))
		charts = append(charts, chart{nested[string](m, "metadata", "name"), n})
	}
	slices.SortFunc(charts, func(a, c chart) int { return c.order - a.order })
	for _, c := range charts {
		if err := b.removeChart(ctx, k, c.name); err != nil {
			return err
		}
	}
	return nil
}

// removeChart deletes a HelmChart and waits until helm-controller's delete
// Job finished and the object is gone.
func (b *Backend) removeChart(ctx context.Context, k objectKube, name string) error {
	if err := k.DeleteObject(ctx, helmChartPath(name)); err != nil {
		return fmt.Errorf("delete HelmChart %s: %w", name, err)
	}
	deadline := b.clk.Now().Add(helmTimeout)
	for {
		_, err := k.GetObject(ctx, helmChartPath(name))
		if errors.Is(err, errKubeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !b.clk.Now().Before(deadline) {
			return fmt.Errorf("HelmChart %s was not removed within %s: %s", name, helmTimeout, b.jobLogs(ctx, k, "delete", name))
		}
		if err := b.sleep(ctx, b.poll); err != nil {
			return err
		}
	}
}

// jobEvents returns the messages of the events about the Job.
func (b *Backend) jobEvents(ctx context.Context, k objectKube, kind, name string) string {
	q := url.Values{"fieldSelector": {"involvedObject.name=helm-" + kind + "-" + name}}
	list, err := k.GetObject(ctx, "/api/v1/namespaces/"+helmNamespace+"/events?"+q.Encode())
	if err != nil {
		b.log.WarnContext(ctx, "mk8s k3s: list helm job events", "job", name, "error", err)
		return ""
	}
	var msgs []string
	items, _ := list["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		msgs = append(msgs, nested[string](m, "reason")+": "+nested[string](m, "message"))
	}
	return strings.Join(msgs, "; ")
}
