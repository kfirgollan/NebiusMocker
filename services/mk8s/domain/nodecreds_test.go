package domain_test

import (
	"strings"
	"testing"

	"github.com/kfirgollan/NebiusMocker/services/mk8s/domain"
)

func TestNodeCredentials(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.createCluster(t, "k", "")
	const sa = "serviceaccount-e00puller"
	spec := fixedSpec(2)
	spec.Template.ServiceAccountId = sa
	withSA := done(t)(e.createGroup(t.Context(), c.GetMetadata().GetId(), "with-sa", spec))
	noSA := done(t)(e.createGroup(t.Context(), c.GetMetadata().GetId(), "no-sa", fixedSpec(1)))

	nodes := e.backend.group(withSA).Nodes
	if len(nodes) != 2 {
		t.Fatalf("backend nodes = %d, want 2", len(nodes))
	}
	creds := map[string]bool{}
	for _, n := range nodes {
		cred := n.RegistryCredential
		if !strings.HasPrefix(cred, domain.NodeCredentialPrefix+withSA+"."+n.InstanceID+".") {
			t.Fatalf("credential of %s = %q, want nmock-node.<group>.<instance>.<mac>", n.Name, cred)
		}
		creds[cred] = true
		if got, ok := e.svc.Principal(t.Context(), cred); !ok || got != sa {
			t.Errorf("Principal(%s) = %q, %v; want %s", n.Name, got, ok, sa)
		}
	}
	if len(creds) != 2 {
		t.Errorf("nodes share credentials: %v", creds)
	}

	valid := nodes[0].RegistryCredential
	other := e.backend.group(noSA).Nodes[0]
	tests := map[string]string{
		"empty":            "",
		"IAM token":        "nmock-dev-admin",
		"truncated":        valid[:len(valid)-2],
		"tampered mac":     valid[:len(valid)-1] + "A",
		"other instance":   strings.Replace(valid, nodes[0].InstanceID, nodes[1].InstanceID, 1),
		"extra segment":    valid + ".x",
		"group without SA": other.RegistryCredential,
	}
	for name, cred := range tests {
		if got, ok := e.svc.Principal(t.Context(), cred); ok {
			t.Errorf("%s: Principal = %q, ok; want not ok", name, got)
		}
	}

	done(t)(e.svc.DeleteNodeGroup(t.Context(), withSA, nil))
	if got, ok := e.svc.Principal(t.Context(), valid); ok {
		t.Errorf("Principal after the group was deleted = %q, ok; want not ok", got)
	}
}
