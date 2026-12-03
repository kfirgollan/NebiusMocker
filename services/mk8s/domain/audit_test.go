package domain_test

import (
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/domain"
)

func auditSpec() *mk8spb.ClusterSpec {
	return &mk8spb.ClusterSpec{ControlPlane: &mk8spb.ControlPlaneSpec{
		Endpoints: &mk8spb.ControlPlaneEndpointsSpec{PublicEndpoint: &mk8spb.PublicEndpointSpec{}},
		AuditLogs: &mk8spb.AuditLogsSpec{},
	}}
}

func TestAuditLogs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := done(t)(e.svc.CreateCluster(t.Context(), domain.CreateClusterCmd{
		Metadata: &commonpb.ResourceMetadata{ParentId: projectID, Name: "audited"}, Spec: auditSpec(),
	}))
	if project, ok := e.svc.AuditTarget(t.Context(), id); !ok || project != projectID {
		t.Errorf("AuditTarget = %q, %v; want %s, true", project, ok, projectID)
	}
	plain := done(t)(e.svc.CreateCluster(t.Context(), domain.CreateClusterCmd{
		Metadata: &commonpb.ResourceMetadata{ParentId: projectID, Name: "plain"},
		Spec:     &mk8spb.ClusterSpec{ControlPlane: &mk8spb.ControlPlaneSpec{}},
	}))
	if _, ok := e.svc.AuditTarget(t.Context(), plain); ok {
		t.Error("AuditTarget is ok for a cluster without audit logs")
	}
	if _, ok := e.svc.AuditTarget(t.Context(), "mk8scluster-e00missing"); ok {
		t.Error("AuditTarget is ok for a missing cluster")
	}
}

func TestAuditLogsNeedLogging(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, fakePeers{noLogs: true})
	_, err := e.svc.CreateCluster(t.Context(), domain.CreateClusterCmd{
		Metadata: &commonpb.ResourceMetadata{ParentId: projectID, Name: "audited"}, Spec: auditSpec(),
	})
	assertErr(t, err, errs.KindBadRequest, "spec.control_plane.audit_logs")
}
