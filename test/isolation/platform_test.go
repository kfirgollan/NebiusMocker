//go:build e2e

package isolation

import (
	"context"
	"sync"
	"testing"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	aipb "github.com/nebius/gosdk/proto/nebius/ai/v1"
	applicationsv1alpha1pb "github.com/nebius/gosdk/proto/nebius/applications/v1alpha1"
	billingpb "github.com/nebius/gosdk/proto/nebius/billing/v1"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"
	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"
	storagepb "github.com/nebius/gosdk/proto/nebius/storage/v1"
	aisvc "github.com/nebius/gosdk/services/nebius/ai/v1"
	applicationssvc "github.com/nebius/gosdk/services/nebius/applications/v1alpha1"
	billingsvc "github.com/nebius/gosdk/services/nebius/billing/v1"
	mk8ssvc "github.com/nebius/gosdk/services/nebius/mk8s/v1"
	storagesvc "github.com/nebius/gosdk/services/nebius/storage/v1"
)

func clusterSpec() *mk8spb.ClusterSpec {
	return &mk8spb.ClusterSpec{ControlPlane: &mk8spb.ControlPlaneSpec{}}
}

func newCluster(ctx context.Context, sdk *gosdk.SDK, project, name string) (string, error) {
	return waitID(ctx)(mk8ssvc.NewClusterService(sdk).Create(ctx, &mk8spb.CreateClusterRequest{Metadata: md(project, name), Spec: clusterSpec()}))
}

var mk8sClusterKind = kind{
	name: "mk8s-cluster",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return mk8ssvc.NewClusterService(sdk).Create(ctx, &mk8spb.CreateClusterRequest{Metadata: md(parent, name), Spec: clusterSpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := mk8ssvc.NewClusterService(sdk).Get(ctx, &mk8spb.GetClusterRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := mk8ssvc.NewClusterService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := mk8ssvc.NewClusterService(sdk).List(ctx, &mk8spb.ListClustersRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(mk8ssvc.NewClusterService(as.SDK).Update(ctx, &mk8spb.UpdateClusterRequest{Metadata: mdID(parent, id, name), Spec: clusterSpec()}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(mk8ssvc.NewClusterService(sdk).Delete(ctx, &mk8spb.DeleteClusterRequest{Id: id}))
	},
}

func releaseSpec(cluster string) *applicationsv1alpha1pb.K8SReleaseSpec {
	return &applicationsv1alpha1pb.K8SReleaseSpec{ClusterId: cluster, ProductSlug: "nebius/mlflow", Namespace: "mlflow", ApplicationName: "tracking"}
}

// releaseClusters maps a project to the mk8s cluster its release was created
// on: ListK8SReleasesRequest requires cluster_id.
var releaseClusters sync.Map

// releaseKind has unnamed resources, so it sends no name and has no GetByName.
var releaseKind = kind{
	name: "applications-k8srelease",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, _ string) (operations.Operation, error) {
		cluster, err := newCluster(ctx, sdk, parent, "rel-cluster")
		if err != nil {
			return nil, err
		}
		releaseClusters.Store(parent, cluster)
		return applicationssvc.NewK8SReleaseService(sdk).Create(ctx, &applicationsv1alpha1pb.CreateK8SReleaseRequest{
			Metadata: &commonpb.ResourceMetadata{ParentId: parent}, Spec: releaseSpec(cluster),
		})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := applicationssvc.NewK8SReleaseService(sdk).Get(ctx, &applicationsv1alpha1pb.GetK8SReleaseRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		cluster, _ := releaseClusters.Load(parent)
		clusterID, _ := cluster.(string)
		r, err := applicationssvc.NewK8SReleaseService(sdk).List(ctx, &applicationsv1alpha1pb.ListK8SReleasesRequest{ParentId: parent, ClusterId: clusterID})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, _ string) error {
		cluster, err := newCluster(ctx, as.SDK, as.ProjectID, "upd-cluster")
		if err != nil {
			return err
		}
		return started(applicationssvc.NewK8SReleaseService(as.SDK).Update(ctx, &applicationsv1alpha1pb.UpdateK8SReleaseRequest{
			Metadata: &commonpb.ResourceMetadata{ParentId: parent, Id: id}, Spec: releaseSpec(cluster),
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(applicationssvc.NewK8SReleaseService(sdk).Delete(ctx, &applicationsv1alpha1pb.DeleteK8SReleaseRequest{Id: id}))
	},
}

func endpointSpec() *aipb.EndpointSpec {
	return &aipb.EndpointSpec{
		Image:     "nginx:alpine",
		Platform:  "cpu-d3",
		Preset:    "4vcpu-16gb",
		Disk:      &aipb.EndpointSpec_DiskSpec{Type: computepb.DiskSpec_NETWORK_SSD},
		Ports:     []*aipb.EndpointSpec_Port{{ContainerPort: 80, Protocol: aipb.EndpointSpec_Port_HTTP}},
		AuthToken: "s3cret",
	}
}

var aiEndpointKind = kind{
	name: "ai-endpoint",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return aisvc.NewEndpointService(sdk).Create(ctx, &aipb.CreateEndpointRequest{Metadata: md(parent, name), Spec: endpointSpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := aisvc.NewEndpointService(sdk).Get(ctx, &aipb.GetEndpointRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := aisvc.NewEndpointService(sdk).GetByName(ctx, &aipb.GetEndpointByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := aisvc.NewEndpointService(sdk).List(ctx, &aipb.ListEndpointsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(aisvc.NewEndpointService(sdk).Delete(ctx, &aipb.DeleteEndpointRequest{Id: id}))
	},
}

func policySpec() *billingpb.PricingPolicySpec {
	return &billingpb.PricingPolicySpec{
		ComputeInstanceSpec: &billingpb.ComputeInstanceSpec{Versions: &billingpb.ComputeInstanceSpec_V1{
			V1: &billingpb.ComputeInstanceSpecV1{Platform: "gpu-h100-sxm"},
		}},
		Pricing: &billingpb.PricingMethod{Versions: &billingpb.PricingMethod_MaxPriceV1{
			MaxPriceV1: &billingpb.MaxPriceV1{MaxPrice: "2.000"},
		}},
	}
}

var pricingPolicyKind = kind{
	name: "billing-pricingpolicy",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return billingsvc.NewPricingPolicyService(sdk).Create(ctx, &billingpb.CreatePricingPolicyRequest{Metadata: md(parent, name), Spec: policySpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := billingsvc.NewPricingPolicyService(sdk).Get(ctx, &billingpb.GetPricingPolicyRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := billingsvc.NewPricingPolicyService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := billingsvc.NewPricingPolicyService(sdk).List(ctx, &billingpb.ListPricingPoliciesRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(billingsvc.NewPricingPolicyService(as.SDK).Update(ctx, &billingpb.UpdatePricingPolicyRequest{
			Metadata: mdID(parent, id, name), Spec: policySpec(),
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(billingsvc.NewPricingPolicyService(sdk).Delete(ctx, &billingpb.DeletePricingPolicyRequest{Id: id}))
	},
}

// bucketKind has globally unique names, like S3.
var bucketKind = kind{
	name:        "storage-bucket",
	uniqueNames: true,
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return storagesvc.NewBucketService(sdk).Create(ctx, &storagepb.CreateBucketRequest{Metadata: md(parent, name)})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := storagesvc.NewBucketService(sdk).Get(ctx, &storagepb.GetBucketRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := storagesvc.NewBucketService(sdk).GetByName(ctx, &storagepb.GetBucketByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := storagesvc.NewBucketService(sdk).List(ctx, &storagepb.ListBucketsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(storagesvc.NewBucketService(as.SDK).Update(ctx, &storagepb.UpdateBucketRequest{Metadata: mdID(parent, id, name)}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(storagesvc.NewBucketService(sdk).Delete(ctx, &storagepb.DeleteBucketRequest{Id: id}))
	},
}

func TestPlatformResources(t *testing.T) {
	t.Parallel()
	runKinds(t, mk8sClusterKind, releaseKind, aiEndpointKind, pricingPolicyKind, bucketKind)
}
