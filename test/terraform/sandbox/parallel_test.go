//go:build e2e

package sandbox

import (
	"fmt"
	"maps"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"
	vpcsvc "github.com/nebius/gosdk/services/nebius/vpc/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/services/compute"
	"github.com/kfirgollan/NebiusMocker/services/iam"
	"github.com/kfirgollan/NebiusMocker/services/kms"
	"github.com/kfirgollan/NebiusMocker/services/mysterybox"
	"github.com/kfirgollan/NebiusMocker/services/storage"
	"github.com/kfirgollan/NebiusMocker/services/vpc"
	"github.com/kfirgollan/NebiusMocker/test/internal/tfharness"
)

// sandboxHCL is the same configuration for every sandbox: identical resource
// names (except buckets, whose names are global) prove that two tenants do
// not collide.
func sandboxHCL(name, tenantID, projectID string) string {
	return fmt.Sprintf(`
data "nebius_iam_v1_project" "p" { id = %[2]q }

resource "nebius_iam_v1_service_account" "robot" {
  parent_id = %[2]q
  name      = "robot"
}

resource "nebius_iam_v1_group" "team" {
  parent_id = %[1]q
  name      = "team"
}

resource "nebius_iam_v1_group_membership" "robot_member" {
  parent_id = nebius_iam_v1_group.team.id
  member_id = nebius_iam_v1_service_account.robot.id
}

resource "nebius_vpc_v1_network" "net" {
  parent_id = %[2]q
  name      = "net"
}

resource "nebius_vpc_v1_subnet" "sub" {
  parent_id          = %[2]q
  name               = "sub"
  network_id         = nebius_vpc_v1_network.net.id
  ipv4_private_pools = { pools = [{ cidrs = [{ cidr = "/24" }] }] }
}

resource "nebius_compute_v1_disk" "disk" {
  parent_id      = %[2]q
  name           = "disk"
  type           = "NETWORK_SSD"
  size_gibibytes = 10
}

resource "nebius_kms_v1_symmetric_key" "key" {
  parent_id = %[2]q
  name      = "key"
  algorithm = "AES_256"
}

resource "nebius_mysterybox_v1_secret" "secret" {
  parent_id = %[2]q
  name      = "secret"
  secret_version = {
    set_primary = true
    payload     = [{ key = "username", string_value = "alice" }]
  }
}

resource "nebius_storage_v1_bucket" "bucket" {
  parent_id = %[2]q
  name      = "%[3]s-bucket" # bucket names are global S3 names, like on Nebius
}

output "network_id" { value = nebius_vpc_v1_network.net.id }
`, tenantID, projectID, name)
}

var wantCreate = map[string]string{
	"nebius_iam_v1_service_account.robot":         "create",
	"nebius_iam_v1_group.team":                    "create",
	"nebius_iam_v1_group_membership.robot_member": "create",
	"nebius_vpc_v1_network.net":                   "create",
	"nebius_vpc_v1_subnet.sub":                    "create",
	"nebius_compute_v1_disk.disk":                 "create",
	"nebius_kms_v1_symmetric_key.key":             "create",
	"nebius_mysterybox_v1_secret.secret":          "create",
	"nebius_storage_v1_bucket.bucket":             "create",
}

// TestParallelSandboxes applies the same Terraform configuration in two
// sandboxes of one mocker at the same time, checks that neither sees the
// other, then deletes both sandboxes (without terraform destroy) and requires
// the purge to leave nothing behind.
func TestParallelSandboxes(t *testing.T) {
	inst := testkit.StartT(t,
		[]mocker.Module{iam.New(), vpc.New(), compute.New(), kms.New(), mysterybox.New(), storage.New(storage.WithS3Listen("off"))},
		testkit.WithAuthz(authz.ModeEnforce), testkit.WithAuthnRequired())

	boxes := []testkit.Sandbox{inst.CreateSandbox(t, "tf-a"), inst.CreateSandbox(t, "tf-b")}
	networkIDs := make([]string, len(boxes))

	// terraform init of two runs at once would race on the shared provider
	// plugin cache (a Terraform limitation, not a mocker one), so the runs are
	// initialised one after the other; plan and apply then run concurrently.
	runs := make([]*tfharness.Run, len(boxes))
	for i, sb := range boxes {
		runs[i] = tfharness.New(t, inst.Addr, sb.Token)
		runs[i].Write(t, sandboxHCL(sb.Name, sb.TenantID, sb.ProjectID))
		runs[i].Init(t)
	}

	t.Run("apply", func(t *testing.T) {
		for i, sb := range boxes {
			t.Run(sb.Name, func(t *testing.T) {
				t.Parallel()
				r := runs[i]
				r.ExpectPlan(t, maps.Clone(wantCreate))
				r.Apply(t)
				r.ExpectNoChanges(t)
				networkIDs[i] = r.Output(t, "network_id")
			})
		}
	})
	if t.Failed() {
		t.FailNow()
	}

	// Isolation: each sandbox's token reads its own network and not the other's.
	for i, sb := range boxes {
		other := boxes[1-i]
		_, err := vpcsvc.NewNetworkService(inst.SDKAs(t, other.Token)).Get(t.Context(), &vpcpb.GetNetworkRequest{Id: networkIDs[i]})
		if c := status.Code(err); c != codes.NotFound && c != codes.PermissionDenied {
			t.Errorf("%s reading %s's network %s: code %v (err %v), want NotFound or PermissionDenied", other.Name, sb.Name, networkIDs[i], c, err)
		}
		if _, err := vpcsvc.NewNetworkService(inst.SDKAs(t, sb.Token)).Get(t.Context(), &vpcpb.GetNetworkRequest{Id: networkIDs[i]}); err != nil {
			t.Errorf("%s reading its own network: %v", sb.Name, err)
		}
	}

	for _, sb := range boxes {
		if left := inst.DeleteSandbox(t, sb.Name); len(left) != 0 {
			t.Errorf("sandbox %s left %d records behind: %+v", sb.Name, len(left), left)
		}
	}
}
