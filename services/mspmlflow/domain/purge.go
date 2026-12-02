package domain

import (
	"context"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// PurgeProjects removes every cluster of the given projects, in any state:
// the backend tracking server with its containers and volumes, the artifact
// access key it holds, then the cluster records with their internals. The
// artifacts in the user's bucket are storage's to purge. It skips the
// operations lifecycle and tolerates anything already gone, so a retry after
// a partial failure succeeds.
func (s *Service) PurgeProjects(ctx context.Context, projectIDs []string) error {
	for _, projectID := range projectIDs {
		token := ""
		for {
			page, err := s.d.Clusters.List(ctx, projectID, maxPageSize, token)
			if err != nil {
				return fmt.Errorf("list clusters of %s: %w", projectID, err)
			}
			for _, c := range page.Items {
				if err := s.purgeCluster(ctx, c.GetMetadata().GetId()); err != nil {
					return err
				}
			}
			if page.NextPageToken == "" {
				break
			}
			token = page.NextPageToken
		}
	}
	return s.d.Clusters.DeleteInProjects(ctx, projectIDs)
}

func (s *Service) purgeCluster(ctx context.Context, id string) error {
	if err := s.d.Backend.DeleteCluster(ctx, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
		return fmt.Errorf("delete backend cluster %s: %w", id, err)
	}
	in, err := s.d.Internals.Get(ctx, id)
	if err != nil && !errs.IsKind(err, errs.KindNotFound) {
		return err
	}
	if keys, ok := s.d.Peers.SystemAccessKeys(); ok && in.AccessKeyID != "" {
		if err := keys.DeleteSystemAccessKey(ctx, in.AccessKeyID); err != nil && !errs.IsKind(err, errs.KindNotFound) {
			return fmt.Errorf("delete the artifact access key of %s: %w", id, err)
		}
	}
	return s.d.Internals.Delete(ctx, id)
}
