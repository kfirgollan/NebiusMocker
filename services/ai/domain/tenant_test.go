package domain_test

import (
	"errors"
	"testing"

	aipb "github.com/nebius/gosdk/proto/nebius/ai/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
)

// TestCreateForeignTenantRefs: a reference to another tenant's resource is
// answered exactly like a missing one, creates nothing and reads no payload.
func TestCreateForeignTenantRefs(t *testing.T) {
	t.Parallel()
	const (
		subnet = "vpcsubnet-foreign"
		policy = "pricingpolicy-foreign"
		secret = "mbsec-foreign"
		ver    = "mbsecver-foreign"
	)
	policySpec := baseSpec()
	policySpec.PricingModel = &aipb.PricingModelSpec{Model: &aipb.PricingModelSpec_SpotPricingPolicy{SpotPricingPolicy: &aipb.SpotPricingPolicySpec{Id: policy}}}
	subnetSpec := baseSpec()
	subnetSpec.SubnetId = subnet
	envSpec := baseSpec()
	envSpec.EnvironmentVariables = []*aipb.EndpointSpec_EnvironmentVariable{{Name: "X", MysteryboxSecret: &aipb.EndpointSpec_MysteryBoxSecretRef{SecretId: secret}}}
	regSpec := baseSpec()
	regSpec.RegistryCredentials = &aipb.EndpointSpec_RegistryCredentials{MysteryboxSecretVersion: ver}

	tests := []struct {
		name   string
		spec   *aipb.EndpointSpec
		wantID string
	}{
		{"subnet", subnetSpec, subnet},
		{"spot pricing policy", policySpec, policy},
		{"auth token secret", secretSpec(secret), secret},
		{"env var secret", envSpec, secret},
		{"registry credentials version", regSpec, ver},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			payloads := &fakePayloads{secrets: []peer.SecretPayload{payloadWithToken}}
			ids := []string{subnet, policy, secret, ver}
			h := newService(t, opts{
				kinds:   []string{"vpcsubnet", "pricingpolicy", "mbsec", "mbsecver"},
				ids:     ids,
				foreign: ids,
				secrets: payloads,
			})
			_, err := h.svc.Create(t.Context(), createCmd("ep", tt.spec))
			if got := errs.KindOf(err); got != errs.KindNotFound {
				t.Fatalf("Create kind = %v, want NotFound (err: %v)", got, err)
			}
			if e, ok := errors.AsType[*errs.Error](err); !ok || e.ResourceID != tt.wantID {
				t.Errorf("ResourceID = %v, want %q (err: %v)", e, tt.wantID, err)
			}
			if n := h.repo.count(); n != 0 {
				t.Errorf("endpoints stored = %d, want 0", n)
			}
			if n := payloads.readCount(); n != 0 {
				t.Errorf("payload reads = %d, want 0", n)
			}
			if calls := h.perms.recorded(); len(calls) != 0 {
				t.Errorf("permission checks on a foreign secret = %v, want none", calls)
			}
		})
	}
}
