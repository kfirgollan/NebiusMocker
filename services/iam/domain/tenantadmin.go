package domain

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	iampb "github.com/nebius/gosdk/proto/nebius/iam/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// TenantPurgeRepository deletes the IAM records of one tenant.
type TenantPurgeRepository interface {
	// PurgeTenant deletes the tenant, its projects and every IAM record in
	// them (with their internal index records), and returns the IDs of the
	// deleted principals (service accounts and tenant user accounts). A
	// missing tenant is not an error.
	PurgeTenant(ctx context.Context, tenantID string, projectIDs []string) ([]string, error)
}

// ProjectInfo is one project of an administered tenant.
type ProjectInfo struct {
	ID, Name, Region string
}

// TenantInfo is an administered tenant with its projects.
type TenantInfo struct {
	ID, Name string
	Projects []ProjectInfo
}

// TenantSpec is a tenant to ensure (a sandbox).
type TenantSpec struct {
	ID, Name string
	Projects []ProjectInfo
	// Members maps a default group name to the tenant user accounts seeded
	// in the tenant and placed in that group.
	Members map[string][]string
}

// TenantAdminDeps are the dependencies of a TenantAdmin.
type TenantAdminDeps struct {
	Tenants  TenantRepository
	Projects ProjectRepository
	Users    TenantUserAccountRepository
	Authz    AuthzRepos
	Purge    TenantPurgeRepository
	Revoker  SessionRevoker
	IDs      IDGenerator
	Clock    clock.Clock
}

// TenantAdmin creates, describes and purges whole tenants. It backs the
// mocker's sandbox admin API: the public API cannot create tenants.
type TenantAdmin struct{ d TenantAdminDeps }

// NewTenantAdmin wires a TenantAdmin. All dependencies are required.
func NewTenantAdmin(d TenantAdminDeps) (*TenantAdmin, error) {
	if d.Tenants == nil || d.Projects == nil || d.Users == nil || d.Authz.Groups == nil ||
		d.Authz.Memberships == nil || d.Authz.Permits == nil || d.Purge == nil || d.Revoker == nil ||
		d.IDs == nil || d.Clock == nil {
		return nil, errors.New("iam: tenant admin dependencies must not be nil")
	}
	return &TenantAdmin{d: d}, nil
}

// Ensure creates what is missing of spec and returns the tenant as stored,
// and whether the tenant itself was created. It is idempotent. A project
// whose name already exists in the tenant (e.g. recreated through the API)
// keeps its ID.
func (a *TenantAdmin) Ensure(ctx context.Context, spec TenantSpec) (TenantInfo, bool, error) {
	created := false
	if _, err := a.d.Tenants.Get(ctx, spec.ID); errs.IsKind(err, errs.KindNotFound) {
		created = true
	} else if err != nil {
		return TenantInfo{}, false, fmt.Errorf("tenant %s: %w", spec.ID, err)
	}
	if err := SeedTenant(ctx, a.d.Tenants, a.d.Clock, spec.ID, spec.Name); err != nil {
		return TenantInfo{}, false, err
	}
	for _, p := range spec.Projects {
		if _, err := a.d.Projects.GetByName(ctx, spec.ID, p.Name); err == nil {
			continue
		} else if !errs.IsKind(err, errs.KindNotFound) {
			return TenantInfo{}, false, fmt.Errorf("project %s: %w", p.Name, err)
		}
		if err := SeedProject(ctx, a.d.Projects, a.d.Clock, p.ID, spec.ID, p.Name, p.Region); err != nil {
			return TenantInfo{}, false, err
		}
	}
	for _, group := range slices.Sorted(maps.Keys(spec.Members)) {
		for _, member := range spec.Members[group] {
			if err := SeedTenantUserAccount(ctx, a.d.Users, a.d.Clock, spec.ID, member); err != nil {
				return TenantInfo{}, false, err
			}
		}
	}
	if err := SeedAuthz(ctx, a.d.Authz, a.d.IDs, a.d.Clock, AuthzSeed{TenantID: spec.ID, Members: spec.Members}); err != nil {
		return TenantInfo{}, false, err
	}
	info, err := a.Get(ctx, spec.ID)
	return info, created, err
}

// Get returns one tenant with its projects, or errs.NotFound.
func (a *TenantAdmin) Get(ctx context.Context, id string) (TenantInfo, error) {
	t, err := a.d.Tenants.Get(ctx, id)
	if err != nil {
		return TenantInfo{}, err
	}
	return a.describe(ctx, t)
}

// List returns every tenant with its projects, in creation order.
func (a *TenantAdmin) List(ctx context.Context) ([]TenantInfo, error) {
	var out []TenantInfo
	token := ""
	for {
		page, err := a.d.Tenants.List(ctx, 100, token)
		if err != nil {
			return nil, err
		}
		for _, t := range page.Items {
			info, err := a.describe(ctx, t)
			if err != nil {
				return nil, err
			}
			out = append(out, info)
		}
		if token = page.NextPageToken; token == "" {
			return out, nil
		}
	}
}

func (a *TenantAdmin) describe(ctx context.Context, t *iampb.Container) (TenantInfo, error) {
	info := TenantInfo{ID: t.GetMetadata().GetId(), Name: t.GetMetadata().GetName()}
	token := ""
	for {
		page, err := a.d.Projects.List(ctx, info.ID, 100, token)
		if err != nil {
			return TenantInfo{}, fmt.Errorf("projects of %s: %w", info.ID, err)
		}
		for _, p := range page.Items {
			info.Projects = append(info.Projects, ProjectInfo{
				ID: p.GetMetadata().GetId(), Name: p.GetMetadata().GetName(), Region: p.GetSpec().GetRegion(),
			})
		}
		if token = page.NextPageToken; token == "" {
			return info, nil
		}
	}
}

// Purge deletes the tenant, its projects and every IAM resource in them,
// and revokes the access tokens issued to the deleted principals. Missing
// records are skipped, so Purge is idempotent.
func (a *TenantAdmin) Purge(ctx context.Context, tenantID string, projectIDs []string) error {
	principals, err := a.d.Purge.PurgeTenant(ctx, tenantID, projectIDs)
	if err != nil {
		return fmt.Errorf("purge tenant %s: %w", tenantID, err)
	}
	for _, p := range principals {
		a.d.Revoker.RevokePrincipal(p)
	}
	return nil
}
