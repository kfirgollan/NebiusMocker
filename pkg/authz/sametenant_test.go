package authz_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

func TestRequireSameTenant(t *testing.T) {
	t.Parallel()
	parents := map[string]string{
		"tenant-a": "", "tenant-b": "",
		"project-a1": "tenant-a", "project-a2": "tenant-a", "project-b1": "tenant-b",
		"vpcnetwork-a2": "project-a2", "vpcnetwork-b1": "project-b1",
	}
	e := authz.NewEngine(authz.DefaultCatalog())
	for _, kind := range []string{"tenant", "project", "vpcnetwork"} {
		e.RegisterKind(kind, func(_ context.Context, id string) (string, error) {
			p, ok := parents[id]
			if !ok {
				return "", errs.NotFound(id)
			}
			return p, nil
		})
	}
	tests := []struct {
		name, ref, parent string
		wantNotFound      bool
	}{
		{name: "same project", ref: "vpcnetwork-a2", parent: "project-a2"},
		{name: "other project of the tenant", ref: "vpcnetwork-a2", parent: "project-a1"},
		{name: "other tenant", ref: "vpcnetwork-b1", parent: "project-a1", wantNotFound: true},
		{name: "missing", ref: "vpcnetwork-zz", parent: "project-a1", wantNotFound: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := authz.RequireSameTenant(t.Context(), e, tt.ref, tt.parent)
			if tt.wantNotFound {
				if !errs.IsKind(err, errs.KindNotFound) {
					t.Fatalf("err = %v, want NotFound", err)
				}
				if e, ok := errors.AsType[*errs.Error](err); ok && e.ResourceID != tt.ref {
					t.Errorf("resource = %q, want %q (nothing about the other tenant)", e.ResourceID, tt.ref)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
		})
	}
}
