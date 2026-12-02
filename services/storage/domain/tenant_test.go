package domain_test

import (
	"errors"
	"strings"
	"testing"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	storagepb "github.com/nebius/gosdk/proto/nebius/storage/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/services/storage/domain"
)

// violationsOf returns the violations of a BadRequest error as "field: message".
func violationsOf(t *testing.T, err error) []string {
	t.Helper()
	e, ok := errors.AsType[*errs.Error](err)
	if !ok || e.Kind != errs.KindBadRequest {
		t.Fatalf("err = %v, want BadRequest", err)
	}
	out := make([]string, 0, len(e.Violations))
	for _, v := range e.Violations {
		out = append(out, v.Field+": "+v.Message)
	}
	return out
}

// TestInventoryForeignTenantDestination: a destination bucket of another
// tenant is answered exactly like a missing one whatever its state or type.
func TestInventoryForeignTenantDestination(t *testing.T) {
	t.Parallel()
	for name, state := range map[string]storagepb.BucketStatus_State{
		"active":   storagepb.BucketStatus_ACTIVE,
		"creating": storagepb.BucketStatus_CREATING,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newInvFixture(t)
			const foreign = "storagebucket-foreign"
			f.buckets.items = append(f.buckets.items, &storagepb.Bucket{
				Metadata: &commonpb.ResourceMetadata{Id: foreign, ParentId: foreignProjectID, Name: foreign},
				Spec:     &storagepb.BucketSpec{},
				Status:   &storagepb.BucketStatus{State: state, BucketType: storagepb.BucketStatus_REGULAR},
			})
			spec := invSpec()
			spec.DestinationBucketId = foreign
			_, err := f.tryCreate(invAs(t, "user-1"), "c", spec)
			got := violationsOf(t, err)

			spec.DestinationBucketId = "storagebucket-nope"
			_, err = f.tryCreate(invAs(t, "user-1"), "c", spec)
			want := violationsOf(t, err)
			if len(got) != 1 || strings.ReplaceAll(got[0], foreign, "X") != strings.ReplaceAll(want[0], "storagebucket-nope", "X") {
				t.Errorf("foreign destination = %v, want the missing-bucket answer %v", got, want)
			}
			if page, _ := f.svc.List(t.Context(), invSrc, 0, ""); len(page.Items) != 0 {
				t.Errorf("inventories created = %d, want 0", len(page.Items))
			}
		})
	}
}

// TestTransferForeignTenantBucket: a Nebius bucket of another tenant answers
// like a missing one (bucket names are global).
func TestTransferForeignTenantBucket(t *testing.T) {
	t.Parallel()
	create := func(bucket string) error {
		f := newTrFixture(t, 0)
		spec := trV1Spec()
		spec.Destination.GetNebius().BucketName = bucket
		_, err := f.svc.CreateV1(t.Context(), domain.CreateTransferV1Cmd{
			Metadata: &commonpb.ResourceMetadata{ParentId: projectID, Name: "t"}, Spec: spec,
		})
		return err
	}
	got := violationsOf(t, create("tenant-foreign-bucket"))
	want := violationsOf(t, create("nope"))
	if len(got) != 1 || strings.ReplaceAll(got[0], "tenant-foreign-bucket", "X") != strings.ReplaceAll(want[0], "nope", "X") {
		t.Errorf("foreign bucket = %v, want the missing-bucket answer %v", got, want)
	}
}
