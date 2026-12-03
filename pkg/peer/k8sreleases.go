package peer

import "context"

// K8sReleaseInstallerKey is the capability provided by the mk8s module:
// installing Helm charts into an mk8s cluster's Kubernetes (Applications
// K8s releases). Only a backend that runs Kubernetes (k3s) installs; with the
// mock backend Install reports Installed=false and nothing happens.
var K8sReleaseInstallerKey = NewKey[K8sReleaseInstaller]("mk8s.release-installer")

// K8sReleaseInstaller installs, upgrades and removes Helm releases in a
// cluster. It is an internal call: the caller authorizes its own request.
// Methods are idempotent and may block while Kubernetes works; they return
// when ctx is done. Errors are pkg/errs kinds.
type K8sReleaseInstaller interface {
	// Install installs or upgrades every chart of r into r.ClusterID, in
	// order, and waits until Helm finished (or failed). A cluster that does
	// not exist is errs.NotFound.
	Install(ctx context.Context, r K8sRelease) (K8sReleaseResult, error)
	// Uninstall removes the release's charts (by K8sRelease.ID); a release
	// that is not installed, or a cluster that is gone, is not an error.
	Uninstall(ctx context.Context, clusterID, releaseID string) error
}

// K8sRelease is what to install for one Applications release.
type K8sRelease struct {
	// ID is the release NID; the installed objects are keyed by it.
	ID        string
	ClusterID string
	// Namespace is spec.namespace, the target namespace of every chart.
	Namespace string
	// Charts are installed in order (e.g. an operator, then its custom
	// resources).
	Charts []HelmChart
}

// HelmChart is one Helm chart of a release.
type HelmChart struct {
	// Name is the Helm release name, unique in the namespace.
	Name string
	// Chart is the packaged chart (.tgz).
	Chart []byte
	// Values is a values.yaml document (spec.values); "" for none.
	Values string
	// Set are --set overrides (spec.set).
	Set map[string]string
}

// K8sReleaseResult reports the outcome of Install.
type K8sReleaseResult struct {
	// Installed is false when the backend runs no Kubernetes (mock): the
	// release is inventory only.
	Installed bool
	// Error is Helm's failure message ("" on success): the release becomes
	// FAILED with it in status.error_message.
	Error string
}
