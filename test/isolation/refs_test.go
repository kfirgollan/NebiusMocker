//go:build e2e

package isolation

import (
	"context"
	"strings"
	"testing"

	"github.com/miekg/dns"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	aipb "github.com/nebius/gosdk/proto/nebius/ai/v1"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"
	dnspb "github.com/nebius/gosdk/proto/nebius/dns/v1"
	iampb "github.com/nebius/gosdk/proto/nebius/iam/v1"
	iamv2pb "github.com/nebius/gosdk/proto/nebius/iam/v2"
	mk8spb "github.com/nebius/gosdk/proto/nebius/mk8s/v1"
	mysteryboxpb "github.com/nebius/gosdk/proto/nebius/mysterybox/v1"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"
	aisvc "github.com/nebius/gosdk/services/nebius/ai/v1"
	computesvc "github.com/nebius/gosdk/services/nebius/compute/v1"
	dnssvc "github.com/nebius/gosdk/services/nebius/dns/v1"
	iamsvc "github.com/nebius/gosdk/services/nebius/iam/v1"
	iamv2svc "github.com/nebius/gosdk/services/nebius/iam/v2"
	mk8ssvc "github.com/nebius/gosdk/services/nebius/mk8s/v1"
	mysteryboxsvc "github.com/nebius/gosdk/services/nebius/mysterybox/v1"
	vpcsvc "github.com/nebius/gosdk/services/nebius/vpc/v1"
)

// madeUpLike returns an ID that no resource has, shaped like id.
func madeUpLike(id string) string {
	prefix, rest, _ := strings.Cut(id, "-")
	const filler = "e00isomadeup"
	if len(rest) <= len(filler) {
		return prefix + "-" + filler
	}
	return prefix + "-" + filler + strings.Repeat("0", len(rest)-len(filler))
}

// wantSameAsMissing runs call with B's resource ID and with a made-up ID of
// the same kind: both must fail with the same code, and neither message may
// mention B's project or tenant.
func wantSameAsMissing(t *testing.T, what string, b sandbox, foreignID string, call func(ref string) error) {
	t.Helper()
	foreign, missing := call(foreignID), call(madeUpLike(foreignID))
	if foreign == nil {
		t.Errorf("%s: referencing B's %s succeeded, want it to fail like a missing one (%v)", what, foreignID, missing)
		return
	}
	if status.Code(foreign) == codes.OK || status.Code(foreign) != status.Code(missing) {
		t.Errorf("%s: foreign reference = %v (%v), missing reference = %v (%v), want the same non-OK code",
			what, status.Code(foreign), foreign, status.Code(missing), missing)
	}
	for _, leak := range []string{b.ProjectID, b.TenantID} {
		if strings.Contains(foreign.Error(), leak) {
			t.Errorf("%s: error %q mentions B's %s", what, foreign, leak)
		}
	}
}

// TestCrossTenantReferences: a resource of A that names B's resource by ID is
// refused exactly as if that ID did not exist, and B's resources stay as they were.
func TestCrossTenantReferences(t *testing.T) {
	t.Parallel()
	inst := startMocker(t)
	a, b := twoSandboxes(t, inst)
	ctx := t.Context()
	must := func(what, id string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("B %s: %v", what, err)
		}
		return id
	}

	bNet, err := newNetwork(ctx, b.SDK, b.ProjectID, "ref-net")
	bNet = must("network", bNet, err)
	bSubnet, err := newSubnet(ctx, b.SDK, b.ProjectID, "ref-sn")
	bSubnet = must("subnet", bSubnet, err)
	bSrc, err := seededPool(ctx, b.SDK, b.ProjectID)
	bSrc = must("seeded pool", bSrc, err)
	bPool, err := waitID(ctx)(vpcsvc.NewPoolService(b.SDK).Create(ctx, &vpcpb.CreatePoolRequest{Metadata: md(b.ProjectID, "ref-pool"), Spec: poolSpec(bSrc)}))
	bPool = must("pool", bPool, err)
	bDisk, err := newDisk(ctx, b.SDK, b.ProjectID, "ref-disk")
	bDisk = must("disk", bDisk, err)
	bImage, err := waitID(ctx)(computesvc.NewImageService(b.SDK).Create(ctx, &computepb.CreateImageRequest{Metadata: md(b.ProjectID, "ref-image"), Spec: imageSpec(bDisk)}))
	bImage = must("image", bImage, err)
	bSecret, err := waitID(ctx)(mysteryboxsvc.NewSecretService(b.SDK).Create(ctx, &mysteryboxpb.CreateSecretRequest{Metadata: md(b.ProjectID, "ref-secret"), Spec: secretSpec()}))
	bSecret = must("secret", bSecret, err)
	bSA, err := newServiceAccount(ctx, b.SDK, b.ProjectID, "ref-sa")
	bSA = must("service account", bSA, err)

	aSubnet, err := newSubnet(ctx, a.SDK, a.ProjectID, "ref-sn")
	if err != nil {
		t.Fatalf("A subnet: %v", err)
	}

	// B's resources and their versions before A's attempts.
	versions := map[string]func() (int64, error){
		"network": func() (int64, error) { return networkKind.get(ctx, b.SDK, bNet) },
		"subnet":  func() (int64, error) { return subnetKind.get(ctx, b.SDK, bSubnet) },
		"pool":    func() (int64, error) { return poolKind.get(ctx, b.SDK, bPool) },
		"disk":    func() (int64, error) { return diskKind.get(ctx, b.SDK, bDisk) },
		"image":   func() (int64, error) { return imageKind.get(ctx, b.SDK, bImage) },
		"secret":  func() (int64, error) { return secretKind.get(ctx, b.SDK, bSecret) },
		"sa":      func() (int64, error) { return serviceAccountKind.get(ctx, b.SDK, bSA) },
	}
	before := map[string]int64{}
	for name, get := range versions {
		v, err := get()
		if err != nil {
			t.Fatalf("B %s Get = %v", name, err)
		}
		before[name] = v
	}

	cases := []struct {
		name    string
		foreign string
		call    func(ctx context.Context, ref string) error
	}{
		{"vpc subnet network_id", bNet, func(ctx context.Context, ref string) error {
			_, err := waitID(ctx)(vpcsvc.NewSubnetService(a.SDK).Create(ctx, &vpcpb.CreateSubnetRequest{Metadata: md(a.ProjectID, "x-sn"), Spec: &vpcpb.SubnetSpec{NetworkId: ref}}))
			return err
		}},
		{"vpc pool source_pool_id", bPool, func(ctx context.Context, ref string) error {
			_, err := waitID(ctx)(vpcsvc.NewPoolService(a.SDK).Create(ctx, &vpcpb.CreatePoolRequest{Metadata: md(a.ProjectID, "x-pool"), Spec: poolSpec(ref)}))
			return err
		}},
		{"vpc allocation from pool", bPool, func(ctx context.Context, ref string) error {
			_, err := waitID(ctx)(vpcsvc.NewAllocationService(a.SDK).Create(ctx, &vpcpb.CreateAllocationRequest{Metadata: md(a.ProjectID, "x-alloc"), Spec: allocSpec(ref)}))
			return err
		}},
		{"compute disk source_image_id", bImage, func(ctx context.Context, ref string) error {
			spec := diskSpec()
			spec.Source = &computepb.DiskSpec_SourceImageId{SourceImageId: ref}
			_, err := waitID(ctx)(computesvc.NewDiskService(a.SDK).Create(ctx, &computepb.CreateDiskRequest{Metadata: md(a.ProjectID, "x-disk"), Spec: spec}))
			return err
		}},
		{"compute instance existing disk", bDisk, func(ctx context.Context, ref string) error {
			spec := instanceSpec("x-vm", aSubnet)
			spec.BootDisk = &computepb.AttachedDiskSpec{
				AttachMode: computepb.AttachedDiskSpec_READ_WRITE,
				Type:       &computepb.AttachedDiskSpec_ExistingDisk{ExistingDisk: &computepb.ExistingDisk{Id: ref}},
			}
			_, err := waitID(ctx)(computesvc.NewInstanceService(a.SDK).Create(ctx, &computepb.CreateInstanceRequest{Metadata: md(a.ProjectID, "x-vm"), Spec: spec}))
			return err
		}},
		{"compute instance subnet", bSubnet, func(ctx context.Context, ref string) error {
			_, err := waitID(ctx)(computesvc.NewInstanceService(a.SDK).Create(ctx, &computepb.CreateInstanceRequest{Metadata: md(a.ProjectID, "x-vm2"), Spec: instanceSpec("x-vm2", ref)}))
			return err
		}},
		// Importing from another tenant's bucket object needs an S3 upload;
		// the source disk is the Docker-free equivalent of that reference.
		{"compute image source_disk_id", bDisk, func(ctx context.Context, ref string) error {
			_, err := waitID(ctx)(computesvc.NewImageService(a.SDK).Create(ctx, &computepb.CreateImageRequest{Metadata: md(a.ProjectID, "x-img"), Spec: imageSpec(ref)}))
			return err
		}},
		{"dns zone primary_network_id", bNet, func(ctx context.Context, ref string) error {
			_, err := waitID(ctx)(dnssvc.NewZoneService(a.SDK).Create(ctx, &dnspb.CreateZoneRequest{Metadata: md(a.ProjectID, "x-zone"), Spec: zoneSpec(ref)}))
			return err
		}},
		{"mk8s cluster control_plane.subnet_id", bSubnet, func(ctx context.Context, ref string) error {
			_, err := waitID(ctx)(mk8ssvc.NewClusterService(a.SDK).Create(ctx, &mk8spb.CreateClusterRequest{
				Metadata: md(a.ProjectID, "x-cluster"), Spec: &mk8spb.ClusterSpec{ControlPlane: &mk8spb.ControlPlaneSpec{SubnetId: ref}},
			}))
			return err
		}},
		{"ai endpoint auth_token_mysterybox_secret", bSecret, func(ctx context.Context, ref string) error {
			spec := endpointSpec()
			spec.AuthToken = ""
			spec.AuthTokenMysteryboxSecret = &aipb.EndpointSpec_MysteryBoxSecretRef{SecretId: ref}
			_, err := waitID(ctx)(aisvc.NewEndpointService(a.SDK).Create(ctx, &aipb.CreateEndpointRequest{Metadata: md(a.ProjectID, "x-ep"), Spec: spec}))
			return err
		}},
		// These three are known to leak today; they pin the intended behavior.
		{"iam access key for another tenant's service account", bSA, func(ctx context.Context, ref string) error {
			_, err := waitID(ctx)(iamv2svc.NewAccessKeyService(a.SDK).Create(ctx, &iamv2pb.CreateAccessKeyRequest{
				Metadata: &commonpb.ResourceMetadata{ParentId: a.ProjectID},
				Spec:     &iamv2pb.AccessKeySpec{Account: accountOf(ref), SecretDeliveryMode: iamv2pb.SecretDeliveryMode_INLINE},
			}))
			return err
		}},
		{"iam group membership of another tenant's service account", bSA, func(ctx context.Context, ref string) error {
			group, err := waitID(ctx)(iamsvc.NewGroupService(a.SDK).Create(ctx, &iampb.CreateGroupRequest{Metadata: md(a.TenantID, "x-group-"+strings.ToLower(ref[len(ref)-6:])), Spec: &iampb.GroupSpec{}}))
			if err != nil {
				return err
			}
			_, err = waitID(ctx)(iamsvc.NewGroupMembershipService(a.SDK).Create(ctx, &iampb.CreateGroupMembershipRequest{
				Metadata: &commonpb.ResourceMetadata{ParentId: group}, Spec: &iampb.GroupMembershipSpec{MemberId: ref},
			}))
			return err
		}},
	}
	for _, tc := range cases {
		wantSameAsMissing(t, tc.name, b, tc.foreign, func(ref string) error { return tc.call(ctx, ref) })
	}

	// Specific codes the leader pinned for the iam references.
	_, err = iamv2svc.NewAccessKeyService(a.SDK).Create(ctx, &iamv2pb.CreateAccessKeyRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: a.ProjectID},
		Spec:     &iamv2pb.AccessKeySpec{Account: accountOf(bSA), SecretDeliveryMode: iamv2pb.SecretDeliveryMode_INLINE},
	})
	wantCode(t, "A creating an access key for B's service account", err, codes.NotFound)
	_, err = iamsvc.NewGroupMembershipService(a.SDK).ListMemberOf(ctx, &iampb.ListMemberOfRequest{SubjectId: bSA})
	wantCode(t, "A ListMemberOf(B's service account)", err, codes.PermissionDenied)

	for name, get := range versions {
		if v, err := get(); err != nil || v != before[name] {
			t.Errorf("B's %s after A's attempts: version %d, err %v, want unchanged %d", name, v, err, before[name])
		}
	}
}

// TestGroupMembershipForeignMember checks the group-membership reference on
// its own so the NotFound code is pinned.
func TestGroupMembershipForeignMember(t *testing.T) {
	t.Parallel()
	inst := startMocker(t)
	a, b := twoSandboxes(t, inst)
	ctx := t.Context()
	bSA, err := newServiceAccount(ctx, b.SDK, b.ProjectID, "member")
	if err != nil {
		t.Fatalf("B service account: %v", err)
	}
	group, err := waitID(ctx)(iamsvc.NewGroupService(a.SDK).Create(ctx, &iampb.CreateGroupRequest{Metadata: md(a.TenantID, "team"), Spec: &iampb.GroupSpec{}}))
	if err != nil {
		t.Fatalf("A group: %v", err)
	}
	_, err = waitID(ctx)(iamsvc.NewGroupMembershipService(a.SDK).Create(ctx, &iampb.CreateGroupMembershipRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: group}, Spec: &iampb.GroupMembershipSpec{MemberId: bSA},
	}))
	wantCode(t, "A adding B's service account to A's group", err, codes.NotFound)
}

// TestDNSResponderViews: two tenants with the same zone name each get their
// own answer from the shared responder, selected by the network view option.
func TestDNSResponderViews(t *testing.T) {
	t.Parallel()
	inst, mod := startMockerDNS(t)
	a, b := twoSandboxes(t, inst)
	ctx := t.Context()

	setup := func(s sandbox, ip string) string {
		t.Helper()
		net, err := newNetwork(ctx, s.SDK, s.ProjectID, "dns-net")
		if err != nil {
			t.Fatalf("network: %v", err)
		}
		zone, err := waitID(ctx)(dnssvc.NewZoneService(s.SDK).Create(ctx, &dnspb.CreateZoneRequest{Metadata: md(s.ProjectID, "iso"), Spec: zoneSpec(net)}))
		if err != nil {
			t.Fatalf("zone: %v", err)
		}
		_, err = waitID(ctx)(dnssvc.NewRecordService(s.SDK).Create(ctx, &dnspb.CreateRecordRequest{
			Metadata: md(zone, "www"), Spec: &dnspb.RecordSpec{RelativeName: "www", Type: dnspb.RecordSpec_A, Data: ip},
		}))
		if err != nil {
			t.Fatalf("record: %v", err)
		}
		return net
	}
	netA, netB := setup(a, "192.0.2.1"), setup(b, "192.0.2.2")

	query := func(network string) []string {
		t.Helper()
		m := new(dns.Msg)
		m.SetQuestion("www.iso.example.", dns.TypeA)
		opt := &dns.OPT{Hdr: dns.RR_Header{Name: ".", Rrtype: dns.TypeOPT}}
		opt.SetUDPSize(1232)
		opt.Option = append(opt.Option, &dns.EDNS0_LOCAL{Code: 65001, Data: []byte(network)})
		m.Extra = append(m.Extra, opt)
		resp, _, err := new(dns.Client).ExchangeContext(ctx, m, mod.DNSAddr())
		if err != nil {
			t.Fatalf("query %s view: %v", network, err)
		}
		var ips []string
		for _, rr := range resp.Answer {
			if rec, ok := rr.(*dns.A); ok {
				ips = append(ips, rec.A.String())
			}
		}
		return ips
	}
	if got := query(netA); len(got) != 1 || got[0] != "192.0.2.1" {
		t.Errorf("A's view answers %v, want [192.0.2.1]", got)
	}
	if got := query(netB); len(got) != 1 || got[0] != "192.0.2.2" {
		t.Errorf("B's view answers %v, want [192.0.2.2]", got)
	}
}
