package dal

import (
	"context"
	"errors"
	"fmt"

	"github.com/kfirgollan/NebiusMocker/pkg/store"
	"github.com/kfirgollan/NebiusMocker/services/iam/domain"
)

// iamKinds are the record kinds the IAM module stores, resource kinds and
// internal ones alike.
var iamKinds = map[string]bool{
	domain.KindTenant: true, domain.KindProject: true, domain.KindGroup: true,
	domain.KindGroupMembership: true, domain.KindAccessPermit: true, domain.KindTenantUserAccount: true,
	domain.KindServiceAccount: true, domain.KindAccessKey: true, domain.KindAuthPublicKey: true,
	domain.KindFederation: true, domain.KindFederationCertificate: true, domain.KindFederatedCredentials: true,
	domain.KindInvitation: true, kindInvitationValidity: true,
	// Root-level indexes, deleted with the record they index.
	kindAwsKeyIndex: true, kindUserAttributes: true,
}

// TenantPurgeRepo deletes one tenant's IAM records.
type TenantPurgeRepo struct{ st store.Store }

var _ domain.TenantPurgeRepository = (*TenantPurgeRepo)(nil)

// NewTenantPurgeRepo returns a TenantPurgeRepo over st.
func NewTenantPurgeRepo(st store.Store) *TenantPurgeRepo { return &TenantPurgeRepo{st: st} }

// PurgeTenant deletes, in one transaction, every IAM record below the tenant
// and below each of projectIDs, the root-level indexes of those records, the
// projects and the tenant. Records of other modules are left alone: they are
// purged by their modules first, and anything left is the core's to report.
// It returns the IDs of the deleted service accounts and tenant user accounts.
func (r *TenantPurgeRepo) PurgeTenant(ctx context.Context, tenantID string, projectIDs []string) ([]string, error) {
	var principals []string
	err := r.st.Update(ctx, func(tx store.Tx) error {
		principals = nil
		recs, err := iamRecordsBelow(tx, append([]string{tenantID}, projectIDs...))
		if err != nil {
			return err
		}
		for _, rec := range recs {
			if err := purgeRecord(tx, rec); err != nil {
				return err
			}
			if rec.Kind == domain.KindServiceAccount || rec.Kind == domain.KindTenantUserAccount {
				principals = append(principals, rec.ID)
			}
		}
		return deleteIfPresent(tx, domain.KindTenant, tenantID)
	})
	if err != nil {
		return nil, fmt.Errorf("purge IAM records of %s: %w", tenantID, err)
	}
	return principals, nil
}

// iamRecordsBelow returns the IAM records below each of roots, once each.
func iamRecordsBelow(tx store.Tx, roots []string) ([]store.Record, error) {
	seen := map[string]bool{}
	var out []store.Record
	for _, root := range roots {
		below, err := store.Subtree(tx, root)
		if err != nil {
			return nil, err
		}
		for _, rec := range below {
			if key := rec.Kind + "/" + rec.ID; iamKinds[rec.Kind] && !seen[key] {
				seen[key] = true
				out = append(out, rec)
			}
		}
	}
	return out, nil
}

// purgeRecord deletes rec and the root-level index entry that points at it.
func purgeRecord(tx store.Tx, rec store.Record) error {
	switch rec.Kind {
	case domain.KindAccessKey:
		k, err := decode(rec, newAccessKey)
		if err != nil {
			return err
		}
		if awsID := k.GetStatus().GetAwsAccessKeyId(); awsID != "" {
			if err := deleteIfPresent(tx, kindAwsKeyIndex, awsID); err != nil {
				return err
			}
		}
	case domain.KindTenantUserAccount:
		if err := deleteIfPresent(tx, kindUserAttributes, rec.ID); err != nil {
			return err
		}
	}
	return deleteIfPresent(tx, rec.Kind, rec.ID)
}

func deleteIfPresent(tx store.Tx, kind, id string) error {
	if err := tx.Delete(kind, id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("delete %s %s: %w", kind, id, err)
	}
	return nil
}
