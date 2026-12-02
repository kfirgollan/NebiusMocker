//go:build e2e

package isolation

import (
	"context"
	"testing"

	"github.com/nebius/gosdk"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	mlflowpb "github.com/nebius/gosdk/proto/nebius/msp/mlflow/v1alpha1"
	pgpb "github.com/nebius/gosdk/proto/nebius/msp/postgresql/v1alpha1"
	resourcepb "github.com/nebius/gosdk/proto/nebius/msp/v1alpha1/resource"
	mlflowsvc "github.com/nebius/gosdk/services/nebius/msp/mlflow/v1alpha1"
	pgsvc "github.com/nebius/gosdk/services/nebius/msp/postgresql/v1alpha1"
)

const mspPassword = "Sup3r-secret-pw"

func postgresSpec() *pgpb.ClusterSpec {
	return &pgpb.ClusterSpec{
		Config: &pgpb.ConfigSpec{
			Version: "16",
			Template: &pgpb.TemplateSpec{
				Resources: &resourcepb.ResourcesSpec{Platform: "cpu-e2", Preset: "2vcpu-8gb"},
				Hosts:     &resourcepb.HostSpec{Count: 1},
				Disk:      &resourcepb.DiskSpec{Type: "network-ssd", SizeGibibytes: 20},
			},
		},
		Bootstrap: &pgpb.BootstrapSpec{UserName: "app", UserPassword: mspPassword, DbName: "appdb"},
	}
}

// The MSP services hand out v1alpha1 operations, so these kinds set createAlpha.
var postgresClusterKind = kind{
	name: "msp-postgresql-cluster",
	createAlpha: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (*alphaOp, error) {
		return pgsvc.NewClusterService(sdk).Create(ctx, &pgpb.CreateClusterRequest{Metadata: md(parent, name), Spec: postgresSpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := pgsvc.NewClusterService(sdk).Get(ctx, &pgpb.GetClusterRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := pgsvc.NewClusterService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := pgsvc.NewClusterService(sdk).List(ctx, &pgpb.ListClustersRequest{ParentId: parent})
		return idsOf(r.GetClusters()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return startedAlpha(pgsvc.NewClusterService(as.SDK).Update(ctx, &pgpb.UpdateClusterRequest{
			Metadata: mdID(parent, id, name), Spec: postgresSpec(),
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return startedAlpha(pgsvc.NewClusterService(sdk).Delete(ctx, &pgpb.DeleteClusterRequest{Id: id}))
	},
}

func mlflowSpec(serviceAccount string) *mlflowpb.ClusterSpec {
	return &mlflowpb.ClusterSpec{AdminUsername: "admin", AdminPassword: mspPassword, ServiceAccountId: serviceAccount}
}

// mlflowClusterKind has no Update RPC.
var mlflowClusterKind = kind{
	name: "msp-mlflow-cluster",
	createAlpha: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (*alphaOp, error) {
		sa, err := newServiceAccount(ctx, sdk, parent, name+"-sa")
		if err != nil {
			return nil, err
		}
		return mlflowsvc.NewClusterService(sdk).Create(ctx, &mlflowpb.CreateClusterRequest{Metadata: md(parent, name), Spec: mlflowSpec(sa)})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := mlflowsvc.NewClusterService(sdk).Get(ctx, &mlflowpb.GetClusterRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := mlflowsvc.NewClusterService(sdk).GetByName(ctx, &mlflowpb.GetClusterByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := mlflowsvc.NewClusterService(sdk).List(ctx, &mlflowpb.ListClustersRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return startedAlpha(mlflowsvc.NewClusterService(sdk).Delete(ctx, &mlflowpb.DeleteClusterRequest{Id: id}))
	},
}

func TestMSPResources(t *testing.T) {
	t.Parallel()
	runKinds(t, postgresClusterKind, mlflowClusterKind)
}
