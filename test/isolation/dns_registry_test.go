//go:build e2e

package isolation

import (
	"context"
	"testing"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	dnspb "github.com/nebius/gosdk/proto/nebius/dns/v1"
	registrypb "github.com/nebius/gosdk/proto/nebius/registry/v1"
	dnssvc "github.com/nebius/gosdk/services/nebius/dns/v1"
	registrysvc "github.com/nebius/gosdk/services/nebius/registry/v1"
)

func zoneSpec(network string) *dnspb.ZoneSpec {
	return &dnspb.ZoneSpec{
		DomainName: "iso.example.",
		Scope:      &dnspb.ZoneSpec_Vpc{Vpc: &dnspb.VpcZoneScope{PrimaryNetworkId: network}},
	}
}

func recordSpec() *dnspb.RecordSpec {
	return &dnspb.RecordSpec{RelativeName: "www", Type: dnspb.RecordSpec_A, Data: "192.0.2.1"}
}

var zoneKind = kind{
	name: "dns-zone",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		net, err := newNetwork(ctx, sdk, parent, name+"-net")
		if err != nil {
			return nil, err
		}
		return dnssvc.NewZoneService(sdk).Create(ctx, &dnspb.CreateZoneRequest{Metadata: md(parent, name), Spec: zoneSpec(net)})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := dnssvc.NewZoneService(sdk).Get(ctx, &dnspb.GetZoneRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := dnssvc.NewZoneService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := dnssvc.NewZoneService(sdk).List(ctx, &dnspb.ListZonesRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		net, err := newNetwork(ctx, as.SDK, as.ProjectID, "upd-net-"+name)
		if err != nil {
			return err
		}
		return started(dnssvc.NewZoneService(as.SDK).Update(ctx, &dnspb.UpdateZoneRequest{Metadata: mdID(parent, id, name), Spec: zoneSpec(net)}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(dnssvc.NewZoneService(sdk).Delete(ctx, &dnspb.DeleteZoneRequest{Id: id}))
	},
}

// recordKind's parent is a zone of the sandbox, not the project.
var recordKind = kind{
	name: "dns-record",
	parentSetup: func(ctx context.Context, s sandbox) (string, error) {
		net, err := newNetwork(ctx, s.SDK, s.ProjectID, "rec-net")
		if err != nil {
			return "", err
		}
		return waitID(ctx)(dnssvc.NewZoneService(s.SDK).Create(ctx, &dnspb.CreateZoneRequest{Metadata: md(s.ProjectID, "rec-zone"), Spec: zoneSpec(net)}))
	},
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return dnssvc.NewRecordService(sdk).Create(ctx, &dnspb.CreateRecordRequest{Metadata: md(parent, name), Spec: recordSpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := dnssvc.NewRecordService(sdk).Get(ctx, &dnspb.GetRecordRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := dnssvc.NewRecordService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := dnssvc.NewRecordService(sdk).List(ctx, &dnspb.ListRecordsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(dnssvc.NewRecordService(as.SDK).Update(ctx, &dnspb.UpdateRecordRequest{Metadata: mdID(parent, id, name), Spec: recordSpec()}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(dnssvc.NewRecordService(sdk).Delete(ctx, &dnspb.DeleteRecordRequest{Id: id}))
	},
}

var registryKind = kind{
	name: "registry",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return registrysvc.NewRegistryService(sdk).Create(ctx, &registrypb.CreateRegistryRequest{Metadata: md(parent, name), Spec: &registrypb.RegistrySpec{}})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := registrysvc.NewRegistryService(sdk).Get(ctx, &registrypb.GetRegistryRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := registrysvc.NewRegistryService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := registrysvc.NewRegistryService(sdk).List(ctx, &registrypb.ListRegistriesRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(registrysvc.NewRegistryService(as.SDK).Update(ctx, &registrypb.UpdateRegistryRequest{
			Metadata: mdID(parent, id, name), Spec: &registrypb.RegistrySpec{Description: "hijack"},
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(registrysvc.NewRegistryService(sdk).Delete(ctx, &registrypb.DeleteRegistryRequest{Id: id}))
	},
}

func TestDNSResources(t *testing.T) {
	t.Parallel()
	runKinds(t, zoneKind, recordKind)
}

func TestRegistryResources(t *testing.T) {
	t.Parallel()
	runKinds(t, registryKind)
}
