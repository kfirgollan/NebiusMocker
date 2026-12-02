//go:build e2e

package isolation

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/nebius/gosdk"
	"github.com/nebius/gosdk/operations"
	mysteryboxpb "github.com/nebius/gosdk/proto/nebius/mysterybox/v1"
	mysteryboxsvc "github.com/nebius/gosdk/services/nebius/mysterybox/v1"
)

const secretValue = "s3cr3t-of-b"

func secretSpec() *mysteryboxpb.SecretSpec {
	return &mysteryboxpb.SecretSpec{
		Description: "isolation",
		SecretVersion: &mysteryboxpb.SecretVersionSpec{Payload: []*mysteryboxpb.Payload{
			{Key: "password", Payload: &mysteryboxpb.Payload_StringValue{StringValue: secretValue}},
		}},
	}
}

var secretKind = kind{
	name: "mysterybox-secret",
	create: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) (operations.Operation, error) {
		return mysteryboxsvc.NewSecretService(sdk).Create(ctx, &mysteryboxpb.CreateSecretRequest{Metadata: md(parent, name), Spec: secretSpec()})
	},
	get: func(ctx context.Context, sdk *gosdk.SDK, id string) (int64, error) {
		r, err := mysteryboxsvc.NewSecretService(sdk).Get(ctx, &mysteryboxpb.GetSecretRequest{Id: id})
		return r.GetMetadata().GetResourceVersion(), err
	},
	getByName: func(ctx context.Context, sdk *gosdk.SDK, parent, name string) error {
		_, err := mysteryboxsvc.NewSecretService(sdk).GetByName(ctx, &mysteryboxpb.GetSecretByNameRequest{ParentId: parent, Name: name})
		return err
	},
	list: func(ctx context.Context, sdk *gosdk.SDK, parent string) ([]string, error) {
		r, err := mysteryboxsvc.NewSecretService(sdk).List(ctx, &mysteryboxpb.ListSecretsRequest{ParentId: parent})
		return idsOf(r.GetItems()), err
	},
	update: func(ctx context.Context, as sandbox, parent, id, name string) error {
		return started(mysteryboxsvc.NewSecretService(as.SDK).Update(ctx, &mysteryboxpb.UpdateSecretRequest{
			Metadata: mdID(parent, id, name), Spec: &mysteryboxpb.SecretSpec{Description: "hijack"},
		}))
	},
	del: func(ctx context.Context, sdk *gosdk.SDK, id string) error {
		return started(mysteryboxsvc.NewSecretService(sdk).Delete(ctx, &mysteryboxpb.DeleteSecretRequest{Id: id}))
	},
}

func TestMysteryBoxResources(t *testing.T) {
	t.Parallel()
	runKinds(t, secretKind)
}

// TestMysteryBoxPayload checks that the secret's value, not just its metadata,
// stays with its owner. Reading a payload is the verb "read" (not "get"), so
// the interceptor answers PermissionDenied, not NotFound.
func TestMysteryBoxPayload(t *testing.T) {
	t.Parallel()
	inst := startMocker(t)
	a, b := twoSandboxes(t, inst)
	ctx := t.Context()

	id := secretKind.createAndWait(t, b, b.ProjectID, "payload").resourceID
	payloads := func(s sandbox) mysteryboxsvc.PayloadService { return mysteryboxsvc.NewPayloadService(s.SDK) }

	got, err := payloads(b).GetByKey(ctx, &mysteryboxpb.GetPayloadByKeyRequest{SecretId: id, Key: "password"})
	if err != nil || got.GetData().GetStringValue() != secretValue {
		t.Fatalf("B GetByKey(own secret) = %v, %v, want %q", got, err, secretValue)
	}
	got, err = payloads(a).GetByKey(ctx, &mysteryboxpb.GetPayloadByKeyRequest{SecretId: id, Key: "password"})
	wantCode(t, "A GetByKey(B's secret)", err, codes.PermissionDenied)
	if got.GetData().GetStringValue() != "" {
		t.Errorf("A GetByKey(B's secret) leaked the value %q", got.GetData().GetStringValue())
	}
	all, err := payloads(a).Get(ctx, &mysteryboxpb.GetPayloadRequest{SecretId: id})
	wantCode(t, "A Get payload(B's secret)", err, codes.PermissionDenied)
	if len(all.GetData()) != 0 {
		t.Errorf("A Get payload(B's secret) leaked %d entries", len(all.GetData()))
	}
}
