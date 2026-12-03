// Package logcli runs Grafana's official logcli against an in-process
// NebiusMocker, the way Nebius documents it
// (https://docs.nebius.com/observability/logs/logcli): LOKI_ADDR is
// <edge>/projects/<project_id> and the IAM access token is the bearer token.
//
// Binary downloads the pinned grafana/loki release once into
// <UserCacheDir>/nebius-mocker/logcli/<Version>/<goos>-<arch>, checking the
// archive against the SHA-256 published in the release's SHA256SUMS. Nothing
// is installed system-wide.
package logcli

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Version is the pinned logcli release (grafana/loki).
const Version = "v3.7.11"

// archiveSums are the SHA-256 sums of the release archives, from the
// release's SHA256SUMS.
var archiveSums = map[string]string{
	"darwin-amd64": "56bb6d22feaf03ef54e41f276e4524355d761c49b21bbf898e610d07efa64001",
	"darwin-arm64": "751a84ea454bd68ce80333c867622758be569139a3daea73687c7e5eb537dd20",
	"linux-amd64":  "105e26da6cc476a204fc7f5e65d81f9f3b8e8da15ae58da14e2b45cc5514aae9",
	"linux-arm64":  "94b4126170dd99e48a6a141c551ccd26c3d4ffebd8afa450d9debd9818817cca",
}

// Binary returns the path of the pinned logcli for this machine, downloading
// it on first use. The test is skipped when the download fails (offline).
func Binary(tb testing.TB) string {
	tb.Helper()
	platform := runtime.GOOS + "-" + runtime.GOARCH
	want, ok := archiveSums[platform]
	if !ok {
		tb.Skipf("no logcli %s build pinned for %s", Version, platform)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		tb.Fatalf("user cache dir: %v", err)
	}
	dir := filepath.Join(cache, "nebius-mocker", "logcli", Version, platform)
	bin := filepath.Join(dir, "logcli")
	if _, err := os.Stat(bin); err == nil {
		return bin
	}
	url := fmt.Sprintf("https://github.com/grafana/loki/releases/download/%s/logcli-%s.zip", Version, platform)
	archive := download(tb, url)
	if sum := sha256.Sum256(archive); hex.EncodeToString(sum[:]) != want {
		tb.Fatalf("logcli %s: checksum mismatch", url)
	}
	data, err := extract(archive)
	if err != nil {
		tb.Fatalf("logcli %s: %v", url, err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		tb.Fatal(err)
	}
	tmp := bin + ".tmp"
	if err := os.WriteFile(tmp, data, 0o700); err != nil { //nolint:gosec // an executable binary must be executable by its owner
		tb.Fatal(err)
	}
	if err := os.Rename(tmp, bin); err != nil {
		tb.Fatal(err)
	}
	return bin
}

// extract returns the logcli executable inside the release archive.
func extract(archive []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "logcli") || f.FileInfo().IsDir() {
			continue
		}
		return readFile(f)
	}
	return nil, errors.New("no logcli binary in the archive")
}

func readFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", f.Name, err)
	}
	defer func() { _ = rc.Close() }() // best-effort: read-only
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", f.Name, err)
	}
	return data, nil
}

func download(tb testing.TB, url string) []byte {
	tb.Helper()
	req, err := http.NewRequestWithContext(tb.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		tb.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		tb.Skipf("download %s (offline?): %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }() // best-effort: fully read below
	if resp.StatusCode != http.StatusOK {
		tb.Fatalf("download %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		tb.Fatalf("download %s: %v", url, err)
	}
	return data
}

// CLI runs logcli against one project of a mocker.
type CLI struct {
	bin    string
	addr   string
	token  string
	caFile string // TLS: the CA logcli trusts
}

// Result is the outcome of one command.
type Result struct {
	Stdout string
	Stderr string
}

// New returns a CLI whose LOKI_ADDR is http://<edgeAddr>/projects/<projectID>
// and whose bearer token is token.
func New(tb testing.TB, edgeAddr, projectID, token string) *CLI {
	tb.Helper()
	return &CLI{bin: Binary(tb), addr: "http://" + edgeAddr + "/projects/" + projectID, token: token}
}

// NewTLS is New for a mocker edge serving TLS: LOKI_ADDR is
// https://<host>/projects/<projectID> and logcli trusts caFile (--ca-cert).
func NewTLS(tb testing.TB, host, caFile, projectID, token string) *CLI {
	tb.Helper()
	return &CLI{bin: Binary(tb), addr: "https://" + host + "/projects/" + projectID, token: token, caFile: caFile}
}

// Addr is the LOKI_ADDR the CLI uses.
func (c *CLI) Addr() string { return c.addr }

// Run runs "logcli <args> --bearer-token=<token>" with LOKI_ADDR set. A
// non-zero exit is returned as the error, with the captured output.
func (c *CLI) Run(tb testing.TB, args ...string) (Result, error) {
	tb.Helper()
	full := append(slices.Clone(args), "--bearer-token="+c.token)
	if c.caFile != "" {
		full = append(full, "--ca-cert="+c.caFile)
	}
	cmd := exec.CommandContext(tb.Context(), c.bin, full...) //nolint:gosec // the pinned, checksum-verified logcli
	cmd.Env = []string{"LOKI_ADDR=" + c.addr, "HOME=" + tb.TempDir()}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if err != nil {
		return res, fmt.Errorf("logcli %s: %w\nstdout: %s\nstderr: %s", strings.Join(args, " "), err, res.Stdout, res.Stderr)
	}
	return res, nil
}
