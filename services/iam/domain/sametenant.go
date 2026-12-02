package domain

import (
	"context"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// requireSameTenant fails with NotFound(refID) when refID is not in the same
// tenant as parentID, exactly as if refID did not exist, so a request in one
// tenant cannot probe the principals or resources of another.
func requireSameTenant(ctx context.Context, h Hierarchy, refID, parentID string) error {
	refRoot, err := h.Root(ctx, refID)
	if errs.IsKind(err, errs.KindNotFound) {
		return errs.NotFound(refID)
	}
	if err != nil {
		return fmt.Errorf("resolve tenant of %s: %w", refID, err)
	}
	parentRoot, err := h.Root(ctx, parentID)
	if err != nil {
		return fmt.Errorf("resolve tenant of %s: %w", parentID, err)
	}
	if refRoot != parentRoot {
		return errs.NotFound(refID)
	}
	return nil
}
