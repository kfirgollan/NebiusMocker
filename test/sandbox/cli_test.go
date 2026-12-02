//go:build e2e

package sandbox

import (
	"slices"
	"testing"

	"github.com/kfirgollan/NebiusMocker/test/internal/nebiuscli"
)

type cliItem struct {
	Metadata struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
	} `json:"metadata"`
}

// TestCLIInSandbox follows docs/sandboxes.md with the official nebius CLI: a
// profile with the sandbox token, the tenant discovered from the profile
// (iam whoami / tenant list), the project from `iam project list`, then
// resources in it, invisible to another sandbox.
func TestCLIInSandbox(t *testing.T) {
	inst := start(t)
	a := inst.CreateSandbox(t, "cli-a")
	b := inst.CreateSandbox(t, "cli-b")

	cliA := nebiuscli.New(t, nebiuscli.Profile{Addr: inst.Addr, Token: a.Token})
	var tenants struct {
		Items []cliItem `json:"items"`
	}
	cliA.JSON(t, &tenants, "iam", "tenant", "list")
	if len(tenants.Items) != 1 || tenants.Items[0].Metadata.ID != a.TenantID {
		t.Fatalf("nebius iam tenant list = %+v, want only %s", tenants.Items, a.TenantID)
	}
	var projects struct {
		Items []cliItem `json:"items"`
	}
	cliA.JSON(t, &projects, "iam", "project", "list", "--parent-id", a.TenantID)
	if len(projects.Items) != 1 || projects.Items[0].Metadata.ID != a.ProjectID {
		t.Fatalf("nebius iam project list = %+v, want [%s]", projects.Items, a.ProjectID)
	}

	var nets struct {
		Items []cliItem `json:"items"`
	}
	cliA.JSON(t, &nets, "vpc", "network", "list", "--parent-id", a.ProjectID)
	if !slices.ContainsFunc(nets.Items, func(n cliItem) bool { return n.Metadata.Name == "default-network" }) {
		t.Fatalf("sandbox project networks = %+v, want default-network", nets.Items)
	}

	cliB := nebiuscli.New(t, nebiuscli.Profile{Addr: inst.Addr, Token: b.Token, ParentID: b.ProjectID, TenantID: b.TenantID})
	if _, err := cliB.Run(t.Context(), "vpc", "network", "list", "--parent-id", a.ProjectID); err == nil {
		t.Fatal("sandbox B listed sandbox A's networks with the CLI")
	}

	if left := inst.DeleteSandbox(t, a.Name); len(left) != 0 {
		t.Fatalf("leftovers: %+v", left)
	}
	if left := inst.DeleteSandbox(t, b.Name); len(left) != 0 {
		t.Fatalf("leftovers: %+v", left)
	}
}
