package domain

import (
	"context"
	"errors"
	"fmt"

	computepb "github.com/nebius/gosdk/proto/nebius/compute/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
)

// ProjectImages lists the images of a project (satisfied by the image repository).
type ProjectImages interface {
	All(ctx context.Context, parentID string) ([]*computepb.Image, error)
}

// PurgeDeps are the dependencies of PurgeBackends. All are required.
type PurgeDeps struct {
	Images      ProjectImages
	Blobs       Blobs
	Filesystems FilesystemRepository
	Data        FilesystemData
}

const purgePageSize = 100

// PurgeBackends deletes the object-store data of every image and filesystem
// of the projects: the image payloads and each filesystem's backing bucket.
// It keeps the records, which the caller removes afterwards. Data that is
// already gone counts as success, so a retried purge succeeds.
func PurgeBackends(ctx context.Context, d PurgeDeps, projectIDs []string) error {
	var errList []error
	for _, projectID := range projectIDs {
		errList = append(errList, purgeImages(ctx, d, projectID), purgeFilesystems(ctx, d, projectID))
	}
	return errors.Join(errList...)
}

func purgeImages(ctx context.Context, d PurgeDeps, projectID string) error {
	images, err := d.Images.All(ctx, projectID)
	if err != nil {
		return fmt.Errorf("list images of %s: %w", projectID, err)
	}
	var errList []error
	for _, img := range images {
		id := img.GetMetadata().GetId()
		if err := d.Blobs.DeleteImage(ctx, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
			errList = append(errList, fmt.Errorf("delete payload of image %s: %w", id, err))
		}
	}
	return errors.Join(errList...)
}

func purgeFilesystems(ctx context.Context, d PurgeDeps, projectID string) error {
	var errList []error
	token := ""
	for {
		page, err := d.Filesystems.List(ctx, projectID, purgePageSize, token)
		if err != nil {
			return errors.Join(append(errList, fmt.Errorf("list filesystems of %s: %w", projectID, err))...)
		}
		for _, fs := range page.Items {
			id := fs.GetMetadata().GetId()
			if err := d.Data.Purge(ctx, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
				errList = append(errList, fmt.Errorf("purge data of filesystem %s: %w", id, err))
			}
		}
		if token = page.NextPageToken; token == "" {
			return errors.Join(errList...)
		}
	}
}
