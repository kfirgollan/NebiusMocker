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

// TenantProvisioner is implemented by modules that seed per-project defaults
// (e.g. VPC's default pools, network and subnet). ProvisionTenant runs after
// the IAM module created the tenant and its projects, in module order, and
// must be idempotent.
type TenantProvisioner interface {
	ProvisionTenant(ctx context.Context, scope TenantScope) error
}
