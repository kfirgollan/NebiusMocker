package domain_test

import (
	"errors"
	"testing"

	mlflowpb "github.com/nebius/gosdk/proto/nebius/msp/mlflow/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// TestCreateForeignTenantRefs: a service account or network of another tenant
// is answered exactly like a missing one (NotFound on the ID), not with a
// project mismatch that would reveal where it lives, and creates nothing.
func TestCreateForeignTenantRefs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*mlflowpb.ClusterSpec)
		wantID string
	}{
		{"service account", func(s *mlflowpb.ClusterSpec) { s.ServiceAccountId = foreignSAID }, foreignSAID},
		{"network", func(s *mlflowpb.ClusterSpec) { s.NetworkId = foreignNetwork }, foreignNetwork},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			spec := validSpec()
			tt.mutate(spec)
			_, err := e.svc.Create(t.Context(), createCmd("ml", spec))
			if got, ok := errors.AsType[*errs.Error](err); !ok || got.Kind != errs.KindNotFound || got.ResourceID != tt.wantID {
				t.Fatalf("Create = %v, want NotFound(%s)", err, tt.wantID)
			}
			if len(e.clusters.items) != 0 || len(e.peers.networks.bound) != 0 || len(e.backend.ensured) != 0 {
				t.Error("a rejected create left state behind")
			}
		})
	}
}
