// Package sandbox tests multi-tenant sandboxes end to end with the official
// Go SDK: the admin API, sandbox tokens (and auto-provisioning), isolation
// between two sandboxes, and deletion that leaves nothing behind.
package sandbox

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"
	iampb "github.com/nebius/gosdk/proto/nebius/iam/v1"
	kmspb "github.com/nebius/gosdk/proto/nebius/kms/v1"
	mysteryboxpb "github.com/nebius/gosdk/proto/nebius/mysterybox/v1"
	storagepb "github.com/nebius/gosdk/proto/nebius/storage/v1"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"
	computesvc "github.com/nebius/gosdk/services/nebius/compute/v1"
	iamsvc "github.com/nebius/gosdk/services/nebius/iam/v1"
	kmssvc "github.com/nebius/gosdk/services/nebius/kms/v1"
	mysteryboxsvc "github.com/nebius/gosdk/services/nebius/mysterybox/v1"
	storagesvc "github.com/nebius/gosdk/services/nebius/storage/v1"
	vpcsvc "github.com/nebius/gosdk/services/nebius/vpc/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/services/ai"
	"github.com/kfirgollan/NebiusMocker/services/applications"
	"github.com/kfirgollan/NebiusMocker/services/audit"
	"github.com/kfirgollan/NebiusMocker/services/billing"
	"github.com/kfirgollan/NebiusMocker/services/capacity"
	"github.com/kfirgollan/NebiusMocker/services/compute"
	"github.com/kfirgollan/NebiusMocker/services/dns"
	"github.com/kfirgollan/NebiusMocker/services/iam"
	"github.com/kfirgollan/NebiusMocker/services/kms"
	"github.com/kfirgollan/NebiusMocker/services/mk8s"
	"github.com/kfirgollan/NebiusMocker/services/mspmlflow"
	"github.com/kfirgollan/NebiusMocker/services/msppostgresql"
	"github.com/kfirgollan/NebiusMocker/services/mysterybox"
	"github.com/kfirgollan/NebiusMocker/services/quotas"
	"github.com/kfirgollan/NebiusMocker/services/registry"
	"github.com/kfirgollan/NebiusMocker/services/storage"
	"github.com/kfirgollan/NebiusMocker/services/tunnel"
	"github.com/kfirgollan/NebiusMocker/services/vpc"
)

// modules are every area of the all-in-one binary: a sandbox delete must
// leave zero records behind in all of them.
func modules() []mocker.Module {
	return []mocker.Module{
		iam.New(), compute.New(), registry.New(), kms.New(), storage.New(), mysterybox.New(), vpc.New(), ai.New(),
		audit.New(), dns.New(), mk8s.New(), applications.New(), tunnel.New(), capacity.New(), billing.New(),
		quotas.New(), mspmlflow.New(), msppostgresql.New(),
	}
}

// localListeners moves the data-plane listeners to free loopback ports.
func localListeners(c *config.Config) {
	c.Storage.S3Listen = "127.0.0.1:0"
	c.AI.Listen = "127.0.0.1:0"
	c.AI.TCPListen = "127.0.0.1:0"
	c.DNS.Listen = "127.0.0.1:0"
}

func start(t *testing.T, opts ...testkit.Option) *testkit.Instance {
	t.Helper()
	return startWith(t, modules(), opts...)
}

func startWith(t *testing.T, mods []mocker.Module, opts ...testkit.Option) *testkit.Instance {
	t.Helper()
	opts = append([]testkit.Option{
		testkit.WithAuthz(authz.ModeEnforce), testkit.WithAuthnRequired(), testkit.WithConfig(localListeners),
	}, opts...)
	return testkit.StartT(t, mods, opts...)
}

// done waits for an operation started by the call it wraps and returns its resource ID.
func done(t *testing.T) func(op operations.Operation, err error) string {
	t.Helper()
	return func(op operations.Operation, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := op.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		return op.ResourceID()
	}
}

func code(err error) codes.Code { return status.Code(err) }

func md(parent, name string) *commonpb.ResourceMetadata {
	return &commonpb.ResourceMetadata{ParentId: parent, Name: name}
}

// workload creates a few resources in the sandbox with its own token, the way
// an agent's test would, and returns a service account ID.
func workload(t *testing.T, sdk *gosdk.SDK, sb testkit.Sandbox) string {
	t.Helper()
	ctx := t.Context()
	netID := done(t)(vpcsvc.NewNetworkService(sdk).Create(ctx, &vpcpb.CreateNetworkRequest{
		Metadata: md(sb.ProjectID, "net"), Spec: &vpcpb.NetworkSpec{},
	}))
	done(t)(vpcsvc.NewSubnetService(sdk).Create(ctx, &vpcpb.CreateSubnetRequest{
		Metadata: md(sb.ProjectID, "subnet"), Spec: &vpcpb.SubnetSpec{NetworkId: netID},
	}))
	done(t)(computesvc.NewDiskService(sdk).Create(ctx, &computepb.CreateDiskRequest{
		Metadata: md(sb.ProjectID, "data"),
		Spec: &computepb.DiskSpec{
			Type: computepb.DiskSpec_NETWORK_SSD, Size: &computepb.DiskSpec_SizeGibibytes{SizeGibibytes: 16},
		},
	}))
	done(t)(kmssvc.NewSymmetricKeyService(sdk).Create(ctx, &kmspb.CreateSymmetricKeyRequest{
		Metadata: md(sb.ProjectID, "key"), Spec: &kmspb.SymmetricKeySpec{Algorithm: kmspb.SymmetricAlgorithm_AES_256},
	}))
	done(t)(mysteryboxsvc.NewSecretService(sdk).Create(ctx, &mysteryboxpb.CreateSecretRequest{
		Metadata: md(sb.ProjectID, "secret"),
		Spec: &mysteryboxpb.SecretSpec{SecretVersion: &mysteryboxpb.SecretVersionSpec{Payload: []*mysteryboxpb.Payload{{
			Key: "password", Payload: &mysteryboxpb.Payload_StringValue{StringValue: "s3cret"},
		}}}},
	}))
	// Bucket names are global, as in S3.
	done(t)(storagesvc.NewBucketService(sdk).Create(ctx, &storagepb.CreateBucketRequest{
		Metadata: md(sb.ProjectID, sb.Name+"-bucket"), Spec: &storagepb.BucketSpec{},
	}))
	saID := done(t)(iamsvc.NewServiceAccountService(sdk).Create(ctx, &iampb.CreateServiceAccountRequest{
		Metadata: md(sb.ProjectID, "robot"), Spec: &iampb.ServiceAccountSpec{},
	}))
	done(t)(iamsvc.NewGroupService(sdk).Create(ctx, &iampb.CreateGroupRequest{
		Metadata: md(sb.TenantID, "team"), Spec: &iampb.GroupSpec{},
	}))
	admins, err := iamsvc.NewGroupService(sdk).GetByName(ctx, &iampb.GetGroupByNameRequest{ParentId: sb.TenantID, Name: "admins"})
	if err != nil {
		t.Fatal(err)
	}
	done(t)(iamsvc.NewGroupMembershipService(sdk).Create(ctx, &iampb.CreateGroupMembershipRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: admins.GetMetadata().GetId()},
		Spec:     &iampb.GroupMembershipSpec{MemberId: saID},
	}))
	return saID
}

func TestTwoSandboxesAreIsolatedAndDeleteCleanly(t *testing.T) {
	t.Parallel()
	inst := start(t)
	a := inst.CreateSandbox(t, "agent-a")
	b := inst.CreateSandbox(t, "agent-b", config.ProjectSeed{Name: "main"}, config.ProjectSeed{Name: "west", Region: "eu-west1"})
	if a.TenantID == b.TenantID || a.TenantID == inst.TenantID || len(b.ProjectIDs) != 2 {
		t.Fatalf("sandboxes a=%+v b=%+v share IDs or miss projects", a, b)
	}
	sdkA, sdkB := inst.SDKAs(t, a.Token), inst.SDKAs(t, b.Token)
	ctx := t.Context()

	// Each agent discovers its tenant and project like a real user.
	prof, err := iamsvc.NewProfileService(sdkA).Get(ctx, &iampb.GetProfileRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := prof.GetUserProfile().GetTenants(); len(got) != 1 || got[0].GetTenantId() != a.TenantID {
		t.Fatalf("profile tenants = %v, want only %s", got, a.TenantID)
	}
	projects, err := iamsvc.NewProjectService(sdkA).List(ctx, &iampb.ListProjectsRequest{ParentId: a.TenantID})
	if err != nil {
		t.Fatal(err)
	}
	if len(projects.GetItems()) != 1 || projects.GetItems()[0].GetMetadata().GetId() != a.ProjectID {
		t.Fatalf("projects of %s = %v, want [%s]", a.TenantID, projects.GetItems(), a.ProjectID)
	}

	// The same names in both sandboxes do not collide.
	saA := workload(t, sdkA, a)
	saB := workload(t, sdkB, b)
	membersA := iamsvc.NewGroupMembershipService(sdkA)
	if got, err := membersA.ListMemberOf(ctx, &iampb.ListMemberOfRequest{SubjectId: saA}); err != nil || len(got.GetItems()) != 1 {
		t.Fatalf("A lists its own SA's groups = %v, %v; want admins", got.GetItems(), err)
	}
	if _, err := membersA.ListMemberOf(ctx, &iampb.ListMemberOfRequest{SubjectId: saB}); code(err) != codes.PermissionDenied && code(err) != codes.NotFound {
		t.Fatalf("A lists B's SA's groups: err = %v, want PermissionDenied or NotFound", err)
	}

	// B cannot see or touch A's resources, nor the default tenant's.
	sasB := iamsvc.NewServiceAccountService(sdkB)
	if _, err := sasB.Get(ctx, &iampb.GetServiceAccountRequest{Id: saA}); code(err) != codes.PermissionDenied && code(err) != codes.NotFound {
		t.Fatalf("B Get A's service account: err = %v, want PermissionDenied or NotFound", err)
	}
	if _, err := sasB.List(ctx, &iampb.ListServiceAccountRequest{ParentId: inst.ProjectID}); code(err) != codes.PermissionDenied {
		t.Fatalf("B lists the default project: err = %v, want PermissionDenied", err)
	}
	tenants, err := iamsvc.NewTenantService(sdkB).List(ctx, &iampb.ListTenantsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if ids := tenantIDs(tenants.GetItems()); !slices.Equal(ids, []string{b.TenantID}) {
		t.Fatalf("B lists tenants %v, want only its own %s", ids, b.TenantID)
	}
	// The default dev admin has no role in a sandbox either.
	if _, err := iamsvc.NewServiceAccountService(inst.SDK(t)).Get(ctx, &iampb.GetServiceAccountRequest{Id: saA}); code(err) != codes.PermissionDenied && code(err) != codes.NotFound {
		t.Fatalf("default admin Get A's service account: err = %v, want PermissionDenied or NotFound", err)
	}

	// The viewer token reads but cannot write.
	viewer := inst.SDKAs(t, a.Tokens["viewer"])
	if _, err := iamsvc.NewServiceAccountService(viewer).Get(ctx, &iampb.GetServiceAccountRequest{Id: saA}); err != nil {
		t.Fatalf("viewer Get: %v", err)
	}
	if _, err := iamsvc.NewServiceAccountService(viewer).Create(ctx, &iampb.CreateServiceAccountRequest{Metadata: md(a.ProjectID, "nope"), Spec: &iampb.ServiceAccountSpec{}}); code(err) != codes.PermissionDenied {
		t.Fatalf("viewer Create: err = %v, want PermissionDenied", err)
	}

	if left := inst.DeleteSandbox(t, a.Name); len(left) != 0 {
		t.Fatalf("delete %s left records: %+v", a.Name, left)
	}
	if st := inst.SandboxAPI(t, http.MethodGet, a.TenantID, nil, nil); st != http.StatusNotFound {
		t.Fatalf("GET deleted sandbox: status %d, want 404", st)
	}
	// B is untouched and keeps working.
	if _, err := iamsvc.NewServiceAccountService(sdkB).GetByName(ctx, &iampb.GetServiceAccountByNameRequest{ParentId: b.ProjectID, Name: "robot"}); err != nil {
		t.Fatalf("B after A's delete: %v", err)
	}
	if left := inst.DeleteSandbox(t, b.TenantID); len(left) != 0 {
		t.Fatalf("delete %s left records: %+v", b.Name, left)
	}

	// Recreating a deleted sandbox yields the same IDs and an empty tenant
	// where the same workload fits again (no stale names or indexes).
	again := inst.CreateSandbox(t, "agent-a")
	if again.TenantID != a.TenantID || again.ProjectID != a.ProjectID {
		t.Fatalf("recreated sandbox = %+v, want the IDs of %+v", again, a)
	}
	workload(t, inst.SDKAs(t, again.Token), again)
	if left := inst.DeleteSandbox(t, again.Name); len(left) != 0 {
		t.Fatalf("delete recreated sandbox left records: %+v", left)
	}
}

func tenantIDs(items []*iampb.Container) []string {
	var out []string
	for _, c := range items {
		out = append(out, c.GetMetadata().GetId())
	}
	slices.Sort(out)
	return out
}

func TestCreateIsIdempotent(t *testing.T) {
	t.Parallel()
	inst := start(t)
	var first, second mocker.SandboxView
	req := mocker.CreateSandboxRequest{Name: "idem"}
	if st := inst.SandboxAPI(t, http.MethodPost, "", req, &first); st != http.StatusCreated {
		t.Fatalf("first POST: %d, want 201", st)
	}
	req.Projects = []mocker.SandboxProject{{Name: "default"}, {Name: "extra"}}
	if st := inst.SandboxAPI(t, http.MethodPost, "", req, &second); st != http.StatusOK {
		t.Fatalf("second POST: %d, want 200", st)
	}
	if second.TenantID != first.TenantID || len(second.ProjectIDs) != 2 || second.ProjectIDs[0] != first.ProjectIDs[0] {
		t.Fatalf("second = %+v, want first %+v plus the extra project", second, first)
	}
	if first.Tokens["editor"] != "nmock-sandbox:idem:editor" || first.Token != "nmock-sandbox:idem" {
		t.Fatalf("tokens = %v", first.Tokens)
	}
	var list mocker.SandboxListView
	inst.SandboxAPI(t, http.MethodGet, "", nil, &list)
	if len(list.Sandboxes) != 1 || list.Sandboxes[0].TenantID != first.TenantID {
		t.Fatalf("GET list = %+v", list)
	}
}

func TestAPIErrors(t *testing.T) {
	t.Parallel()
	inst := start(t)
	for _, tc := range []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodPost, "", mocker.CreateSandboxRequest{Name: "Bad_Name"}, http.StatusBadRequest},
		{http.MethodPost, "", mocker.CreateSandboxRequest{Name: "default"}, http.StatusBadRequest},
		{http.MethodPost, "", map[string]any{"name": "x", "ttl": "1h"}, http.StatusBadRequest}, // unknown option
		{http.MethodPost, "", mocker.CreateSandboxRequest{Name: "r", Projects: []mocker.SandboxProject{{Name: "p", Region: "mars-1"}}}, http.StatusBadRequest},
		{http.MethodDelete, config.DefaultTenantID, nil, http.StatusBadRequest},
		{http.MethodDelete, "default", nil, http.StatusBadRequest},
		{http.MethodDelete, "missing", nil, http.StatusNotFound},
		{http.MethodGet, "missing", nil, http.StatusNotFound},
	} {
		if got := inst.SandboxAPI(t, tc.method, tc.path, tc.body, nil); got != tc.want {
			t.Errorf("%s %q %v: status %d, want %d", tc.method, tc.path, tc.body, got, tc.want)
		}
	}
}

func TestSandboxesNeedEnforce(t *testing.T) {
	t.Parallel()
	inst := testkit.StartT(t, modules(), testkit.WithAuthz(authz.ModeAudit))
	if st := inst.SandboxAPI(t, http.MethodPost, "", mocker.CreateSandboxRequest{Name: "x"}, nil); st != http.StatusPreconditionFailed {
		t.Fatalf("POST under audit: status %d, want 412", st)
	}
	_, err := iamsvc.NewProfileService(inst.SDKAs(t, "nmock-sandbox:x")).Get(t.Context(), &iampb.GetProfileRequest{})
	if code(err) != codes.FailedPrecondition {
		t.Fatalf("sandbox token under audit: err = %v, want FailedPrecondition naming the setting", err)
	}
	if s, _ := status.FromError(err); !strings.Contains(s.Message(), "NEBIUS_MOCKER_AUTHZ=enforce") {
		t.Fatalf("error %q does not name NEBIUS_MOCKER_AUTHZ=enforce", s.Message())
	}
}

func TestAutoProvisionOnFirstUse(t *testing.T) {
	t.Parallel()
	inst := startWith(t, []mocker.Module{iam.New(), vpc.New()})
	sdk := inst.SDKAs(t, "nmock-sandbox:auto-1")
	prof, err := iamsvc.NewProfileService(sdk).Get(t.Context(), &iampb.GetProfileRequest{})
	if err != nil {
		t.Fatal(err)
	}
	tenantID := prof.GetUserProfile().GetTenants()[0].GetTenantId()
	var v mocker.SandboxView
	if st := inst.SandboxAPI(t, http.MethodGet, "auto-1", nil, &v); st != http.StatusOK || v.TenantID != tenantID {
		t.Fatalf("GET auto-1: %d %+v, want tenant %s", st, v, tenantID)
	}
	projects, err := iamsvc.NewProjectService(sdk).List(t.Context(), &iampb.ListProjectsRequest{ParentId: tenantID})
	if err != nil || len(projects.GetItems()) != 1 || projects.GetItems()[0].GetMetadata().GetName() != "default" {
		t.Fatalf("projects = %v, %v; want the default project", projects.GetItems(), err)
	}
	// The default VPC setup exists, as in the seeded project.
	if _, err := vpcsvc.NewNetworkService(sdk).GetByName(t.Context(), &vpcpb.GetNetworkByNameRequest{
		ParentId: v.ProjectIDs[0], Name: "default-network",
	}); err != nil {
		t.Fatalf("default-network of the sandbox project: %v", err)
	}
	if _, err := iamsvc.NewProfileService(inst.SDKAs(t, "nmock-sandbox:auto-1:owner")).Get(t.Context(), &iampb.GetProfileRequest{}); code(err) != codes.Unauthenticated {
		t.Fatalf("bad role suffix: err = %v, want Unauthenticated", err)
	}
}

func TestAutoProvisionOff(t *testing.T) {
	t.Parallel()
	inst := start(t, testkit.WithConfig(func(c *config.Config) { c.Sandbox.AutoProvision = false }))
	sdk := inst.SDKAs(t, "nmock-sandbox:manual")
	if _, err := iamsvc.NewProfileService(sdk).Get(t.Context(), &iampb.GetProfileRequest{}); code(err) != codes.Unauthenticated {
		t.Fatalf("unknown sandbox without auto-provisioning: err = %v, want Unauthenticated", err)
	}
	inst.CreateSandbox(t, "manual")
	if _, err := iamsvc.NewProfileService(sdk).Get(t.Context(), &iampb.GetProfileRequest{}); err != nil {
		t.Fatalf("after POST: %v", err)
	}
}

func TestDeleteRefusedWhileOperationsRun(t *testing.T) {
	t.Parallel()
	clk := clock.NewManual(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	inst := start(t, testkit.WithClock(clk), testkit.WithOperationDelay(time.Minute))
	sb := inst.CreateSandbox(t, "busy")
	op, err := iamsvc.NewServiceAccountService(inst.SDKAs(t, sb.Token)).Create(t.Context(), &iampb.CreateServiceAccountRequest{
		Metadata: md(sb.ProjectID, "slow"), Spec: &iampb.ServiceAccountSpec{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if st := inst.SandboxAPI(t, http.MethodDelete, sb.Name, nil, nil); st != http.StatusConflict {
		t.Fatalf("DELETE with a running operation: %d, want 409", st)
	}
	clk.Advance(2 * time.Minute)
	if _, err := op.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left := inst.DeleteSandbox(t, sb.Name); len(left) != 0 {
		t.Fatalf("leftovers: %+v", left)
	}
}
