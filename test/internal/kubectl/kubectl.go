// Package kubectl provides the pinned official kubectl for end-to-end tests:
// downloaded once into the user cache dir and checked against the published
// SHA-256, plus a host-side client that talks to a Managed Kubernetes API
// server the way a user's kubectl does.
package kubectl

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Version is the pinned kubectl release (the newest seeded control-plane
// version, 1.36).
const Version = "v1.36.6"

// Binary returns the path of the pinned kubectl for goos/arch, downloading
// it once into the user cache dir
// (<UserCacheDir>/nebius-mocker/kubectl/<version>/<goos>-<arch>) and
// checking it against the published SHA-256. Nothing is installed
// system-wide; containers mount the Linux one.
func Binary(t *testing.T, goos, arch string) string {
	t.Helper()
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("user cache dir: %v", err)
	}
	dir := filepath.Join(cache, "nebius-mocker", "kubectl", Version, goos+"-"+arch)
	bin := filepath.Join(dir, "kubectl")
	if _, err := os.Stat(bin); err == nil {
		return bin
	}
	base := fmt.Sprintf("https://dl.k8s.io/release/%s/bin/%s/%s/kubectl", Version, goos, arch)
	sum := strings.Fields(string(download(t, base+".sha256")))
	if len(sum) == 0 {
		t.Fatalf("empty checksum from %s.sha256", base)
	}
	data := download(t, base)
	got := sha256.Sum256(data)
	if hex.EncodeToString(got[:]) != sum[0] {
		t.Fatalf("kubectl %s checksum mismatch", base)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	tmp := bin + ".tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil { //nolint:gosec // G306: an executable
		t.Fatal(err)
	}
	if err := os.Rename(tmp, bin); err != nil {
		t.Fatal(err)
	}
	return bin
}

func download(t *testing.T, url string) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Skipf("download %s (offline?): %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }() // best-effort: fully read below
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("download %s: %v", url, err)
	}
	return data
}

// Host is kubectl on this machine (not in a container) against one API
// server: its published 127.0.0.1 port, the cluster CA from the cluster
// status, and a Nebius IAM token. The exec plugin is not used: on macOS the
// nebius CLI only trusts the system keychain, which a test must not change.
type Host struct {
	bin  string
	base []string
}

// NewHost returns kubectl for the API server at https://127.0.0.1:<port>
// with the PEM cluster CA, authenticating with token.
func NewHost(t *testing.T, port, caPEM, token string) *Host {
	t.Helper()
	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caFile, []byte(caPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "kubeconfig") // flags only: no context of the developer's ~/.kube
	if err := os.WriteFile(empty, []byte("apiVersion: v1\nkind: Config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Host{bin: Binary(t, runtime.GOOS, runtime.GOARCH), base: []string{
		"--kubeconfig=" + empty, "--server=https://127.0.0.1:" + port, "--certificate-authority=" + caFile, "--token=" + token,
	}}
}

// Try runs kubectl and returns its combined output.
func (h *Host) Try(t *testing.T, args ...string) (string, error) {
	t.Helper()
	//nolint:gosec // G204: the pinned kubectl with the test's own arguments
	out, err := exec.CommandContext(t.Context(), h.bin, append(append([]string{}, h.base...), args...)...).CombinedOutput()
	return string(out), err
}

// Run runs kubectl and fails the test on error.
func (h *Host) Run(t *testing.T, args ...string) string {
	t.Helper()
	out, err := h.Try(t, args...)
	if err != nil {
		t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}
