//go:build e2e

package isolation

import (
	"context"
	"testing"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	kmspb "github.com/nebius/gosdk/proto/nebius/kms/v1"
	kmssvc "github.com/nebius/gosdk/services/nebius/kms/v1"
)

func symmetricSpec() *kmspb.SymmetricKeySpec {
	return &kmspb.SymmetricKeySpec{Algorithm: kmspb.SymmetricAlgorithm_AES_256, Description: "isolation"}
}

var symmetricKeyKind = kind{
	name: "kms-symmetrickey",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return kmssvc.NewSymmetricKeyService(sdk).Create(ctx, &kmspb.CreateSymmetricKeyRequest{Metadata: md(parent, name), Spec: symmetricSpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := kmssvc.NewSymmetricKeyService(sdk).Get(ctx, &kmspb.GetSymmetricKeyRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := kmssvc.NewSymmetricKeyService(sdk).GetByName(ctx, &kmspb.GetSymmetricKeyByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := kmssvc.NewSymmetricKeyService(sdk).List(ctx, &kmspb.ListSymmetricKeysRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(kmssvc.NewSymmetricKeyService(as.SDK).Update(ctx, &kmspb.UpdateSymmetricKeyRequest{
			Metadata: mdID(parent, id, name), Spec: symmetricSpec(),
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(kmssvc.NewSymmetricKeyService(sdk).Delete(ctx, &kmspb.DeleteSymmetricKeyRequest{Id: id}))
	},
}

func TestKMSResources(t *testing.T) {
	t.Parallel()
	runKinds(t, symmetricKeyKind)
}
