//go:build e2e_logging

// Package logging runs the official logcli (grafana/loki) against the
// in-process mocker's Observability Logs read API, configured as Nebius
// documents it (docs.nebius.com/observability/logs/logcli).
package logging

import (
	"strings"
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/services/iam"
	"github.com/kfirgollan/NebiusMocker/services/logging"
	"github.com/kfirgollan/NebiusMocker/test/internal/logcli"
)

func start(t *testing.T) *testkit.Instance {
	t.Helper()
	return testkit.StartT(t, []mocker.Module{iam.New(), logging.New()},
		testkit.WithAuthz(authz.ModeEnforce), testkit.WithAuthnRequired())
}

// TestLogcliQuery runs the documented query command. No area writes logs yet
// through a public path, so the result is empty: the point is that logcli
// accepts the response and that the mock's errors reach the user.
func TestLogcliQuery(t *testing.T) {
	inst := start(t)
	for _, token := range []string{config.DefaultViewerToken, config.DefaultEditorToken, inst.Token} {
		cli := logcli.New(t, inst.Addr, inst.ProjectID, token)
		res, err := cli.Run(t, "query", `{__bucket__="sp_postgres"} |= "ERROR"`, "--since=15m", "--quiet")
		if err != nil {
			t.Fatalf("%s: %v", token, err)
		}
		if strings.TrimSpace(res.Stdout) != "" {
			t.Errorf("%s: unexpected output %q", token, res.Stdout)
		}
	}
}

func TestLogcliRejections(t *testing.T) {
	inst := start(t)
	cli := logcli.New(t, inst.Addr, inst.ProjectID, inst.Token)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"parser stage", []string{"query", `{__bucket__="sp_postgres"} | json`, "--since=15m"}, "unsupported pipeline stage"},
		{"metric query", []string{"query", `rate({__bucket__="sp_postgres"}[5m])`, "--since=15m"}, "unsupported expression"},
		{"limit", []string{"query", `{__bucket__="sp_postgres"}`, "--limit=6000", "--batch=6000", "--since=15m"}, "max_entries_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cli.Run(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLogcliAuth(t *testing.T) {
	inst := start(t)
	for token, want := range map[string]string{"nmock-wrong": "invalid IAM token", "": "bearer token is required"} {
		cli := logcli.New(t, inst.Addr, inst.ProjectID, token)
		_, err := cli.Run(t, "query", `{__bucket__="default"}`, "--since=15m")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("token %q: err = %v, want %q", token, err, want)
		}
	}
	missing := logcli.New(t, inst.Addr, "project-e00nosuchproject0000", inst.Token)
	if _, err := missing.Run(t, "query", `{__bucket__="default"}`, "--since=15m"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("unknown project: err = %v, want not found", err)
	}
}

// TestLogcliListings runs the label and series commands.
func TestLogcliListings(t *testing.T) {
	inst := start(t)
	cli := logcli.New(t, inst.Addr, inst.ProjectID, config.DefaultViewerToken)
	for _, args := range [][]string{
		{"labels", "--since=1h", "--quiet"},
		{"labels", "__bucket__", "--since=1h", "--quiet"},
		{"series", `{__bucket__="sp_postgres"}`, "--since=1h", "--quiet"},
	} {
		if _, err := cli.Run(t, args...); err != nil {
			t.Errorf("logcli %v: %v", args, err)
		}
	}
}
