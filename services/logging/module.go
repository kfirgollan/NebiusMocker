// Package logging is the NebiusMocker module for Nebius Observability Logs.
//
// Implemented: the Loki-compatible HTTP read API on the edge port under
// /projects/<project_id>/loki/api/v1/ (what logcli and Grafana use), over a
// bounded in-memory store that other areas fill through peer.Logs. Not
// implemented: the gRPC LogExportService and StreamService, metric queries
// and ingestion. See docs/services/logging.md.
package logging

import (
	"context"
	"fmt"

	"google.golang.org/grpc"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/services/logging/api"
	"github.com/kfirgollan/NebiusMocker/services/logging/dal"
	"github.com/kfirgollan/NebiusMocker/services/logging/domain"
)

// Module is the Observability Logs service module.
type Module struct {
	sink *domain.Sink // set by Register
}

var (
	_ mocker.Module       = (*Module)(nil)
	_ mocker.TenantPurger = (*Module)(nil)
)

// New returns the logging module.
func New() *Module { return &Module{} }

// Name implements mocker.Module.
func (*Module) Name() string { return "logging" }

// Register builds the store, provides peer.LogsKey and serves the Loki read
// API on the edge port. No gRPC service is registered.
func (m *Module) Register(_ context.Context, _ grpc.ServiceRegistrar, deps mocker.Deps) error {
	store, err := dal.NewMemory(deps.Config.Logging.MaxEntries)
	if err != nil {
		return err
	}
	m.sink = domain.NewSink(store, deps.Clock)
	if err := peer.Provide(deps.Peers, peer.LogsKey, peer.Logs(m.sink)); err != nil {
		return fmt.Errorf("logging: %w", err)
	}
	svc, err := domain.NewService(domain.Deps{
		Store: store, Tokens: deps.Authenticator, Hierarchy: projects{deps.Authz}, Authorizer: deps.Authz,
		Mode: deps.Config.Authz, Clock: deps.Clock, Log: deps.Log,
	})
	if err != nil {
		return err
	}
	api.Register(deps.HTTP, svc, deps.Log)
	return nil
}

// PurgeTenant implements mocker.TenantPurger: it drops the tenant's projects'
// log entries.
func (m *Module) PurgeTenant(ctx context.Context, scope mocker.TenantScope) error {
	if m.sink == nil {
		return nil
	}
	return m.sink.PurgeProjects(ctx, scope.ProjectIDs)
}

// projects checks that a project exists through the authz hierarchy. When
// the IAM module (which owns projects) is not enabled there is nothing to
// check against and every project ID is accepted.
type projects struct{ engine *authz.Engine }

func (p projects) Parent(ctx context.Context, id string) (string, error) {
	if !p.engine.HasKind(domain.ProjectKind) {
		return "", nil
	}
	return p.engine.Parent(ctx, id) //nolint:wrapcheck // returns errs kinds
}
