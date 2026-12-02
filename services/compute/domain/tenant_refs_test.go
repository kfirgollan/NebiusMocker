package domain

import (
	"context"
	"strings"
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

const (
	tenantA = "tenant-e00mock0000000000default"
	tenantB = "tenant-e00mock00000000000other"
)

// tenantProjects is a resolver that knows two tenants: testProject is in
// tenantA, otherProject in tenantB. Resources are registered under their
// project; an unknown ID is missing.
type tenantProjects map[string]string

func newTenantProjects() tenantProjects {
	return tenantProjects{testProject: tenantA, otherProject: tenantB}
}

func (m tenantProjects) Parent(_ context.Context, id string) (string, error) {
	if p, ok := m[id]; ok {
		return p, nil
	}
	if strings.HasPrefix(id, "tenant-") {
		return "", nil
	}
	return "", errs.NotFound(id)
}

func (m tenantProjects) Root(ctx context.Context, id string) (string, error) {
	for range 8 {
		p, err := m.Parent(ctx, id)
		if err != nil {
			return "", err
		}
		if p == "" {
			return id, nil
		}
		id = p
	}
	return "", errs.NotFound(id)
}

// wantMissing fails unless err is the NotFound a missing reference gets, and
// names no project of the other tenant.
func wantMissing(t *testing.T, err error, ref string) {
	t.Helper()
	if !errs.IsKind(err, errs.KindNotFound) {
		t.Fatalf("foreign reference %s: err = %v, want NotFound", ref, err)
	}
	if strings.Contains(err.Error(), otherProject) {
		t.Errorf("error leaks the other tenant's project: %v", err)
	}
}

func TestDiskSourceSnapshotOfAnotherTenantIsMissing(t *testing.T) {
	t.Parallel()
	const foreign, mine = "computedisksnapshot-e00foreign", "computedisksnapshot-e00mine"
	tp := newTenantProjects()
	tp[foreign], tp[mine] = otherProject, testProject
	f := newDiskFixtureWith(t, tp)
	f.seedSnapshot(t, foreign, otherProject, "computedisk-e00foreign", nil)
	f.seedSnapshot(t, mine, testProject, "computedisk-e00mine", nil)

	spec := ssdSpec(10)
	spec.Source = &computepb.DiskSpec_SourceSnapshotId{SourceSnapshotId: mine}
	if _, err := f.createDisk(t, "from-mine", spec); err != nil {
		t.Fatalf("own snapshot: %v", err)
	}
	spec = ssdSpec(10)
	spec.Source = &computepb.DiskSpec_SourceSnapshotId{SourceSnapshotId: foreign}
	before := len(f.disks.repo.byID)
	_, err := f.createDisk(t, "from-foreign", spec)
	wantMissing(t, err, foreign)
	if len(f.disks.repo.byID) != before {
		t.Error("a disk was created from another tenant's snapshot")
	}
}

func TestDiskSourceImageOfAnotherTenantIsMissingButPublicStaysVisible(t *testing.T) {
	t.Parallel()
	const foreign, mine, public = "computeimage-e00foreign", "computeimage-e00mine", "computeimage-e00public"
	tp := newTenantProjects()
	tp[foreign], tp[mine] = otherProject, testProject
	f := newDiskFixtureWith(t, tp)
	f.seedImage(foreign, otherProject, "", computepb.ImageStatus_READY, 0)
	f.seedImage(mine, testProject, "", computepb.ImageStatus_READY, 0)
	f.seedImage(public, PublicProjectID("e00"), "", computepb.ImageStatus_READY, 0)

	for _, id := range []string{mine, public} {
		if _, err := f.createDisk(t, "from-"+id, withImage(ssdSpec(10), id)); err != nil {
			t.Fatalf("image %s: %v", id, err)
		}
	}
	_, err := f.createDisk(t, "from-foreign", withImage(ssdSpec(10), foreign))
	wantMissing(t, err, foreign)
}

func TestSnapshotSourceDiskOfAnotherTenantIsMissing(t *testing.T) {
	t.Parallel()
	const foreign, mine = "computedisk-e00foreign", "computedisk-e00mine"
	tp := newTenantProjects()
	tp[foreign], tp[mine] = otherProject, testProject
	f := newDiskFixtureWith(t, tp)
	f.seedDisk(t, mine, nil)
	f.seedDisk(t, foreign, func(d *computepb.Disk) { d.Metadata.ParentId = otherProject })

	if _, err := f.createSnapshot(t, testProject, "snap-mine", mine, ""); err != nil {
		t.Fatalf("own disk: %v", err)
	}
	before := len(f.snaps.repo.byID)
	_, err := f.createSnapshot(t, testProject, "snap-foreign", foreign, "")
	wantMissing(t, err, foreign)
	if got := len(f.snaps.repo.byID); got != before {
		t.Errorf("snapshots = %d, want %d: a snapshot was created from another tenant's disk", got, before)
	}
}

func TestInstanceReferencesOfAnotherTenantAreMissing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// fakeMsg: the fake peer's own missing error is unshaped, so only the kind is compared.
		fakeMsg bool
		foreign string
		missing string
		seed    func(t *testing.T, f *instFixture, id string)
		spec    func(id string) *computepb.InstanceSpec
	}{
		{
			name: "existing boot disk", foreign: "computedisk-e00foreign", missing: "computedisk-e00nowhere",
			seed: func(t *testing.T, f *instFixture, id string) {
				t.Helper()
				d := &computepb.Disk{
					Metadata: &commonpb.ResourceMetadata{Id: id, ParentId: otherProject, Name: id, ResourceVersion: 1},
					Spec:     ssdSpec(10),
					Status:   &computepb.DiskStatus{State: computepb.DiskStatus_READY, SizeBytes: 10 * gib},
				}
				if err := f.disks.Create(t.Context(), d); err != nil {
					t.Fatal(err)
				}
			},
			spec: func(id string) *computepb.InstanceSpec {
				return edited(baseSpec(), func(s *computepb.InstanceSpec) { s.BootDisk = existingDisk(id, computepb.AttachedDiskSpec_READ_WRITE) })
			},
		},
		{
			name: "network interface subnet", foreign: "subnet-other", missing: "subnet-nowhere",
			spec: func(id string) *computepb.InstanceSpec {
				return edited(baseSpec(), func(s *computepb.InstanceSpec) { s.NetworkInterfaces[0] = nicSpec("eth0", id) })
			},
		},
		{
			name: "service account", foreign: otherSA, missing: "serviceaccount-e00nowhere",
			spec: func(id string) *computepb.InstanceSpec {
				return edited(baseSpec(), func(s *computepb.InstanceSpec) { s.ServiceAccountId = id })
			},
		},
		{
			name: "filesystem", fakeMsg: true, foreign: "computefilesystem-e00f2", missing: "computefilesystem-e00nowhere",
			spec: func(id string) *computepb.InstanceSpec {
				return edited(baseSpec(), func(s *computepb.InstanceSpec) {
					s.Filesystems = []*computepb.AttachedFilesystemSpec{fsSpec(id, "data")}
				})
			},
		},
		{
			name: "spot pricing policy", foreign: "pricingpolicy-e00foreign", missing: "pricingpolicy-e00nowhere",
			seed: func(_ *testing.T, f *instFixture, id string) {
				p := spotPolicy(id)
				p.ProjectID = otherProject
				f.pricing.put(p)
			},
			spec: spotSpec,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newInstFixture(t)
			// The other project is a different tenant than testProject.
			f.projects[otherProject] = tenantB
			f.projects[tc.foreign] = otherProject
			if tc.seed != nil {
				tc.seed(t, f, tc.foreign)
			}
			disks := f.diskCount()

			_, missErr := f.create("missing", tc.spec(tc.missing))
			_, err := f.create("foreign", tc.spec(tc.foreign))
			wantMissing(t, err, tc.foreign)
			if !errs.IsKind(missErr, errs.KindNotFound) {
				t.Fatalf("missing reference %s: err = %v, want NotFound", tc.missing, missErr)
			}
			// Same error as the missing resource, up to the ID.
			if got, want := strings.ReplaceAll(err.Error(), tc.foreign, "REF"), strings.ReplaceAll(missErr.Error(), tc.missing, "REF"); got != want && !tc.fakeMsg {
				t.Errorf("foreign error %q differs from missing error %q", got, want)
			}
			if got := f.diskCount(); got != disks {
				t.Errorf("disks = %d, want %d: a disk was created", got, disks)
			}
			if n := f.net.boundNICs(); len(n) != 0 {
				t.Errorf("NICs bound for a rejected instance: %v", n)
			}
		})
	}
}
