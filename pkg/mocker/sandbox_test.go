package mocker

import (
	"context"
	"log/slog"
	"slices"
	"testing"

	"google.golang.org/grpc"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/store"
)

// fakeDir is a TenantDirectory over the store: tenant and project records.
type fakeDir struct {
	st     store.Store
	events *[]string
}

func (*fakeDir) Name() string                                                { return "iam" }
func (*fakeDir) Register(context.Context, grpc.ServiceRegistrar, Deps) error { return nil }

func (d *fakeDir) EnsureTenant(ctx context.Context, spec TenantSpec) (TenantInfo, bool, error) {
	err := d.st.Update(ctx, func(tx store.Tx) error {
		if _, err := tx.Put(store.Record{Kind: "tenant", ID: spec.ID, Name: spec.Name}); err != nil {
			return err
		}
		for _, p := range spec.Projects {
			if _, err := tx.Put(store.Record{Kind: "project", ID: p.ID, ParentID: spec.ID, Name: p.Name}); err != nil {
				return err
			}
		}
		return nil
	})
	return TenantInfo{ID: spec.ID, Name: spec.Name, Projects: spec.Projects}, true, err
}

func (d *fakeDir) Tenant(ctx context.Context, id string) (TenantInfo, error) {
	info := TenantInfo{ID: id}
	err := d.st.View(ctx, func(tx store.Tx) error {
		if _, err := tx.Get("tenant", id); err != nil {
			return errs.NotFound(id)
		}
		ps, err := tx.List(store.ListQuery{Kind: "project", ParentID: id})
		for _, p := range ps {
			info.Projects = append(info.Projects, ProjectSpec{ID: p.ID, Name: p.Name})
		}
		return err
	})
	return info, err
}

func (*fakeDir) Tenants(context.Context) ([]TenantInfo, error) { return nil, nil }

// PurgeTenant deletes only its own kinds, like the IAM module.
func (d *fakeDir) PurgeTenant(ctx context.Context, scope TenantScope) error {
	*d.events = append(*d.events, "purge iam")
	return d.st.Update(ctx, func(tx store.Tx) error {
		for _, p := range scope.ProjectIDs {
			_ = tx.Delete("project", p) // idempotent
		}
		_ = tx.Delete("tenant", scope.TenantID)
		return nil
	})
}

// fakeArea provisions one record per project; leaky areas forget to purge it.
type fakeArea struct {
	name   string
	leaky  bool
	st     store.Store
	events *[]string
}

func (a *fakeArea) Name() string                                              { return a.name }
func (*fakeArea) Register(context.Context, grpc.ServiceRegistrar, Deps) error { return nil }

func (a *fakeArea) ProvisionTenant(ctx context.Context, scope TenantScope) error {
	*a.events = append(*a.events, "provision "+a.name)
	return a.st.Update(ctx, func(tx store.Tx) error {
		for _, p := range scope.ProjectIDs {
			if _, err := tx.Put(store.Record{Kind: a.name, ID: a.name + "-" + p, ParentID: p}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *fakeArea) PurgeTenant(ctx context.Context, scope TenantScope) error {
	*a.events = append(*a.events, "purge "+a.name)
	if a.leaky {
		return nil
	}
	return a.st.Update(ctx, func(tx store.Tx) error {
		for _, p := range scope.ProjectIDs {
			_ = tx.Delete(a.name, a.name+"-"+p)
		}
		return nil
	})
}

func TestSandboxPurgeOrderAndBackstop(t *testing.T) {
	t.Parallel()
	var events []string
	cfg := config.Default()
	cfg.Listen = "127.0.0.1:0"
	cfg.Authz = authz.ModeEnforce
	st := store.NewMemory()
	dir := &fakeDir{st: st, events: &events}
	mods := []Module{dir, &fakeArea{name: "vpc", st: st, events: &events}, &fakeArea{name: "compute", leaky: true, st: st, events: &events}}
	s, err := New(cfg, slog.New(slog.DiscardHandler), mods)
	if err != nil {
		t.Fatal(err)
	}
	s.sandboxes.store = st

	sb, created, err := s.sandboxes.Create(t.Context(), "agent", nil)
	if err != nil || !created {
		t.Fatalf("Create = %+v, %v, %v", sb, created, err)
	}
	left, err := s.sandboxes.Delete(t.Context(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"provision vpc", "provision compute", "purge compute", "purge vpc", "purge iam"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if len(left) != 1 || left[0].Kind != "compute" {
		t.Fatalf("leftovers = %+v, want the leaky compute record", left)
	}
	err = st.View(t.Context(), func(tx store.Tx) error {
		rest, err := tx.List(store.ListQuery{Kind: "compute", AnyParent: true})
		if len(rest) != 0 {
			t.Errorf("backstop left %+v", rest)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.sandboxes.SandboxPrincipal("agent", "admin"); err == nil {
		t.Fatal("deleted sandbox still resolves its token")
	}
}
