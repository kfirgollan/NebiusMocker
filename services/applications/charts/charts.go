// Package charts embeds the Helm charts that Applications products install
// into a cluster, so that no chart repository is needed at run time.
//
// The KubeRay charts come from https://github.com/ray-project/kuberay-helm
// (Apache-2.0), downloaded from its GitHub releases unmodified.
package charts

import "embed"

// FS holds the chart archives (*.tgz), by file name.
//
//go:embed *.tgz
var FS embed.FS
