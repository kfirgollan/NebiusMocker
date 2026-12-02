package iam

import (
	"context"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/services/iam/dal"
	"github.com/kfirgollan/NebiusMocker/services/iam/domain"
)

var _ mocker.TenantDirectory = (*Module)(nil)

// newTenantAdmin builds the service behind the sandbox admin API.
func newTenantAdmin(r repos, deps mocker.Deps) (*domain.TenantAdmin, error) {
	admin, err := domain.NewTenantAdmin(domain.TenantAdminDeps{
		Tenants: r.tenants, Projects: r.projects, Users: r.users,
		Authz: domain.AuthzRepos{Groups: r.groups, Memberships: r.memberships, Permits: r.permits},
		Purge: dal.NewTenantPurgeRepo(deps.Store), Revoker: deps.Tokens, IDs: deps.IDs, Clock: deps.Clock,
	})
	if err != nil {
		return nil, fmt.Errorf("iam: %w", err)
	}
	return admin, nil
}

// EnsureTenant implements mocker.TenantDirectory.
func (m *Module) EnsureTenant(ctx context.Context, spec mocker.TenantSpec) (mocker.TenantInfo, bool, error) {
	ds := domain.TenantSpec{ID: spec.ID, Name: spec.Name, Members: spec.Members}
	for _, p := range spec.Projects {
		ds.Projects = append(ds.Projects, domain.ProjectInfo(p))
	}
	info, created, err := m.admin.Ensure(ctx, ds)
	return toTenantInfo(info), created, err
}

// Tenant implements mocker.TenantDirectory.
func (m *Module) Tenant(ctx context.Context, id string) (mocker.TenantInfo, error) {
	info, err := m.admin.Get(ctx, id)
	return toTenantInfo(info), err
}

// Tenants implements mocker.TenantDirectory.
func (m *Module) Tenants(ctx context.Context) ([]mocker.TenantInfo, error) {
	infos, err := m.admin.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]mocker.TenantInfo, 0, len(infos))
	for _, i := range infos {
		out = append(out, toTenantInfo(i))
	}
	return out, nil
}

// PurgeTenant implements mocker.TenantPurger: it deletes the tenant's IAM
// resources, projects and the tenant itself, and revokes issued tokens.
func (m *Module) PurgeTenant(ctx context.Context, scope mocker.TenantScope) error {
	return m.admin.Purge(ctx, scope.TenantID, scope.ProjectIDs)
}

func toTenantInfo(i domain.TenantInfo) mocker.TenantInfo {
	out := mocker.TenantInfo{ID: i.ID, Name: i.Name}
	for _, p := range i.Projects {
		out.Projects = append(out.Projects, mocker.ProjectSpec(p))
	}
	return out
}
