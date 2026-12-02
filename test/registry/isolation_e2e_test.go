//go:build e2e_registry

package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nebius/gosdk"
	registrypb "github.com/nebius/gosdk/proto/nebius/registry/v1"
	registrysvc "github.com/nebius/gosdk/services/nebius/registry/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/test/internal/nebiuscli"
)

// sandbox is one isolated tenant created through the mocker's sandbox API.
type sandbox struct {
	tenantID, projectID, adminToken string
	sdk                             *gosdk.SDK // admin of the sandbox
}

// createSandbox creates a sandbox with one project over plain HTTP on the gRPC
// edge (addr) and deletes it when the test ends.
func createSandbox(t *testing.T, inst *testkit.Instance, name string) *sandbox {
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
		t.Fatalf("create sandbox %s: %v", name, err)
	}
	defer func() { _ = resp.Body.Close() }() // fully decoded below
	if resp.StatusCode/100 != 2 {
		t.Fatalf("create sandbox %s: HTTP %d", name, resp.StatusCode)
	}
	var out struct {
		TenantID   string   `json:"tenant_id"`
		ProjectIDs []string `json:"project_ids"`
		Token      string   `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode sandbox %s: %v", name, err)
	}
	if out.TenantID == "" || len(out.ProjectIDs) != 1 || out.Token == "" {
		t.Fatalf("sandbox %s response incomplete: %+v", name, out)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		del, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/"+out.TenantID, http.NoBody)
		if err != nil {
			return
		}
		if r, err := http.DefaultClient.Do(del); err == nil { // best-effort cleanup
			_ = r.Body.Close()
		}
	})
	return &sandbox{tenantID: out.TenantID, projectID: out.ProjectIDs[0], adminToken: out.Token, sdk: inst.SDKAs(t, out.Token)}
}

// TestSandboxRegistryIsolation runs two sandboxes in one mocker container and
// proves that sandbox A's credentials can neither pull from, push to, list nor
// see sandbox B's registry, through docker and through the Go SDK, while A's
// own registry works.
func TestSandboxRegistryIsolation(t *testing.T) {
	e := envFromMake(t)
	d := newDockerEnv(t)
	grpcPort, dockerPort := freePort(t), freePort(t)
	startMocker(t, d, e, map[string]string{"REGISTRY_LISTEN": ":" + itoa(dockerPort)},
		"-p", fmt.Sprintf("127.0.0.1:%d:4566", grpcPort), "-p", fmt.Sprintf("127.0.0.1:%d:%d", dockerPort, dockerPort))
	inst := &testkit.Instance{Addr: fmt.Sprintf("127.0.0.1:%d", grpcPort)}
	a, b := createSandbox(t, inst, "iso-a-"+randomSuffix(t)), createSandbox(t, inst, "iso-b-"+randomSuffix(t))
	regsA, regsB := registrysvc.NewRegistryService(a.sdk), registrysvc.NewRegistryService(b.sdk)
	artifactsB := registrysvc.NewArtifactService(b.sdk)
	regA, regB := createRegistry(t, regsA, a.projectID), createRegistry(t, regsB, b.projectID)
	idA, idB := regA.GetMetadata().GetId(), regB.GetMetadata().GetId()
	fqdn := regB.GetStatus().GetRegistryFqdn()
	if want := fmt.Sprintf("127.0.0.1:%d", dockerPort); fqdn != want || regA.GetStatus().GetRegistryFqdn() != want {
		t.Fatalf("registry_fqdn = %q / %q, want %q", fqdn, regA.GetStatus().GetRegistryFqdn(), want)
	}
	imageA := fmt.Sprintf("%s/%s/hello", fqdn, strings.TrimPrefix(idA, "registry-"))
	imageB := fmt.Sprintf("%s/%s/hello", fqdn, strings.TrimPrefix(idB, "registry-"))
	tag := "v" + randomSuffix(t)
	refB, refA, intruder := imageB+":"+tag, imageA+":"+tag, imageB+":intruder"
	t.Cleanup(func() { // best-effort local image cleanup
		_, _ = d.try(context.WithoutCancel(t.Context()), "rmi", "-f", refB, refA, intruder)
	})

	cliFor := func(sb *sandbox) *nebiuscli.CLI {
		return nebiuscli.New(t, nebiuscli.Profile{Addr: inst.Addr, Token: sb.adminToken, ParentID: sb.projectID, TenantID: sb.tenantID})
	}

	// B pushes an image to its own registry.
	login(t, d, cliFor(b), fqdn)
	d.buildImage(t, refB)
	out := d.run(t, "push", refB)
	m := pushedDigest.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("docker push (B) printed no digest:\n%s", out)
	}
	assertPushed(t, artifactsB, idB, m[1], tag)

	// A logs in with its own token.
	d.run(t, "rmi", refB)
	login(t, d, cliFor(a), fqdn)

	// docker pull of B's image is refused.
	if out, err := d.try(t.Context(), "pull", refB); err == nil || !deniedOutput(out) {
		t.Errorf("A pull of B's image: err=%v output:\n%s\nwant denied/unauthorized/not found", err, out)
	}
	// docker push into B's registry namespace is refused.
	d.buildImage(t, intruder)
	if out, err := d.try(t.Context(), "push", intruder); err == nil || !strings.Contains(strings.ToLower(out), "denied") {
		t.Errorf("A push into B's registry: err=%v output:\n%s\nwant denied", err, out)
	}
	// A's own registry works with the same credentials.
	d.buildImage(t, refA)
	outA := d.run(t, "push", refA)
	mA := pushedDigest.FindStringSubmatch(outA)
	if mA == nil {
		t.Fatalf("docker push (A) printed no digest:\n%s", outA)
	}
	assertPushed(t, registrysvc.NewArtifactService(a.sdk), idA, mA[1], tag)

	// The Go SDK as A: B's artifacts are forbidden, B's registry is invisible.
	artifactsA, registriesA := registrysvc.NewArtifactService(a.sdk), registrysvc.NewRegistryService(a.sdk)
	listed := false
	for art, err := range artifactsA.Filter(t.Context(), &registrypb.ListArtifactsRequest{ParentId: idB}) {
		listed = true
		if got := status.Code(err); got != codes.PermissionDenied {
			t.Errorf("A ArtifactService.List(B's registry): code %v (%v, artifact %v), want PermissionDenied", got, err, art)
		}
		break
	}
	if !listed {
		t.Error("A ArtifactService.List(B's registry) returned nothing, want PermissionDenied")
	}
	if _, err := registriesA.Get(t.Context(), &registrypb.GetRegistryRequest{Id: idB}); status.Code(err) != codes.NotFound {
		t.Errorf("A RegistryService.Get(B's registry): %v, want NotFound", err)
	}

	// B's image is untouched: nothing from A landed in it.
	for art, err := range artifactsB.Filter(t.Context(), &registrypb.ListArtifactsRequest{ParentId: idB}) {
		if err != nil {
			t.Fatalf("B ArtifactService.List: %v", err)
		}
		if !strings.EqualFold(art.GetDigest(), m[1]) || len(art.GetTags()) != 1 || art.GetTags()[0] != tag {
			t.Errorf("B registry holds unexpected artifact %s@%s tags %v", art.GetName(), art.GetDigest(), art.GetTags())
		}
	}
}

func deniedOutput(out string) bool {
	out = strings.ToLower(out)
	return strings.Contains(out, "denied") || strings.Contains(out, "unauthorized") || strings.Contains(out, "not found")
}
