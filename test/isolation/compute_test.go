//go:build e2e

package isolation

import (
	"context"
	"testing"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"
	computesvc "github.com/nebius/gosdk/services/nebius/compute/v1"
	vpcsvc "github.com/nebius/gosdk/services/nebius/vpc/v1"
)

func diskSpec() *computepb.DiskSpec {
	return &computepb.DiskSpec{
		Type: computepb.DiskSpec_NETWORK_SSD,
		Size: &computepb.DiskSpec_SizeGibibytes{SizeGibibytes: 32},
		Source: &computepb.DiskSpec_SourceImageFamily{SourceImageFamily: &computepb.SourceImageFamily{
			ImageFamily: "ubuntu24.04-driverless",
		}},
	}
}

func filesystemSpec() *computepb.FilesystemSpec {
	return &computepb.FilesystemSpec{
		Type: computepb.FilesystemSpec_NETWORK_SSD,
		Size: &computepb.FilesystemSpec_SizeGibibytes{SizeGibibytes: 10},
	}
}

func newDisk(ctx context.Context, sdk *gosdk.SDK, project, name string) (string, error) {
	return waitID(ctx)(computesvc.NewDiskService(sdk).Create(ctx, &computepb.CreateDiskRequest{
		Metadata: md(project, name), Spec: diskSpec(),
	}))
}

// newSubnet creates a network and a subnet on it and returns the subnet ID.
func newSubnet(ctx context.Context, sdk *gosdk.SDK, project, name string) (string, error) {
	net, err := newNetwork(ctx, sdk, project, name+"-net")
	if err != nil {
		return "", err
	}
	return waitID(ctx)(vpcsvc.NewSubnetService(sdk).Create(ctx, &vpcpb.CreateSubnetRequest{
		Metadata: md(project, name), Spec: &vpcpb.SubnetSpec{NetworkId: net},
	}))
}

func instanceSpec(name, subnet string) *computepb.InstanceSpec {
	return &computepb.InstanceSpec{
		Resources: &computepb.ResourcesSpec{Platform: "cpu-e2", Size: &computepb.ResourcesSpec_Preset{Preset: "2vcpu-8gb"}},
		BootDisk: &computepb.AttachedDiskSpec{
			AttachMode: computepb.AttachedDiskSpec_READ_WRITE,
			Type: &computepb.AttachedDiskSpec_ManagedDisk{ManagedDisk: &computepb.ManagedDisk{
				Name: name + "-boot", Spec: diskSpec(),
			}},
		},
		NetworkInterfaces: []*computepb.NetworkInterfaceSpec{{Name: "eth0", SubnetId: subnet, IpAddress: &computepb.IPAddress{}}},
	}
}

var diskKind = kind{
	name: "compute-disk",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return computesvc.NewDiskService(sdk).Create(ctx, &computepb.CreateDiskRequest{Metadata: md(parent, name), Spec: diskSpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := computesvc.NewDiskService(sdk).Get(ctx, &computepb.GetDiskRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := computesvc.NewDiskService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := computesvc.NewDiskService(sdk).List(ctx, &computepb.ListDisksRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(computesvc.NewDiskService(as.SDK).Update(ctx, &computepb.UpdateDiskRequest{Metadata: mdID(parent, id, name), Spec: diskSpec()}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(computesvc.NewDiskService(sdk).Delete(ctx, &computepb.DeleteDiskRequest{Id: id}))
	},
}

var filesystemKind = kind{
	name: "compute-filesystem",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return computesvc.NewFilesystemService(sdk).Create(ctx, &computepb.CreateFilesystemRequest{Metadata: md(parent, name), Spec: filesystemSpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := computesvc.NewFilesystemService(sdk).Get(ctx, &computepb.GetFilesystemRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := computesvc.NewFilesystemService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := computesvc.NewFilesystemService(sdk).List(ctx, &computepb.ListFilesystemsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(computesvc.NewFilesystemService(as.SDK).Update(ctx, &computepb.UpdateFilesystemRequest{
			Metadata: mdID(parent, id, name), Spec: filesystemSpec(),
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(computesvc.NewFilesystemService(sdk).Delete(ctx, &computepb.DeleteFilesystemRequest{Id: id}))
	},
}

func imageSpec(diskID string) *computepb.ImageSpec {
	return &computepb.ImageSpec{Source: &computepb.ImageSpec_SourceDiskId{SourceDiskId: diskID}}
}

var imageKind = kind{
	name: "compute-image",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		disk, err := newDisk(ctx, sdk, parent, name+"-src")
		if err != nil {
			return nil, err
		}
		return computesvc.NewImageService(sdk).Create(ctx, &computepb.CreateImageRequest{Metadata: md(parent, name), Spec: imageSpec(disk)})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := computesvc.NewImageService(sdk).Get(ctx, &computepb.GetImageRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := computesvc.NewImageService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := computesvc.NewImageService(sdk).List(ctx, &computepb.ListImagesRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		disk, err := newDisk(ctx, as.SDK, as.ProjectID, "upd-src-"+name)
		if err != nil {
			return err
		}
		return started(computesvc.NewImageService(as.SDK).Update(ctx, &computepb.UpdateImageRequest{Metadata: mdID(parent, id, name), Spec: imageSpec(disk)}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(computesvc.NewImageService(sdk).Delete(ctx, &computepb.DeleteImageRequest{Id: id}))
	},
}

var instanceKind = kind{
	name: "compute-instance",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		subnet, err := newSubnet(ctx, sdk, parent, name+"-sn")
		if err != nil {
			return nil, err
		}
		return computesvc.NewInstanceService(sdk).Create(ctx, &computepb.CreateInstanceRequest{
			Metadata: md(parent, name), Spec: instanceSpec(name, subnet),
		})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := computesvc.NewInstanceService(sdk).Get(ctx, &computepb.GetInstanceRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := computesvc.NewInstanceService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := computesvc.NewInstanceService(sdk).List(ctx, &computepb.ListInstancesRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		subnet, err := newSubnet(ctx, as.SDK, as.ProjectID, "upd-sn-"+name)
		if err != nil {
			return err
		}
		return started(computesvc.NewInstanceService(as.SDK).Update(ctx, &computepb.UpdateInstanceRequest{
			Metadata: mdID(parent, id, name), Spec: instanceSpec(name, subnet),
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(computesvc.NewInstanceService(sdk).Delete(ctx, &computepb.DeleteInstanceRequest{Id: id}))
	},
}

func TestComputeResources(t *testing.T) {
	t.Parallel()
	runKinds(t, diskKind, filesystemKind, imageKind, instanceKind)
}
