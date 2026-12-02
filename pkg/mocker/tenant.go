package mocker

import "context"

// TenantScope names one tenant and every project in it. It is what modules
// provision on sandbox creation and purge on sandbox deletion.
type TenantScope struct {
	TenantID   string
	ProjectIDs []string
}

// TenantPurger is implemented by modules that own tenant-scoped state.
//
// PurgeTenant deletes everything the module holds under the scope's tenant
// and projects, through the module's domain so that backends (Harbor, RustFS,
// k3s, MSP containers, …) are cleaned up too. It must be idempotent: a purge
// retried after a partial failure succeeds. Purges run sequentially, in
// reverse module order, before the IAM module purges the tenant itself, so
// the tenant and project records still exist while a module purges. ctx
// carries no principal: modules call their domain directly, not through RPCs.
type TenantPurger interface {
	PurgeTenant(ctx context.Context, scope TenantScope) error
}

// ProjectSpec is one project of a tenant.
type ProjectSpec struct {
	ID, Name, Region string
}

// TenantSpec is a tenant to create, with its projects and the user accounts
// seeded into its default groups.
type TenantSpec struct {
	ID, Name string
	Projects []ProjectSpec
	// Members maps a default group ("admins", "editors", "viewers") to the
	// tenant user accounts created in the tenant and placed in that group.
	Members map[string][]string
}

// TenantInfo describes an existing tenant.
type TenantInfo struct {
	ID, Name string
	Projects []ProjectSpec
}

// Scope is the purge scope of the tenant.
func (t TenantInfo) Scope() TenantScope {
	s := TenantScope{TenantID: t.ID}
	for _, p := range t.Projects {
		s.ProjectIDs = append(s.ProjectIDs, p.ID)
	}
	return s
}

// TenantDirectory is implemented by the module that owns tenants and
// projects (IAM). Tenants cannot be created through the public API; the
// sandbox admin API creates them through this port.
type TenantDirectory interface {
	// EnsureTenant creates what is missing of spec (idempotent) and returns
	// the tenant as stored, and whether the tenant itself was created. A
	// project whose name already exists in the tenant keeps its ID.
	EnsureTenant(ctx context.Context, spec TenantSpec) (TenantInfo, bool, error)
	// Tenant returns one tenant with its projects (errs.NotFound if missing).
	Tenant(ctx context.Context, id string) (TenantInfo, error)
	// Tenants returns every tenant in creation order.
	Tenants(ctx context.Context) ([]TenantInfo, error)
	// PurgeTenant deletes the tenant, its projects and every IAM resource
	// in them, and revokes the tokens issued to its principals. It runs
	// after every other module's purge.
	TenantPurger
}

// TenantProvisioner is implemented by modules that seed per-project defaults
// (e.g. VPC's default pools, network and subnet). ProvisionTenant runs after
// the IAM module created the tenant and its projects, in module order, and
// must be idempotent.
type TenantProvisioner interface {
	ProvisionTenant(ctx context.Context, scope TenantScope) error
}
