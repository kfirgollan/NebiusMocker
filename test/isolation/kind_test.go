//go:build e2e

package isolation

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	"github.com/nebius/gosdk/operations/alphaops"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	commonv1alpha1pb "github.com/nebius/gosdk/proto/nebius/common/v1alpha1"
)

// meta is any Nebius resource: they all carry ResourceMetadata.
type meta interface {
	GetMetadata() *commonpb.ResourceMetadata
}

// idsOf returns the IDs of resources.
func idsOf[T meta](items []T) []string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.GetMetadata().GetId())
	}
	return ids
}

// started reduces "start an operation" to its start error.
func started(_ operations.Operation, err error) error { return err }

// alphaOp is the v1alpha1 operation the MSP services return.
type alphaOp = alphaops.Operation //nolint:staticcheck // SA1019: deprecated upstream, still returned by v1alpha1 services

// startedAlpha is started for v1alpha1 operations.
func startedAlpha(_ *alphaOp, err error) error { return err }

// kind describes one resource kind through its official SDK client. Optional
// funcs left nil skip that check (e.g. immutable kinds have no update).
type kind struct {
	name string
	// tenantScoped kinds live under the tenant instead of the project.
	tenantScoped bool
	// uniqueNames kinds have globally unique names (like S3 buckets), so the
	// second create of one name must fail and each sandbox gets its own.
	uniqueNames bool

	// parentSetup creates the sandbox's parent of this kind (e.g. a DNS zone
	// for records) and returns its ID. Nil means the tenant or project.
	parentSetup func(ctx context.Context, s sandbox) (string, error)

	create func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error)
	// createAlpha replaces create for services that return v1alpha1 operations.
	createAlpha func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (*alphaOp, error)
	get         func(ctx context.Context, sdk *gosdk.SDK, id string) (version int64, err error)
	getByName   func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error
	list        func(ctx context.Context, sdk *gosdk.SDK, parent string) (ids []string, err error)
	// update is called as sandbox `as` on another sandbox's resource, so it can
	// build a valid request from `as`'s own project; it returns the start error.
	update func(ctx context.Context, as sandbox, parent, id, name string) error
	del    func(ctx context.Context, sdk *gosdk.SDK, id string) error
}

// parentOf returns the sandbox's parent ID for this kind.
func (k kind) parentOf(t *testing.T, s sandbox) string {
	t.Helper()
	switch {
	case k.parentSetup != nil:
		p, err := k.parentSetup(t.Context(), s)
		if err != nil {
			t.Fatalf("%s: set up parent: %v", k.name, err)
		}
		return p
	case k.tenantScoped:
		return s.TenantID
	}
	return s.ProjectID
}

// created identifies a finished create: its operation and the new resource.
type created struct {
	opID, resourceID string
}

// create starts a create and waits for its operation.
func (k kind) doCreate(ctx context.Context, sdk *gosdk.SDK, parent, name string) (created, error) {
	if k.createAlpha != nil {
		op, err := k.createAlpha(ctx, sdk, parent, name)
		if err != nil {
			return created{}, err
		}
		if _, err := op.Wait(ctx); err != nil {
			return created{}, err
		}
		return created{op.ID(), op.ResourceID()}, nil
	}
	op, err := k.create(ctx, sdk, parent, name)
	if err != nil {
		return created{}, err
	}
	if _, err := op.Wait(ctx); err != nil {
		return created{}, err
	}
	return created{op.ID(), op.ResourceID()}, nil
}

// createAndWait creates a resource and returns it.
func (k kind) createAndWait(t *testing.T, s sandbox, parent, name string) created {
	t.Helper()
	c, err := k.doCreate(t.Context(), s.SDK, parent, name)
	if err != nil {
		t.Fatalf("%s: Create(%q) = %v", k.name, name, err)
	}
	return c
}

// getOperation looks an operation up as sandbox s, through the v1alpha1
// OperationService for kinds that use it.
func (k kind) getOperation(ctx context.Context, s sandbox, id string) error {
	if k.createAlpha != nil {
		_, err := s.OpsAlpha.Get(ctx, &commonv1alpha1pb.GetOperationRequest{Id: id}) //nolint:staticcheck // SA1019: see import
		return err
	}
	_, err := s.Ops.Get(ctx, &commonpb.GetOperationRequest{Id: id})
	return err
}

func wantCode(t *testing.T, what string, err error, want ...codes.Code) {
	t.Helper()
	if got := status.Code(err); !slices.Contains(want, got) {
		t.Errorf("%s = %v (%v), want one of %v", what, got, err, want)
	}
}

// checkIsolation runs the four isolation checks for one kind between two
// sandboxes. Read denials return NotFound (existence is not leaked), every
// other denial PermissionDenied, as pkg/interceptors/authorize.go does.
func checkIsolation(t *testing.T, k kind, a, b sandbox) {
	t.Helper()
	ctx := t.Context()

	// 1. The same name is free in each tenant (unless names are global).
	nameA, nameB := "isosame", "isosame"
	if k.uniqueNames {
		nameA, nameB = "iso-a-"+suffixOf(a), "iso-b-"+suffixOf(b)
	}
	parentA, parentB := k.parentOf(t, a), k.parentOf(t, b)
	resA, resB := k.createAndWait(t, a, parentA, nameA), k.createAndWait(t, b, parentB, nameB)
	idA, idB := resA.resourceID, resB.resourceID
	if idA == "" || idB == "" || idA == idB {
		t.Fatalf("%s: resource IDs a=%q b=%q, want two distinct non-empty IDs", k.name, idA, idB)
	}
	if k.uniqueNames {
		_, err := k.doCreate(ctx, b.SDK, parentB, nameA)
		wantCode(t, k.name+": B creating A's globally unique name", err, codes.AlreadyExists)
	}

	versionB, err := k.get(ctx, b.SDK, idB)
	if err != nil {
		t.Fatalf("%s: B's Get of its own resource = %v", k.name, err)
	}

	// 2. A cannot reach B's resource.
	_, err = k.get(ctx, a.SDK, idB)
	wantCode(t, k.name+": A Get(B's resource)", err, codes.NotFound)
	if k.getByName != nil {
		wantCode(t, k.name+": A GetByName(B's project)", k.getByName(ctx, a.SDK, parentB, nameB), codes.NotFound)
	}
	if k.list != nil {
		_, err := k.list(ctx, a.SDK, parentB)
		wantCode(t, k.name+": A List(B's project)", err, codes.PermissionDenied)
	}
	if k.update != nil {
		wantCode(t, k.name+": A Update(B's resource)", k.update(ctx, a, parentB, idB, nameB), codes.PermissionDenied, codes.NotFound)
	}
	if k.del != nil {
		wantCode(t, k.name+": A Delete(B's resource)", k.del(ctx, a.SDK, idB), codes.PermissionDenied)
	}
	// B's resource is untouched.
	gotVersion, err := k.get(ctx, b.SDK, idB)
	if err != nil {
		t.Fatalf("%s: B's resource after A's attempts: Get = %v", k.name, err)
	}
	if gotVersion != versionB {
		t.Errorf("%s: B's resource_version = %d after A's attempts, want unchanged %d", k.name, gotVersion, versionB)
	}

	// 3. A's own list holds A's resource and never B's.
	if k.list != nil {
		ids, err := k.list(ctx, a.SDK, parentA)
		if err != nil {
			t.Fatalf("%s: A List(A's project) = %v", k.name, err)
		}
		if !slices.Contains(ids, idA) || slices.Contains(ids, idB) {
			t.Errorf("%s: A List(A's project) = %v, want it to hold %s and not %s", k.name, ids, idA, idB)
		}
	}

	// 4. B's creating operation is invisible to A.
	wantCode(t, k.name+": A GetOperation(B's operation)", k.getOperation(ctx, a, resB.opID), codes.NotFound, codes.PermissionDenied)
	if err := k.getOperation(ctx, b, resB.opID); err != nil {
		t.Errorf("%s: B GetOperation(own operation) = %v", k.name, err)
	}
}

// suffixOf makes a short per-sandbox name part from its tenant ID.
func suffixOf(s sandbox) string {
	id := s.TenantID
	if len(id) > 12 {
		id = id[len(id)-12:]
	}
	return id
}

// runKinds runs checkIsolation for each kind as a parallel subtest on one
// mocker with two fresh sandboxes per kind.
func runKinds(t *testing.T, kinds ...kind) {
	t.Helper()
	inst := startMocker(t)
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			a, b := twoSandboxes(t, inst)
			checkIsolation(t, k, a, b)
		})
	}
}
