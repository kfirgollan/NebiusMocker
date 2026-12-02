//go:build e2e

// Package isolation proves that two tenants sharing one mocker cannot see or
// touch each other's resources through the official Go SDK.
package isolation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/nebius/gosdk"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	commonv1alpha1pb "github.com/nebius/gosdk/proto/nebius/common/v1alpha1"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/nid"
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

// loopback makes data-plane listeners pick a free port instead of the fixed
// default, so parallel test binaries do not collide.
const loopback = "127.0.0.1:0"

// startMocker runs every module exactly as cmd/nebius-mocker lists them, with
// authentication required, authorization enforced and random IDs, so the
// tenants are separated only by the product's own checks.
func startMocker(t *testing.T) *testkit.Instance {
	t.Helper()
	inst, _ := startMockerDNS(t)
	return inst
}

// startMockerDNS is startMocker that also returns the DNS module, whose
// DNSAddr is the responder's address.
func startMockerDNS(t *testing.T) (*testkit.Instance, *dns.Module) {
	t.Helper()
	dnsMod := dns.New(dns.WithListen(loopback))
	mods := []mocker.Module{
		iam.New(), compute.New(), registry.New(), kms.New(), storage.New(storage.WithS3Listen(loopback)), mysterybox.New(), vpc.New(),
		ai.New(ai.WithListen(loopback), ai.WithTLSDir(t.TempDir())), audit.New(), dnsMod, mk8s.New(), applications.New(), tunnel.New(), capacity.New(), billing.New(),
		quotas.New(), mspmlflow.New(), msppostgresql.New(),
	}
	inst := testkit.StartT(t, mods,
		testkit.WithAuthnRequired(), testkit.WithAuthz(authz.ModeEnforce),
		testkit.WithConfig(func(c *config.Config) { c.IDMode = nid.Random }),
	)
	return inst, dnsMod
}

// sandbox is one isolated tenant with a single project and its own SDK.
type sandbox struct {
	TenantID  string
	ProjectID string
	Token     string
	SDK       *gosdk.SDK
	// Ops is the common.v1 OperationService authenticated as this sandbox.
	Ops commonpb.OperationServiceClient
	// OpsAlpha is the deprecated common.v1alpha1 OperationService, which the
	// MSP services hand out operations of.
	OpsAlpha commonv1alpha1pb.OperationServiceClient //nolint:staticcheck // SA1019: see import
}

type sandboxResponse struct {
	TenantID   string            `json:"tenant_id"`
	ProjectIDs []string          `json:"project_ids"`
	Token      string            `json:"token"`
	Tokens     map[string]string `json:"tokens"`
}

// newSandbox creates a sandbox through the mocker's HTTP admin API and
// deletes it when the test ends.
func newSandbox(t *testing.T, inst *testkit.Instance, name string) sandbox {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"name":     name,
		"projects": []map[string]string{{"name": "default", "region": "eu-north1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + inst.Addr + "/_mocker/sandboxes"
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", base, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST %s = %d, want 200/201: %s", base, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var sr sandboxResponse
	if err := json.Unmarshal(raw, &sr); err != nil {
		t.Fatalf("decode sandbox response %q: %v", raw, err)
	}
	if sr.TenantID == "" || len(sr.ProjectIDs) != 1 || sr.Token == "" {
		t.Fatalf("sandbox response %s lacks tenant, one project or token", raw)
	}
	t.Cleanup(func() {
		del, err := http.NewRequestWithContext(context.WithoutCancel(t.Context()), http.MethodDelete, base+"/"+sr.TenantID, http.NoBody)
		if err != nil {
			t.Errorf("build DELETE sandbox %s: %v", sr.TenantID, err)
			return
		}
		r, err := http.DefaultClient.Do(del)
		if err != nil {
			t.Errorf("DELETE sandbox %s: %v", sr.TenantID, err)
			return
		}
		_ = r.Body.Close()
	})

	conn, err := grpc.NewClient(inst.Addr, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			return invoker(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+sr.Token), method, req, reply, cc, opts...)
		}))
	if err != nil {
		t.Fatalf("dial %s: %v", inst.Addr, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return sandbox{
		TenantID: sr.TenantID, ProjectID: sr.ProjectIDs[0], Token: sr.Token,
		SDK: inst.SDKAs(t, sr.Token), Ops: commonpb.NewOperationServiceClient(conn),
		OpsAlpha: commonv1alpha1pb.NewOperationServiceClient(conn), //nolint:staticcheck // SA1019: see import

	}
}

// twoSandboxes returns sandboxes A and B on one mocker, named after the test.
func twoSandboxes(t *testing.T, inst *testkit.Instance) (a, b sandbox) {
	t.Helper()
	// Sandbox names are 1-50 characters: a readable prefix of the test name
	// plus a hash of all of it keeps them unique.
	suffix := strings.ToLower(strings.NewReplacer("/", "-", "_", "-", " ", "-").Replace(t.Name()))
	h := fnv.New32a()
	_, _ = h.Write([]byte(t.Name())) // hash.Hash.Write never fails
	suffix = fmt.Sprintf("%s-%08x", strings.TrimRight(suffix[:min(len(suffix), 30)], "-"), h.Sum32())
	a = newSandbox(t, inst, "iso-a-"+suffix)
	b = newSandbox(t, inst, "iso-b-"+suffix)
	return a, b
}
