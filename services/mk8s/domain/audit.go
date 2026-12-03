package domain

import (
	"context"

	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"
)

// Audit logs (spec.control_plane.audit_logs): the cluster's API server
// pushes its audit events into the project's Logging bucket
// sp_mk8s_audit_logs (docs.nebius.com/kubernetes/logs), through the mk8s
// audit webhook (services/mk8s/api.AuditWebhook).

// checkAuditLogs rejects audit logs when there is nowhere to write them.
func (s *Service) checkAuditLogs(cp *mk8spb.ControlPlaneSpec) error {
	if cp.GetAuditLogs() == nil {
		return nil
	}
	if _, ok := s.d.Peers.Logs(); !ok {
		return notEnabled("spec.control_plane.audit_logs", "logging")
	}
	return nil
}

// AuditTarget returns the project of a cluster whose audit logs are on and
// which is not being deleted; ok is false otherwise.
func (s *Service) AuditTarget(ctx context.Context, clusterID string) (string, bool) {
	c, err := s.d.Clusters.Get(ctx, clusterID)
	if err != nil || c.GetSpec().GetControlPlane().GetAuditLogs() == nil ||
		c.GetStatus().GetState() == mk8spb.ClusterStatus_DELETING {
		return "", false
	}
	return c.GetMetadata().GetParentId(), true
}
