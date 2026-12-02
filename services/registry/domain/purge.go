package domain

import (
	"context"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// PurgeProjects removes every registry of the given projects, in any state:
// its backend namespace with all repositories and images, its artifact index
// entries and its record. It skips the operations lifecycle and tolerates
// resources that are already gone, so a retry after a partial failure succeeds.
func (s *RegistryService) PurgeProjects(ctx context.Context, projectIDs []string) error {
	for _, projectID := range projectIDs {
		ids, err := s.registryIDs(ctx, projectID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.backend.DeleteNamespace(ctx, Namespace(id)); err != nil && !errs.IsKind(err, errs.KindNotFound) {
				return fmt.Errorf("delete backend namespace of %s: %w", id, err)
			}
			if err := s.index.DeleteRegistry(ctx, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
				return fmt.Errorf("forget artifacts of %s: %w", id, err)
			}
			if err := s.repo.Delete(ctx, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
				return fmt.Errorf("delete registry %s: %w", id, err)
			}
		}
	}
	return nil
}

// registryIDs lists every registry of the project, whatever its state.
func (s *RegistryService) registryIDs(ctx context.Context, projectID string) ([]string, error) {
	var ids []string
	token := ""
	for {
		page, err := s.repo.List(ctx, projectID, maxPageSize, token)
		if err != nil {
			return nil, fmt.Errorf("list registries of %s: %w", projectID, err)
		}
		for _, r := range page.Items {
			ids = append(ids, r.GetMetadata().GetId())
		}
		if page.NextPageToken == "" {
			return ids, nil
		}
		token = page.NextPageToken
	}
}
