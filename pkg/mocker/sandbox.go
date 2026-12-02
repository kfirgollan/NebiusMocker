package mocker

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc"

	"github.com/kfirgollan/NebiusMocker/pkg/audit"
	"github.com/kfirgollan/NebiusMocker/pkg/auth"
	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/interceptors"
	"github.com/kfirgollan/NebiusMocker/pkg/nid"
	"github.com/kfirgollan/NebiusMocker/pkg/operations"
	"github.com/kfirgollan/NebiusMocker/pkg/serviceerror"
	"github.com/kfirgollan/NebiusMocker/pkg/store"
)

// sandboxGroups maps a sandbox role to the default group its user joins.
var sandboxGroups = map[string]string{
	auth.SandboxAdmin: "admins", auth.SandboxEditor: "editors", auth.SandboxViewer: "viewers",
}

// sandboxName is a sandbox (and its tenant's) name: DNS-label-like, so it is
// safe in tokens, URLs and resource names.
var sandboxName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,48}[a-z0-9])?$`)

// defaultSandboxProject is the project a sandbox gets when none is requested.
const defaultSandboxProject = "default"

// SandboxProject is a project requested for a sandbox.
type SandboxProject struct {
	Name   string `json:"name"`
	Region string `json:"region,omitempty"`
}

// Sandbox is one sandbox: a tenant of its own, its projects and the tokens of
// its admin, editor and viewer user accounts.
type Sandbox struct {
	Name     string
	TenantID string
	Projects []ProjectSpec
	// Principals maps a role (auth.SandboxAdmin, …) to its tenant user account.
	Principals map[string]string
}

// Token returns the sandbox token of role.
func (s Sandbox) Token(role string) string { return auth.SandboxToken(s.Name, role) }

// sandboxes creates, lists and deletes sandboxes. Create and delete are
// serialized; token lookups only read the index.
type sandboxes struct {
	cfg      config.Config
	log      *slog.Logger
	store    store.Store
	ops      *operations.Engine
	auditLog *audit.Log
	modules  []Module // enabled, in registration order
	dir      TenantDirectory
	dirName  string

	lifecycle sync.Mutex // serializes create and delete

	mu     sync.RWMutex
	byName map[string]string // sandbox name → tenant ID (this process's sandboxes)
}

var _ auth.Sandboxes = (*sandboxes)(nil)

func newSandboxes(cfg config.Config, log *slog.Logger, st store.Store, ops *operations.Engine, auditLog *audit.Log, modules []Module) *sandboxes {
	s := &sandboxes{
		cfg: cfg, log: log, store: st, ops: ops, auditLog: auditLog, modules: modules,
		byName: map[string]string{},
	}
	for _, m := range modules {
		if d, ok := m.(TenantDirectory); ok {
			s.dir, s.dirName = d, m.Name()
			break
		}
	}
	return s
}

// SandboxPrincipal implements auth.Sandboxes for an existing sandbox.
func (s *sandboxes) SandboxPrincipal(name, role string) (string, error) {
	s.mu.RLock()
	tenantID, ok := s.byName[name]
	s.mu.RUnlock()
	if !ok {
		hint := "create it with POST /_mocker/sandboxes"
		if s.cfg.Sandbox.AutoProvision {
			hint = "a gRPC request with this token creates it, or POST /_mocker/sandboxes"
		}
		return "", fmt.Errorf("%w %q: %s", auth.ErrUnknownSandbox, name, hint)
	}
	return s.principalID(tenantID, role)
}

// checkEnabled refuses sandboxes outside enforce mode and without IAM.
func (s *sandboxes) checkEnabled() error {
	if s.cfg.Authz != authz.ModeEnforce {
		mode := "audit"
		if s.cfg.Authz == authz.ModeOff {
			mode = "off"
		}
		return errs.BadState("", fmt.Sprintf(
			"sandboxes need NEBIUS_MOCKER_AUTHZ=enforce (it is %s): tenants are isolated only when authorization is enforced",
			mode))
	}
	if s.dir == nil {
		return errs.BadState("", "sandboxes need the iam service (NEBIUS_MOCKER_SERVICES)")
	}
	return nil
}

// tenantID derives a sandbox's tenant ID from its name, so it is the same in
// every run and agents can recompute it.
func (s *sandboxes) tenantID(name string) (string, error) {
	return nid.Deterministic("tenant", s.cfg.Regions[0].RoutingCode, "sandbox/"+name)
}

func (s *sandboxes) principalID(tenantID, role string) (string, error) {
	return nid.Deterministic("tenantuseraccount", s.cfg.Regions[0].RoutingCode, tenantID+"/"+role)
}

// spec validates a create request and derives every ID.
func (s *sandboxes) spec(name string, projects []SandboxProject) (TenantSpec, error) {
	if !sandboxName.MatchString(name) {
		return TenantSpec{}, errs.BadRequest(errs.Violation{
			Field: "name", Message: "want 1-50 lowercase letters, digits and '-', starting with a letter and not ending with '-'",
		})
	}
	if name == seededName {
		return TenantSpec{}, errs.BadRequest(errs.Violation{Field: "name", Message: `"default" is the seeded tenant's name`})
	}
	tenantID, err := s.tenantID(name)
	if err != nil {
		return TenantSpec{}, err
	}
	spec := TenantSpec{ID: tenantID, Name: name, Members: map[string][]string{}}
	for _, role := range auth.SandboxRoles {
		p, err := s.principalID(tenantID, role)
		if err != nil {
			return TenantSpec{}, err
		}
		spec.Members[sandboxGroups[role]] = []string{p}
	}
	if len(projects) == 0 {
		projects = []SandboxProject{{Name: defaultSandboxProject}}
	}
	seeds := make([]config.ProjectSeed, 0, len(projects))
	for _, p := range projects {
		seeds = append(seeds, config.ProjectSeed{Name: p.Name, Region: p.Region})
	}
	resolved, err := s.cfg.ResolveProjects(tenantID, seeds)
	if err != nil {
		return TenantSpec{}, errs.BadRequest(errs.Violation{Field: "projects", Message: err.Error()})
	}
	for _, p := range resolved {
		spec.Projects = append(spec.Projects, ProjectSpec{ID: p.ID, Name: p.Name, Region: p.Region})
	}
	return spec, nil
}

// Create creates the sandbox, or completes it (adding missing projects) if it
// exists, and reports whether its tenant was created.
func (s *sandboxes) Create(ctx context.Context, name string, projects []SandboxProject) (Sandbox, bool, error) {
	if err := s.checkEnabled(); err != nil {
		return Sandbox{}, false, err
	}
	spec, err := s.spec(name, projects)
	if err != nil {
		return Sandbox{}, false, err
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	info, created, err := s.dir.EnsureTenant(ctx, spec)
	if err != nil {
		return Sandbox{}, false, fmt.Errorf("sandbox %s: %w", name, err)
	}
	for _, m := range s.modules {
		if p, ok := m.(TenantProvisioner); ok {
			if err := p.ProvisionTenant(ctx, info.Scope()); err != nil {
				return Sandbox{}, false, fmt.Errorf("sandbox %s: provision %s: %w", name, m.Name(), err)
			}
		}
	}
	s.mu.Lock()
	s.byName[name] = info.ID
	s.mu.Unlock()
	if created {
		s.log.InfoContext(ctx, "sandbox created", "name", name, "tenant", info.ID)
	}
	sb, err := s.view(name, info)
	return sb, created, err
}

// provision returns the principal of a sandbox token's role, creating the
// sandbox with defaults first if auto-provisioning is on.
func (s *sandboxes) provision(ctx context.Context, name, role string) error {
	if _, err := s.SandboxPrincipal(name, role); err == nil || !s.cfg.Sandbox.AutoProvision {
		return nil // known, or left to the authenticator to reject
	}
	_, _, err := s.Create(ctx, name, nil)
	return err
}

// List returns this process's sandboxes, ordered by name.
func (s *sandboxes) List(ctx context.Context) ([]Sandbox, error) {
	s.mu.RLock()
	names := make([]string, 0, len(s.byName))
	for n := range s.byName {
		names = append(names, n)
	}
	s.mu.RUnlock()
	slices.Sort(names)
	out := make([]Sandbox, 0, len(names))
	for _, n := range names {
		sb, err := s.Get(ctx, n)
		if errs.IsKind(err, errs.KindNotFound) {
			continue // deleted meanwhile
		}
		if err != nil {
			return nil, err
		}
		out = append(out, sb)
	}
	return out, nil
}

// Get returns one sandbox by name or tenant ID.
func (s *sandboxes) Get(ctx context.Context, ref string) (Sandbox, error) {
	name, tenantID, err := s.resolve(ref)
	if err != nil {
		return Sandbox{}, err
	}
	info, err := s.dir.Tenant(ctx, tenantID)
	if err != nil {
		return Sandbox{}, err
	}
	return s.view(name, info)
}

// resolve finds a sandbox of this process by name or tenant ID.
func (s *sandboxes) resolve(ref string) (name, tenantID string, err error) {
	if s.dir == nil {
		return "", "", errs.NotFound(ref)
	}
	if ref == s.cfg.TenantID || ref == seededName {
		return "", "", errs.BadRequest(errs.Violation{Field: "tenant_id", Message: "the seeded default tenant is not a sandbox"})
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if id, ok := s.byName[ref]; ok {
		return ref, id, nil
	}
	for n, id := range s.byName {
		if id == ref {
			return n, id, nil
		}
	}
	return "", "", errs.NotFound(ref)
}

func (s *sandboxes) view(name string, info TenantInfo) (Sandbox, error) {
	sb := Sandbox{Name: name, TenantID: info.ID, Projects: info.Projects, Principals: map[string]string{}}
	for _, role := range auth.SandboxRoles {
		p, err := s.principalID(info.ID, role)
		if err != nil {
			return Sandbox{}, err
		}
		sb.Principals[role] = p
	}
	return sb, nil
}

// Delete purges the sandbox from every module, then sweeps (and returns)
// whatever records the module purges left behind; a correct set of purges
// leaves none.
func (s *sandboxes) Delete(ctx context.Context, ref string) ([]store.Record, error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	name, tenantID, err := s.resolve(ref)
	if err != nil {
		return nil, err
	}
	info, err := s.dir.Tenant(ctx, tenantID)
	if err != nil && !errs.IsKind(err, errs.KindNotFound) {
		return nil, err
	}
	scope := info.Scope()
	scope.TenantID = tenantID
	owned, err := s.ownedBy(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if err := s.checkIdle(ctx, tenantID, owned); err != nil {
		return nil, err
	}
	for _, m := range slices.Backward(s.modules) {
		if p, ok := m.(TenantPurger); ok && m.Name() != s.dirName {
			if err := p.PurgeTenant(ctx, scope); err != nil {
				return nil, fmt.Errorf("purge %s: %w", m.Name(), err)
			}
		}
	}
	// Everything still below the tenant now is IAM's, or a missed purge.
	remaining, err := s.subtree(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if err := s.dir.PurgeTenant(ctx, scope); err != nil {
		return nil, fmt.Errorf("purge %s: %w", s.dirName, err)
	}
	leftovers, err := s.sweep(ctx, tenantID, scope.ProjectIDs, remaining)
	if err != nil {
		return nil, err
	}
	if _, err := s.ops.Purge(ctx, owned.match); err != nil {
		return nil, err
	}
	s.auditLog.PurgeTenant(tenantID)
	s.mu.Lock()
	delete(s.byName, name)
	s.mu.Unlock()
	s.log.InfoContext(ctx, "sandbox deleted", "name", name, "tenant", tenantID, "leftovers", len(leftovers))
	return leftovers, nil
}

// owned is what belongs to a tenant, for its operations: every resource
// below it and every principal of it.
type owned struct{ ids map[string]bool }

func (o owned) match(op *operations.Operation) bool {
	return o.ids[op.ResourceID] || o.ids[op.CreatedBy]
}

func (s *sandboxes) ownedBy(ctx context.Context, tenantID string) (owned, error) {
	recs, err := s.subtree(ctx, tenantID)
	if err != nil {
		return owned{}, err
	}
	o := owned{ids: map[string]bool{tenantID: true}}
	for _, r := range recs {
		o.ids[r.ID] = true
	}
	return o, nil
}

// checkIdle refuses to purge a tenant with running operations: their work
// would write back state after the purge.
func (s *sandboxes) checkIdle(ctx context.Context, tenantID string, o owned) error {
	running, err := s.ops.Running(ctx, o.match)
	if err != nil {
		return err
	}
	if len(running) == 0 {
		return nil
	}
	ids := make([]string, 0, len(running))
	for _, op := range running {
		ids = append(ids, op.ID)
	}
	slices.Sort(ids)
	e := errs.OperationConflict(ids[0], tenantID)
	e.Message = "the sandbox has running operations (" + strings.Join(ids, ", ") + "); wait for them and retry"
	return e
}

func (s *sandboxes) subtree(ctx context.Context, id string) ([]store.Record, error) {
	var out []store.Record
	err := s.store.View(ctx, func(tx store.Tx) error {
		var err error
		out, err = store.Subtree(tx, id)
		return err
	})
	return out, err
}

// sweep deletes what is still below the tenant or its projects, and any of
// before that survived, logging each record: it is a module purge that
// missed something. It returns what it deleted.
func (s *sandboxes) sweep(ctx context.Context, tenantID string, projectIDs []string, before []store.Record) ([]store.Record, error) {
	var left []store.Record
	err := s.store.Update(ctx, func(tx store.Tx) error {
		var err error
		if left, err = leftovers(tx, append([]string{tenantID}, projectIDs...), before); err != nil {
			return err
		}
		for _, r := range left {
			if err := tx.Delete(r.Kind, r.ID); err != nil {
				return fmt.Errorf("sweep %s %s: %w", r.Kind, r.ID, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, r := range left {
		s.log.WarnContext(ctx, "sandbox delete: record left by a module purge", "tenant", tenantID,
			"kind", r.Kind, "id", r.ID, "parent", r.ParentID)
	}
	return left, nil
}

// leftovers returns the records of before that still exist and everything
// below roots or below any record of before, once each.
func leftovers(tx store.Tx, roots []string, before []store.Record) ([]store.Record, error) {
	var out []store.Record
	seen := map[string]bool{}
	add := func(r store.Record) {
		if k := r.Kind + "/" + r.ID; !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	for _, r := range before {
		if cur, err := tx.Get(r.Kind, r.ID); err == nil {
			add(cur)
		}
		roots = append(roots, r.ID)
	}
	for _, root := range roots {
		below, err := store.Subtree(tx, root)
		if err != nil {
			return nil, err
		}
		for _, r := range below {
			add(r)
		}
	}
	return out, nil
}

// provisionInterceptor creates the sandbox named by a sandbox token before
// authentication resolves the token (auto-provisioning).
func (s *sandboxes) provisionInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		token, ok := interceptors.BearerToken(ctx)
		if !ok || !strings.HasPrefix(token, auth.SandboxTokenPrefix) {
			return next(ctx, req)
		}
		name, role, _, err := auth.ParseSandboxToken(token)
		if err != nil {
			return next(ctx, req) // the authenticator rejects it
		}
		if err := s.provision(ctx, name, role); err != nil {
			return nil, serviceerror.FromDomain(ctx, err)
		}
		return next(ctx, req)
	}
}
