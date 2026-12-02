package auth

import (
	"errors"
	"fmt"
	"strings"
)

// SandboxTokenPrefix starts every sandbox token: "nmock-sandbox:<name>" for
// the sandbox's admin, "nmock-sandbox:<name>:editor" and
// "nmock-sandbox:<name>:viewer" for its editor and viewer. Like the dev
// tokens, they are documented local-development tokens, not secrets: they
// keep cooperating agents apart, not adversaries.
const SandboxTokenPrefix = "nmock-sandbox:" //nolint:gosec // documented local dev token format

// Sandbox roles: each sandbox has one user account per role, member of the
// sandbox tenant's admins, editors or viewers group.
const (
	SandboxAdmin  = "admin"
	SandboxEditor = "editor"
	SandboxViewer = "viewer"
)

// SandboxRoles lists the sandbox roles in a stable order.
var SandboxRoles = []string{SandboxAdmin, SandboxEditor, SandboxViewer}

// ErrUnknownSandbox is returned for a sandbox token naming a sandbox that does
// not exist (and is not provisioned on use).
var ErrUnknownSandbox = errors.New("unknown sandbox")

// SandboxToken returns the token of role in the sandbox name.
func SandboxToken(name, role string) string {
	if role == SandboxAdmin {
		return SandboxTokenPrefix + name
	}
	return SandboxTokenPrefix + name + ":" + role
}

// ParseSandboxToken splits a sandbox token into the sandbox name and role.
// ok is false for any other token; a malformed sandbox token returns an error.
func ParseSandboxToken(token string) (name, role string, ok bool, err error) {
	rest, found := strings.CutPrefix(token, SandboxTokenPrefix)
	if !found {
		return "", "", false, nil
	}
	name, role, hasRole := strings.Cut(rest, ":")
	if !hasRole {
		role = SandboxAdmin
	}
	if name == "" {
		return "", "", true, fmt.Errorf("%w: sandbox token has no sandbox name (want %s<name>[:editor|:viewer])", ErrInvalidToken, SandboxTokenPrefix)
	}
	if role != SandboxEditor && role != SandboxViewer && (role != SandboxAdmin || hasRole) {
		return "", "", true, fmt.Errorf("%w: sandbox token role %q: want no suffix (admin), :editor or :viewer", ErrInvalidToken, role)
	}
	return name, role, true, nil
}

// Sandboxes resolves sandbox tokens to the principal of a role in an
// existing sandbox (satisfied by the mocker's sandbox manager).
type Sandboxes interface {
	// SandboxPrincipal fails with an error wrapping ErrUnknownSandbox when
	// the sandbox does not exist.
	SandboxPrincipal(name, role string) (string, error)
}
