package domain

import (
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/services/applications/charts"
)

// maxChartAppName is the longest spec.application_name of a product that
// installs charts: the chart's Helm release is named after it, and the k3s
// Helm Job derived from that name must fit a 63-character label.
const maxChartAppName = 50

// productChart is one chart a product installs.
type productChart struct {
	// File is the archive in the charts package.
	File string
	// Release is the Helm release name; "" takes spec.application_name.
	Release string
	// TakesValues routes spec.values and spec.set to this chart.
	TakesValues bool
}

// rayCluster is what nebius/ray-cluster installs *(mock)*: the KubeRay
// operator (Helm release "kuberay-operator": one operator per cluster, its
// CRDs and cluster roles are cluster-wide), then a RayCluster named after
// the application.
var rayCluster = []productChart{
	{File: "kuberay-operator-1.8.0.tgz", Release: "kuberay-operator"},
	{File: "ray-cluster-1.8.0.tgz", TakesValues: true},
}

// productCharts maps a product slug to the charts it installs. Products
// absent from it are inventory only.
var productCharts = map[string][]productChart{
	"nebius/ray-cluster": rayCluster,
	"nebius/kuberay":     rayCluster, // deprecated mock alias
}

// buildRelease is what the installer is asked to install for r; ok is false
// when the product installs nothing.
func buildRelease(id, clusterID, namespace, appName, slug, values string, set map[string]string) (rel peer.K8sRelease, ok bool, err error) {
	defs := productCharts[slug]
	if len(defs) == 0 {
		return peer.K8sRelease{}, false, nil
	}
	rel = peer.K8sRelease{ID: id, ClusterID: clusterID, Namespace: namespace}
	for _, d := range defs {
		data, err := charts.FS.ReadFile(d.File)
		if err != nil {
			return peer.K8sRelease{}, false, fmt.Errorf("embedded chart %s: %w", d.File, err)
		}
		c := peer.HelmChart{Name: d.Release, Chart: data}
		if c.Name == "" {
			c.Name = appName
		}
		if d.TakesValues {
			c.Values, c.Set = values, set
		}
		rel.Charts = append(rel.Charts, c)
	}
	return rel, true, nil
}
