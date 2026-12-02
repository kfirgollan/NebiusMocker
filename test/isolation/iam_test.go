//go:build e2e

package isolation

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"slices"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	iampb "github.com/nebius/gosdk/proto/nebius/iam/v1"
	iamv2pb "github.com/nebius/gosdk/proto/nebius/iam/v2"
	iamsvc "github.com/nebius/gosdk/services/nebius/iam/v1"
	iamv2svc "github.com/nebius/gosdk/services/nebius/iam/v2"
)

func md(parent, name string) *commonpb.ResourceMetadata {
	return &commonpb.ResourceMetadata{ParentId: parent, Name: name}
}

func mdID(parent, id, name string) *commonpb.ResourceMetadata {
	return &commonpb.ResourceMetadata{ParentId: parent, Id: id, Name: name}
}

// newServiceAccount creates a service account and returns its ID.
func newServiceAccount(ctx context.Context, sdk *gosdk.SDK, parent, name string) (string, error) {
	op, err := iamsvc.NewServiceAccountService(sdk).Create(ctx, &iampb.CreateServiceAccountRequest{
		Metadata: md(parent, name), Spec: &iampb.ServiceAccountSpec{},
	})
	if err != nil {
		return "", err
	}
	if op, err = op.Wait(ctx); err != nil {
		return "", err
	}
	return op.ResourceID(), nil
}

func accountOf(saID string) *iampb.Account {
	return &iampb.Account{Type: &iampb.Account_ServiceAccount_{ServiceAccount: &iampb.Account_ServiceAccount{Id: saID}}}
}

func rsaPublicPEM() (string, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), nil
}

var serviceAccountKind = kind{
	name: "serviceaccount",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return iamsvc.NewServiceAccountService(sdk).Create(ctx, &iampb.CreateServiceAccountRequest{
			Metadata: md(parent, name), Spec: &iampb.ServiceAccountSpec{},
		})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := iamsvc.NewServiceAccountService(sdk).Get(ctx, &iampb.GetServiceAccountRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := iamsvc.NewServiceAccountService(sdk).GetByName(ctx, &iampb.GetServiceAccountByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := iamsvc.NewServiceAccountService(sdk).List(ctx, &iampb.ListServiceAccountRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(iamsvc.NewServiceAccountService(as.SDK).Update(ctx, &iampb.UpdateServiceAccountRequest{
			Metadata: mdID(parent, id, name), Spec: &iampb.ServiceAccountSpec{Description: "hijack"},
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(iamsvc.NewServiceAccountService(sdk).Delete(ctx, &iampb.DeleteServiceAccountRequest{Id: id}))
	},
}

var groupKind = kind{
	name:         "group",
	tenantScoped: true,
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return iamsvc.NewGroupService(sdk).Create(ctx, &iampb.CreateGroupRequest{Metadata: md(parent, name), Spec: &iampb.GroupSpec{}})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := iamsvc.NewGroupService(sdk).Get(ctx, &iampb.GetGroupRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := iamsvc.NewGroupService(sdk).GetByName(ctx, &iampb.GetGroupByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := iamsvc.NewGroupService(sdk).List(ctx, &iampb.ListGroupsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(iamsvc.NewGroupService(as.SDK).Update(ctx, &iampb.UpdateGroupRequest{
			Metadata: mdID(parent, id, name), Spec: &iampb.GroupSpec{},
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(iamsvc.NewGroupService(sdk).Delete(ctx, &iampb.DeleteGroupRequest{Id: id}))
	},
}

var accessKeyKind = kind{
	name: "accesskey",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		sa, err := newServiceAccount(ctx, sdk, parent, name+"-sa")
		if err != nil {
			return nil, err
		}
		return iamv2svc.NewAccessKeyService(sdk).Create(ctx, &iamv2pb.CreateAccessKeyRequest{
			Metadata: md(parent, name),
			Spec: &iamv2pb.AccessKeySpec{
				Account: accountOf(sa), SecretDeliveryMode: iamv2pb.SecretDeliveryMode_INLINE,
			},
		})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := iamv2svc.NewAccessKeyService(sdk).Get(ctx, &iamv2pb.GetAccessKeyRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := iamv2svc.NewAccessKeyService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := iamv2svc.NewAccessKeyService(sdk).List(ctx, &iamv2pb.ListAccessKeysRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(iamv2svc.NewAccessKeyService(sdk).Delete(ctx, &iamv2pb.DeleteAccessKeyRequest{Id: id}))
	},
}

var authPublicKeyKind = kind{
	name: "authpublickey",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		sa, err := newServiceAccount(ctx, sdk, parent, name+"-sa")
		if err != nil {
			return nil, err
		}
		data, err := rsaPublicPEM()
		if err != nil {
			return nil, err
		}
		return iamsvc.NewAuthPublicKeyService(sdk).Create(ctx, &iampb.CreateAuthPublicKeyRequest{
			Metadata: md(parent, name), Spec: &iampb.AuthPublicKeySpec{Account: accountOf(sa), Data: data},
		})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := iamsvc.NewAuthPublicKeyService(sdk).Get(ctx, &iampb.GetAuthPublicKeyRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := iamsvc.NewAuthPublicKeyService(sdk).GetByName(ctx, &commonpb.GetByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := iamsvc.NewAuthPublicKeyService(sdk).List(ctx, &iampb.ListAuthPublicKeyRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		sa, err := newServiceAccount(ctx, as.SDK, as.ProjectID, "upd-"+name)
		if err != nil {
			return err
		}
		data, err := rsaPublicPEM()
		if err != nil {
			return err
		}
		return started(iamsvc.NewAuthPublicKeyService(as.SDK).Update(ctx, &iampb.UpdateAuthPublicKeyRequest{
			Metadata: mdID(parent, id, name), Spec: &iampb.AuthPublicKeySpec{Account: accountOf(sa), Data: data},
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(iamsvc.NewAuthPublicKeyService(sdk).Delete(ctx, &iampb.DeleteAuthPublicKeyRequest{Id: id}))
	},
}

func TestIAMResources(t *testing.T) {
	t.Parallel()
	runKinds(t, serviceAccountKind, groupKind, accessKeyKind, authPublicKeyKind)
}

// TestTenantsAndProjects checks the containers themselves: a tenant sees only
// its own tenant and projects, and cannot read or list its neighbour's.
func TestTenantsAndProjects(t *testing.T) {
	t.Parallel()
	inst := startMocker(t)
	a, b := twoSandboxes(t, inst)
	ctx := t.Context()

	tenants := iamsvc.NewTenantService(a.SDK)
	list, err := tenants.List(ctx, &iampb.ListTenantsRequest{})
	if err != nil {
		t.Fatalf("A TenantService.List = %v", err)
	}
	var seen []string
	for _, c := range list.GetItems() {
		seen = append(seen, c.GetMetadata().GetId())
	}
	if !slices.Contains(seen, a.TenantID) || slices.Contains(seen, b.TenantID) {
		t.Errorf("A TenantService.List = %v, want A's tenant %s and not B's %s", seen, a.TenantID, b.TenantID)
	}
	_, err = tenants.Get(ctx, &iampb.GetTenantRequest{Id: b.TenantID})
	wantCode(t, "A TenantService.Get(B's tenant)", err, codes.NotFound)

	projects := iamsvc.NewProjectService(a.SDK)
	// Project listings are filtered by visibility: A sees none of B's.
	plist, err := projects.List(ctx, &iampb.ListProjectsRequest{ParentId: b.TenantID})
	if err != nil {
		t.Fatalf("A ProjectService.List(B's tenant): %v", err)
	}
	if ids := idsOf(plist.GetItems()); len(ids) != 0 {
		t.Errorf("A ProjectService.List(B's tenant) = %v, want none of B's projects", ids)
	}
	_, err = projects.Get(ctx, &iampb.GetProjectRequest{Id: b.ProjectID})
	wantCode(t, "A ProjectService.Get(B's project)", err, codes.NotFound)
	_, err = projects.GetByName(ctx, &iampb.GetProjectByNameRequest{ParentId: b.TenantID, Name: "default"})
	wantCode(t, "A ProjectService.GetByName(B's tenant)", err, codes.NotFound)
	_, err = projects.Create(ctx, &iampb.CreateProjectRequest{Metadata: md(b.TenantID, "intruder")})
	wantCode(t, "A ProjectService.Create(in B's tenant)", err, codes.PermissionDenied)

	own, err := projects.List(ctx, &iampb.ListProjectsRequest{ParentId: a.TenantID})
	if err != nil {
		t.Fatalf("A ProjectService.List(A's tenant) = %v", err)
	}
	if ids := idsOf(own.GetItems()); !slices.Contains(ids, a.ProjectID) || slices.Contains(ids, b.ProjectID) {
		t.Errorf("A ProjectService.List(A's tenant) = %v, want %s and not %s", ids, a.ProjectID, b.ProjectID)
	}

	// B still has its project and tenant.
	if _, err := iamsvc.NewProjectService(b.SDK).Get(ctx, &iampb.GetProjectRequest{Id: b.ProjectID}); err != nil {
		t.Errorf("B ProjectService.Get(own project) = %v", err)
	}
}
