package domain

import (
	"context"
	"time"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// LogStore keeps log entries (the in-memory bounded store in dal).
type LogStore interface {
	// Append stores entries, dropping the oldest ones past the store's bound.
	Append(ctx context.Context, entries []peer.LogEntry) error
	// Select returns the project's entries with from <= Time < to for which
	// match is true, in arrival order. The entries are copies.
	Select(ctx context.Context, projectID string, from, to time.Time, match func(peer.LogEntry) bool) ([]peer.LogEntry, error)
	// DeleteProjects drops every entry of the projects (sandbox purge).
	DeleteProjects(ctx context.Context, projectIDs []string) error
}

// TokenVerifier resolves a bearer token to a principal ID (satisfied by
// *auth.Authenticator).
type TokenVerifier interface {
	Principal(token string) (string, bool)
}

// Hierarchy resolves resource ancestry (satisfied by *authz.Engine); it
// returns errs.NotFound for an unknown resource.
type Hierarchy interface {
	Parent(ctx context.Context, id string) (string, error)
}

// Authorizer checks permissions (satisfied by *authz.Engine).
type Authorizer interface {
	Check(ctx context.Context, principalID string, perm authz.Permission, target string) (authz.Decision, error)
}
