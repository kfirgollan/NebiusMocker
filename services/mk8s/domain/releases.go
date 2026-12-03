package domain

import (
	"context"
	"fmt"

	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

var _ peer.K8sReleaseInstaller = (*Service)(nil)

// Install implements peer.K8sReleaseInstaller: it installs the release's Helm
// charts into the cluster through the backend. The cluster must exist and be
// RUNNING. A backend without Kubernetes (mock) installs nothing and reports
// Installed=false. The call may block while Helm works, so it takes no lock.
func (s *Service) Install(ctx context.Context, r peer.K8sRelease) (peer.K8sReleaseResult, error) {
	c, err := s.d.Clusters.Get(ctx, r.ClusterID)
	if err != nil {
		return peer.K8sReleaseResult{}, err
	}
	if st := c.GetStatus().GetState(); st != mk8spb.ClusterStatus_RUNNING {
		return peer.K8sReleaseResult{}, errs.BadState(r.ClusterID, fmt.Sprintf("cluster %s is %s, not RUNNING", r.ClusterID, st))
	}
	rb, ok := s.d.Backend.(ReleaseBackend)
	if !ok {
		return peer.K8sReleaseResult{}, nil
	}
	return rb.InstallRelease(ctx, r)
}

// Uninstall implements peer.K8sReleaseInstaller: it removes what Install put
// into the cluster. A cluster that is gone has nothing left to remove.
func (s *Service) Uninstall(ctx context.Context, clusterID, releaseID string) error {
	if _, err := s.d.Clusters.Get(ctx, clusterID); err != nil {
		if errs.IsKind(err, errs.KindNotFound) {
			return nil
		}
		return err
	}
	rb, ok := s.d.Backend.(ReleaseBackend)
	if !ok {
		return nil
	}
	return rb.UninstallRelease(ctx, clusterID, releaseID)
}
