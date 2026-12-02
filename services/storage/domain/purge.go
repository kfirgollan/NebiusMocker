package domain

import (
	"context"
	"errors"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/objstore"
)

const purgePageSize = 100

// PurgeProjects tears down the backend of every bucket of the projects, in
// any state (SCHEDULED_FOR_DELETION included): the backing object-store
// bucket with all its object versions and incomplete multipart uploads, or
// the filesystem exposure of a filesystem bucket. It keeps the bucket
// records, which the caller removes afterwards. A bucket or exposure that is
// already gone counts as success, so a retried purge succeeds.
func (s *BucketService) PurgeProjects(ctx context.Context, projectIDs []string) error {
	var errList []error
	for _, projectID := range projectIDs {
		token := ""
		for {
			page, err := s.buckets.List(ctx, projectID, purgePageSize, token)
			if err != nil {
				errList = append(errList, fmt.Errorf("list buckets of %s: %w", projectID, err))
				break
			}
			for _, b := range page.Items {
				if err := s.purgeBackend(ctx, b.GetMetadata().GetId()); err != nil {
					errList = append(errList, err)
				}
			}
			if token = page.NextPageToken; token == "" {
				break
			}
		}
	}
	return errors.Join(errList...)
}

func (s *BucketService) purgeBackend(ctx context.Context, id string) error {
	b, err := s.buckets.Get(ctx, id)
	if err != nil {
		if errs.IsKind(err, errs.KindNotFound) {
			return nil
		}
		return err
	}
	if fsID := b.GetSpec().GetFilesystemBucket().GetFilesystemId(); fsID != "" {
		if s.filesystems == nil {
			return nil
		}
		if err := s.filesystems.Unexpose(ctx, fsID, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
			return fmt.Errorf("unexpose filesystem %s from bucket %s: %w", fsID, id, err)
		}
		return nil
	}
	name := b.GetMetadata().GetName()
	// DeleteBucket removes every object version, delete marker and
	// incomplete multipart upload with the bucket.
	if err := s.backend.DeleteBucket(ctx, name); err != nil && !errors.Is(err, objstore.ErrBucketNotFound) {
		return fmt.Errorf("delete backing bucket %s: %w", name, err)
	}
	return nil
}

// PurgeProjects deletes every transfer of the projects with its iteration
// history, interrupting running iterations first. A transfer already gone is
// not an error.
func (s *TransferService) PurgeProjects(ctx context.Context, projectIDs []string) error {
	var errList []error
	for _, projectID := range projectIDs {
		token := ""
		for {
			page, err := s.repo.List(ctx, projectID, 0, purgePageSize, token)
			if err != nil {
				errList = append(errList, fmt.Errorf("list transfers of %s: %w", projectID, err))
				break
			}
			for _, rec := range page.Items {
				if err := s.purgeTransfer(ctx, rec.Metadata().GetId()); err != nil {
					errList = append(errList, err)
				}
			}
			if token = page.NextPageToken; token == "" {
				break
			}
		}
	}
	return errors.Join(errList...)
}

func (s *TransferService) purgeTransfer(ctx context.Context, id string) error {
	var ri *runningIteration
	err := s.mutate(ctx, id, func(rec *TransferRecord, cur *runningIteration) error {
		rec.Status.State = TransferDeleting
		ri = cur
		return nil
	})
	if errs.IsKind(err, errs.KindNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("mark transfer %s deleting: %w", id, err)
	}
	if ri != nil {
		if err := interrupt(ctx, ri); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.repo.Delete(ctx, id); err != nil && !errs.IsKind(err, errs.KindNotFound) {
		return fmt.Errorf("delete transfer %s: %w", id, err)
	}
	return nil
}
