//go:build e2e_provideracc

// Package provideracc runs the official Terraform provider's own end-to-end
// tests (TF_ACC=1) against NebiusMocker. Upstream's CI runs them against a
// real Nebius account, configured only through a nebius CLI profile file
// (NEBIUS_E2E_CONFIG_FILE). Here the profile's endpoint is the mocker: the
// provider source is the pinned release tag, unmodified and mounted
// read-only, and its tests run in a Linux container that, like a user's
// machine, resolves the Nebius API names to the mocker (/etc/hosts) and
// trusts the mocker's TLS CA. The container trusts only that CA, so a test
// that reached the real cloud would fail the TLS handshake.
package provideracc

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/testkit"
	"github.com/kfirgollan/NebiusMocker/services/iam"
	"github.com/kfirgollan/NebiusMocker/services/storage"
	"github.com/kfirgollan/NebiusMocker/test/internal/testca"
	"github.com/kfirgollan/NebiusMocker/test/internal/tfharness"
)

const (
	// testLabel marks the container this suite starts; make e2e-provider-acc
	// removes leftovers by it.
	testLabel = "nebius-mocker.test=provideracc"
	// goImage builds and runs the provider's tests (its go.mod needs Go 1.26.1+).
	goImage = "golang:1.26.11-alpine"
	// terraformVersion is the CLI terraform-plugin-testing downloads in the container.
	terraformVersion = "1.14.7"
	// upstreamRepo is the official provider's source.
	upstreamRepo = "https://github.com/nebius/terraform-provider-nebius"
	// testPattern selects upstream's real-backend tests. Its TestAcc* tests
	// start their own in-process fakes and never reach a backend.
	testPattern = "^TestE2E"
)

// apiHosts are the names the provider dials for a profile endpoint of
// api.nebius.cloud (gosdk's convention resolver: "<service>.api.nebius.cloud")
// for the services upstream's e2e tests use.
var apiHosts = []string{"api.nebius.cloud", "cpl.storage.api.nebius.cloud", "cpl.iam.api.nebius.cloud", "tokens.iam.api.nebius.cloud"}

func TestProviderE2ESuite(t *testing.T) {
	docker := dockerHost(t)
	src := providerSource(t, tfharness.ProviderVersion)

	ca := testca.New(t, append([]string{"*.api.nebius.cloud"}, apiHosts...), nil)
	port := freePort(t)
	inst := testkit.StartT(t, []mocker.Module{iam.New(), storage.New()},
		testkit.WithAuthnRequired(), testkit.WithAuthz(authz.ModeEnforce), testkit.WithLogs(),
		testkit.WithConfig(func(c *config.Config) {
			c.Listen = fmt.Sprintf("127.0.0.1:%d", port)
			c.TLS = config.TLSConfig{CertFile: ca.CertFile, KeyFile: ca.KeyFile}
		}))

	// The profile file upstream's CI provides, pointing at the mocker.
	cfgDir := t.TempDir()
	writeFile(t, filepath.Join(cfgDir, "token"), inst.Token)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), fmt.Sprintf(`default: e2e
profiles:
  e2e:
    endpoint: api.nebius.cloud:%d
    token-file: /e2e/token
    parent-id: %s
`, port, inst.ProjectID))

	cache := goCache(t)
	args := []string{
		"--host", docker, "run", "--rm", "--label", testLabel,
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", src + ":/src:ro",
		"-v", cfgDir + ":/e2e:ro",
		"-v", ca.CAFile + ":/nebius-mocker-ca.crt:ro",
		"-v", cache + ":/gocache",
		"-e", "HOME=/tmp", "-e", "GOMODCACHE=/gocache/mod", "-e", "GOCACHE=/gocache/build", "-e", "GOFLAGS=-modcacherw",
		"-e", "SSL_CERT_FILE=/nebius-mocker-ca.crt",
		"-e", "TF_ACC=1", "-e", "TF_ACC_TERRAFORM_VERSION=" + terraformVersion,
		"-e", "NEBIUS_E2E_CONFIG_FILE=/e2e/config.yaml",
		"-w", "/src",
	}
	for _, h := range apiHosts {
		args = append(args, "--add-host", h+":host-gateway")
	}
	args = append(args, goImage, "go", "test", "./provider/impl/", "-run", testPattern, "-count=1", "-v")

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	out, err := run(ctx, "docker", args...)
	t.Logf("provider tests (%s):\n%s", tfharness.ProviderVersion, out)
	if err != nil {
		t.Fatalf("upstream provider e2e tests failed: %v", err)
	}
	// A missing or unreadable config makes upstream skip, not fail: require
	// that every selected test ran and passed.
	if strings.Contains(out, "--- SKIP") {
		t.Fatal("an upstream e2e test skipped: its profile config was not picked up")
	}
	passed := regexp.MustCompile(`(?m)^--- PASS: TestE2E\S+`).FindAllString(out, -1)
	if len(passed) == 0 {
		t.Fatalf("no upstream test matching %s passed", testPattern)
	}
	t.Logf("passed against the mocker: %s", strings.Join(passed, ", "))
}

// providerSource is a clone of the official provider at its release tag, kept
// in the user cache dir between runs.
func providerSource(t *testing.T, version string) string {
	t.Helper()
	dir := filepath.Join(userCache(t), "terraform-provider-nebius-src", "v"+version)
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		return dir
	}
	tmp := dir + ".tmp"
	_ = os.RemoveAll(tmp)
	if out, err := run(t.Context(), "git", "clone", "--quiet", "--depth", "1", "--branch", "v"+version, upstreamRepo, tmp); err != nil {
		t.Fatalf("clone %s v%s: %v\n%s", upstreamRepo, version, err, out)
	}
	if err := os.Rename(tmp, dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// goCache keeps the container's module and build caches between runs.
func goCache(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(userCache(t), "provideracc-gocache")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func userCache(t *testing.T) string {
	t.Helper()
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(cache, "nebius-mocker")
}

// dockerHost is the active Docker context's daemon; the suite skips without one.
func dockerHost(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not found on PATH")
	}
	out, err := exec.CommandContext(t.Context(), "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
	if err != nil {
		t.Skipf("docker context inspect (is Docker running?): %v", err)
	}
	return strings.TrimSpace(string(out))
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	return out.String(), err
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}
