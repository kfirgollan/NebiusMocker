package authz

import (
	"context"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// RootResolver returns the top-most ancestor (the tenant) of a resource, or
// an errs.NotFound error when the resource does not exist. *Engine satisfies
// it.
type RootResolver interface {
	Root(ctx context.Context, id string) (string, error)
}

// RequireSameTenant checks that refID, a resource referenced by ID in a
// request on a resource under parentID, lives in the same tenant as
// parentID. Tenants are isolated from each other: a reference to another
// tenant's resource is answered exactly like a reference to a missing one,
// errs.NotFound(refID), so it reveals neither its existence nor its project.
// Call it before any other check on the referenced resource.
func RequireSameTenant(ctx context.Context, r RootResolver, refID, parentID string) error {
	refRoot, err := r.Root(ctx, refID)
	if errs.IsKind(err, errs.KindNotFound) {
		return errs.NotFound(refID)
	}
	if err != nil {
		return fmt.Errorf("tenant of %s: %w", refID, err)
	}
	parentRoot, err := r.Root(ctx, parentID)
	if err != nil {
		return fmt.Errorf("tenant of %s: %w", parentID, err)
	}
	if refRoot != parentRoot {
		return errs.NotFound(refID)
	}
	return nil
}
