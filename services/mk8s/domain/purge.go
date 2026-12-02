package domain

import (
	"context"
	"fmt"
)

// PurgeProjects removes every cluster of the given projects, in any state:
// the backend control plane with its containers, volumes and networks, then
// the cluster records with their node groups and network binding. It skips
// the operations lifecycle and tolerates clusters the backend no longer
// knows, so a retry after a partial failure succeeds. The node group nodes
// are compute instances, which compute purges itself.
func (s *Service) PurgeProjects(ctx context.Context, projectIDs []string) error {
	for _, projectID := range projectIDs {
		token := ""
		for {
			page, err := s.d.Clusters.List(ctx, projectID, maxPageSize, token)
			if err != nil {
				return fmt.Errorf("list clusters of %s: %w", projectID, err)
			}
			for _, c := range page.Items {
				id := c.GetMetadata().GetId()
				if err := s.d.Backend.DeleteCluster(ctx, id); err != nil {
					return fmt.Errorf("delete backend cluster %s: %w", id, err)
				}
				s.forgetLock(id)
			}
			if page.NextPageToken == "" {
				break
			}
			token = page.NextPageToken
		}
	}
	return s.d.Clusters.DeleteInProjects(ctx, projectIDs)
}
