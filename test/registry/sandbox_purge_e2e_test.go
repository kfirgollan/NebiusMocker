//go:build e2e_registry

package registry

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	registrypb "github.com/nebius/gosdk/proto/nebius/registry/v1"
	registrysvc "github.com/nebius/gosdk/services/nebius/registry/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/test/internal/nebiuscli"
)

// harborGet calls Harbor's REST API from the host with the admin credentials
// and returns the status code and body.
func harborGet(t *testing.T, e e2eEnv, path string) (status int, body []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, e.harborURL+"/api/v2.0"+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth(e.harborUser, e.harborPass)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Harbor GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }() // read fully below
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("Harbor GET %s: read: %v", path, err)
	}
	return resp.StatusCode, body
}

// harborRepos returns the repositories of a Harbor project; the project must exist.
func harborRepos(t *testing.T, e e2eEnv, project string) []string {
	t.Helper()
	status, body := harborGet(t, e, "/projects/"+project+"/repositories")
	if status != http.StatusOK {
		t.Fatalf("Harbor repositories of %s: status %d %s", project, status, body)
	}
	var repos []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &repos); err != nil {
		t.Fatalf("decode repositories: %v", err)
	}
	var names []string
	for _, r := range repos {
		names = append(names, r.Name)
	}
	return names
}

func harborProjectExists(t *testing.T, e e2eEnv, project string) bool {
	t.Helper()
	status, body := harborGet(t, e, "/projects/"+project)
	switch status {
	case http.StatusOK:
		return true
	case http.StatusNotFound:
		return false
	}
	t.Fatalf("Harbor project %s: status %d %s", project, status, body)
	return false
}

// TestSandboxPurgeRemovesHarborProjects creates a registry with a pushed image
// in each of two sandboxes and deletes sandbox A: its Harbor project (with the
// repository) must be gone, B's must remain and still serve pulls.
func TestSandboxPurgeRemovesHarborProjects(t *testing.T) {
	e := envFromMake(t)
	d := newDockerEnv(t)
	grpcPort, dockerPort := freePort(t), freePort(t)
	startMocker(t, d, e, map[string]string{"REGISTRY_LISTEN": ":" + itoa(dockerPort)},
		"-p", fmt.Sprintf("127.0.0.1:%d:4566", grpcPort), "-p", fmt.Sprintf("127.0.0.1:%d:%d", dockerPort, dockerPort))
	edge := &testkit.Instance{Addr: fmt.Sprintf("127.0.0.1:%d", grpcPort)}
	sbA, sbB := edge.CreateSandbox(t, "purge-a-"+randomSuffix(t)), edge.CreateSandbox(t, "purge-b-"+randomSuffix(t))

	type pushed struct {
		regID, project, ref string
		registries          registrysvc.RegistryService
	}
	push := func(sb testkit.Sandbox) pushed {
		t.Helper()
		sdk := edge.SDKAs(t, sb.Token)
		registries := registrysvc.NewRegistryService(sdk)
		reg := createRegistry(t, registries, sb.ProjectID)
		regID, fqdn := reg.GetMetadata().GetId(), reg.GetStatus().GetRegistryFqdn()
		project := strings.TrimPrefix(regID, "registry-")
		ref := fmt.Sprintf("%s/%s/hello:v%s", fqdn, project, randomSuffix(t))
		t.Cleanup(func() { _, _ = d.try(t.Context(), "rmi", "-f", ref) }) // best-effort
		cli := nebiuscli.New(t, nebiuscli.Profile{Addr: edge.Addr, Token: sb.Token, ParentID: sb.ProjectID, TenantID: sb.TenantID})
		login(t, d, cli, fqdn)
		d.buildImage(t, ref)
		d.run(t, "push", ref)
		return pushed{regID: regID, project: project, ref: ref, registries: registries}
	}
	a, b := push(sbA), push(sbB)

	for _, p := range []pushed{a, b} {
		if !harborProjectExists(t, e, p.project) {
			t.Fatalf("before purge: Harbor project %s missing", p.project)
		}
		if repos := harborRepos(t, e, p.project); len(repos) != 1 || repos[0] != p.project+"/hello" {
			t.Fatalf("before purge: repositories of %s = %v, want [%s/hello]", p.project, repos, p.project)
		}
	}

	if left := edge.DeleteSandbox(t, sbA.Name); len(left) != 0 {
		t.Fatalf("delete sandbox A: leftovers %+v", left)
	}
	if harborProjectExists(t, e, a.project) {
		t.Errorf("Harbor project %s of purged sandbox A still exists", a.project)
	}
	if !harborProjectExists(t, e, b.project) {
		t.Fatalf("Harbor project %s of sandbox B vanished with A's purge", b.project)
	}
	if repos := harborRepos(t, e, b.project); len(repos) != 1 {
		t.Errorf("B's repositories after A's purge = %v, want 1", repos)
	}
	// B still works through the user path: SDK Get, and a docker pull of its image.
	if _, err := b.registries.Get(t.Context(), &registrypb.GetRegistryRequest{Id: b.regID}); err != nil {
		t.Fatalf("Get B's registry: %v", err)
	}
	d.run(t, "rmi", b.ref)
	d.run(t, "pull", b.ref)

	if left := edge.DeleteSandbox(t, sbB.Name); len(left) != 0 {
		t.Fatalf("delete sandbox B: leftovers %+v", left)
	}
	if harborProjectExists(t, e, b.project) {
		t.Errorf("Harbor project %s of purged sandbox B still exists", b.project)
	}
}
