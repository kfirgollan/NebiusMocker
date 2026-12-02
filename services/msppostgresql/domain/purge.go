package domain

import (
	"context"
	"fmt"
	"slices"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// PurgeProjects removes every cluster and every backup of the given projects,
// in any state. Per cluster it tears down the backend (containers, data
// volumes, pooler) and then purges its archive (every backup and archived WAL
// segment), including the archives of clusters whose record is already gone
// but whose backups (found through the project in their own record) remain.
// The records follow. The operations lifecycle is skipped and anything already
// gone is tolerated, so a retry after a partial failure succeeds.
func (s *Service) PurgeProjects(ctx context.Context, projectIDs []string) error {
	var live []string
	for _, projectID := range projectIDs {
		ids, err := s.clusterIDs(ctx, projectID)
		if err != nil {
			return err
		}
		live = append(live, ids...)
	}
	all, err := s.d.Backups.All(ctx)
	if err != nil {
		return fmt.Errorf("list backups: %w", err)
	}
	archived := slices.Clone(live)
	for _, r := range all {
		if slices.Contains(projectIDs, r.ProjectID) {
			archived = append(archived, r.Backup.GetSourceClusterId())
		}
	}
	for _, id := range live {
		if err := s.d.Backend.DeleteCluster(ctx, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
			return fmt.Errorf("delete backend cluster %s: %w", id, err)
		}
		s.forgetLock(id)
	}
	slices.Sort(archived)
	for _, id := range slices.Compact(archived) {
		if err := s.d.Backend.PurgeArchive(ctx, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
			return fmt.Errorf("delete archive of cluster %s: %w", id, err)
		}
	}
	if err := s.d.Backups.DeleteInProjects(ctx, projectIDs); err != nil {
		return err
	}
	return s.d.Clusters.DeleteInProjects(ctx, projectIDs)
}

// clusterIDs lists every cluster of the project, whatever its state.
func (s *Service) clusterIDs(ctx context.Context, projectID string) ([]string, error) {
	var ids []string
	token := ""
	for {
		page, err := s.d.Clusters.List(ctx, projectID, maxPageSize, token)
		if err != nil {
			return nil, fmt.Errorf("list clusters of %s: %w", projectID, err)
		}
		for _, c := range page.Items {
			ids = append(ids, c.GetMetadata().GetId())
		}
		if page.NextPageToken == "" {
			return ids, nil
		}
		token = page.NextPageToken
	}
}
