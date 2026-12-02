package testkit

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
)

// Sandbox is a sandbox created through the admin API.
type Sandbox struct {
	Name       string
	TenantID   string
	ProjectIDs []string
	// ProjectID is the first project.
	ProjectID string
	// Token is the sandbox admin's token; Tokens maps admin, editor and
	// viewer to theirs.
	Token  string
	Tokens map[string]string
	View   mocker.SandboxView
}

// CreateSandbox creates (or completes) a sandbox with POST /_mocker/sandboxes,
// the way an agent does. The instance must run with
// WithAuthz(authz.ModeEnforce).
func (i *Instance) CreateSandbox(tb testing.TB, name string, projects ...config.ProjectSeed) Sandbox {
	tb.Helper()
	req := mocker.CreateSandboxRequest{Name: name}
	for _, p := range projects {
		req.Projects = append(req.Projects, mocker.SandboxProject{Name: p.Name, Region: p.Region})
	}
	var v mocker.SandboxView
	status := i.SandboxAPI(tb, http.MethodPost, "", req, &v)
	if status != http.StatusCreated && status != http.StatusOK {
		tb.Fatalf("testkit: POST %s %s: status %d", mocker.SandboxesPath, name, status)
	}
	sb := Sandbox{Name: v.Name, TenantID: v.TenantID, ProjectIDs: v.ProjectIDs, Token: v.Token, Tokens: v.Tokens, View: v}
	if len(v.ProjectIDs) > 0 {
		sb.ProjectID = v.ProjectIDs[0]
	}
	return sb
}

// DeleteSandbox deletes a sandbox (by name or tenant ID) with
// DELETE /_mocker/sandboxes/{ref} and returns the records the purge had to
// sweep, which a correct purge leaves empty.
func (i *Instance) DeleteSandbox(tb testing.TB, ref string) []mocker.LeftoverView {
	tb.Helper()
	var v mocker.DeleteSandboxView
	if status := i.SandboxAPI(tb, http.MethodDelete, ref, nil, &v); status != http.StatusOK {
		tb.Fatalf("testkit: DELETE %s/%s: status %d", mocker.SandboxesPath, ref, status)
	}
	return v.Leftovers
}

// SandboxAPI calls the sandbox admin API over HTTP (path is "" or a sandbox
// name or tenant ID), decodes a JSON reply into out (unless nil) and returns
// the status code. Error bodies are logged.
func (i *Instance) SandboxAPI(tb testing.TB, method, path string, body, out any) int {
	tb.Helper()
	url := "http://" + i.Addr + mocker.SandboxesPath
	if path != "" {
		url += "/" + path
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			tb.Fatalf("testkit: encode %T: %v", body, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(tb.Context(), method, url, rd)
	if err != nil {
		tb.Fatalf("testkit: %s %s: %v", method, url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		tb.Fatalf("testkit: %s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }() // read fully below
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		tb.Fatalf("testkit: read %s %s: %v", method, url, err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		tb.Logf("testkit: %s %s: %d %s", method, url, resp.StatusCode, data)
		return resp.StatusCode
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			tb.Fatalf("testkit: decode %s %s reply %s: %v", method, url, data, err)
		}
	}
	return resp.StatusCode
}
