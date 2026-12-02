//go:build e2e

// Package sandbox runs the official Terraform binary with the official
// nebius/nebius provider against two sandboxes of one mocker at the same time.
package sandbox

import (
	"os"
	"testing"

	"github.com/kfirgollan/NebiusMocker/test/internal/tfcache"
)

// TestMain gives this test binary a private plugin cache (see tfcache).
func TestMain(m *testing.M) { os.Exit(tfcache.Main(m)) }
