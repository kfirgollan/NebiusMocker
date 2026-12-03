package k3s

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.yaml.in/yaml/v3"

	"github.com/kfirgollan/NebiusMocker/pkg/dockerhost"
)

const userRegistries = `mirrors:
  docker.io:
    endpoint: ["http://host.docker.internal:5000"]
configs:
  host.docker.internal:5000:
    auth: {username: me, password: secret}
`

func writeRegistries(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "registries.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func hasFile(spec dockerhost.ContainerSpec, path string) bool {
	return slices.ContainsFunc(spec.Files, func(f dockerhost.File) bool { return f.Path == path })
}

func parseRegistries(t *testing.T, s string) registriesYAML {
	t.Helper()
	var out registriesYAML
	if err := yaml.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("registries.yaml does not parse: %v\n%s", err, s)
	}
	return out
}

func TestNoRegistriesFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	h.ensureCluster(t, testCluster)
	h.ensureNodes(t, testGroupSpec(testCluster, "n1"))
	for _, name := range []string{h.b.serverName(testCluster), h.b.agentName(testCluster, "n1")} {
		if spec := h.docker.spec(name); hasFile(spec, registriesPath) {
			t.Errorf("%s has %s without any registry configuration", name, registriesPath)
		}
	}
}

func TestUserRegistries(t *testing.T) {
	t.Parallel()
	path := writeRegistries(t, userRegistries)
	h := newHarness(t, func(o *Options) { o.Config.Registries = path })
	h.ensureCluster(t, testCluster)
	h.ensureNodes(t, testGroupSpec(testCluster, "n1"))
	want := parseRegistries(t, userRegistries)
	for _, name := range []string{h.b.serverName(testCluster), h.b.agentName(testCluster, "n1")} {
		got := parseRegistries(t, fileContent(t, h.docker.spec(name), registriesPath))
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s registries.yaml mismatch (-want +got):\n%s", name, diff)
		}
	}
}

func TestRegistriesInvalid(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"not yaml":      "mirrors: [",
		"unknown key":   "mirror:\n  docker.io: {endpoint: [x]}\n",
		"unknown field": "configs:\n  r:\n    auth: {user: me}\n",
		"wrong type":    "mirrors: [a, b]\n",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := testOptions(newRecDocker())
			o.Config.Registries = writeRegistries(t, content)
			if _, err := New(t.Context(), o); err == nil || !strings.Contains(err.Error(), settingRegistries) {
				t.Fatalf("New() error = %v, want one naming %s", err, settingRegistries)
			}
		})
	}
	o := testOptions(newRecDocker())
	o.Config.Registries = filepath.Join(t.TempDir(), "missing.yaml")
	if _, err := New(t.Context(), o); err == nil || !strings.Contains(err.Error(), settingRegistries) {
		t.Fatalf("New() with a missing file: error = %v, want one naming %s", err, settingRegistries)
	}
}

func TestNodesPullFromRegistryFront(t *testing.T) {
	t.Parallel()
	path := writeRegistries(t, userRegistries)
	h := newHarness(t, func(o *Options) {
		o.Config.Registries = path
		o.EdgeTLS = true
		o.Registry = RegistryFront{FQDN: "cr.eu-north1.nebius.cloud", Port: "4590"}
	})
	h.ensureCluster(t, testCluster)
	g := testGroupSpec(testCluster, "n1", "n2")
	g.Nodes[0].RegistryCredential = "nmock-node.g.n1.mac1"
	g.Nodes[1].RegistryCredential = "nmock-node.g.n2.mac2"
	h.ensureNodes(t, g)

	for i, n := range []string{"n1", "n2"} {
		got := parseRegistries(t, fileContent(t, h.docker.spec(h.b.agentName(testCluster, n)), registriesPath))
		want := parseRegistries(t, userRegistries)
		want.Mirrors["cr.eu-north1.nebius.cloud"] = registryMirror{Endpoint: []string{"https://host.docker.internal:4590"}}
		want.Configs["host.docker.internal:4590"] = registryConfig{
			Auth: &registryAuth{Username: "iam", Password: g.Nodes[i].RegistryCredential},
			TLS:  &registryTLS{InsecureSkipVerify: true},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s registries.yaml mismatch (-want +got):\n%s", n, diff)
		}
	}
	// The server gets only the user's file: it carries no node credential.
	if got := fileContent(t, h.docker.spec(h.b.serverName(testCluster)), registriesPath); strings.Contains(got, "nmock-node") {
		t.Errorf("server registries.yaml holds a node credential:\n%s", got)
	}

	// A new credential (a new mocker process) recreates the agent.
	before := h.agents(t)["n1"].ID
	g.Nodes[0].RegistryCredential = "nmock-node.g.n1.other"
	h.ensureNodes(t, g)
	if h.agents(t)["n1"].ID == before {
		t.Error("a changed node credential kept the agent")
	}
	if !strings.Contains(fileContent(t, h.docker.spec(h.b.agentName(testCluster, "n1")), registriesPath), "nmock-node.g.n1.other") {
		t.Error("the recreated agent does not have the new credential")
	}
}

func TestRegistryFrontURL(t *testing.T) {
	t.Parallel()
	front := RegistryFront{FQDN: "127.0.0.1:4590", Port: "4590"}
	tests := []struct {
		name     string
		front    RegistryFront
		tls      bool
		explicit string
		user     string
		want     string
		wantErr  string
	}{
		{name: "plain", front: front, want: "http://host.docker.internal:4590"},
		{name: "tls", front: front, tls: true, want: "https://host.docker.internal:4590"},
		{name: "explicit", front: front, explicit: "http://10.0.0.5:14590", want: "http://10.0.0.5:14590"},
		{name: "ephemeral port", front: RegistryFront{FQDN: "cr.test", Port: "0"}, wantErr: settingRegistryURL},
		{name: "explicit without front", explicit: "http://10.0.0.5:14590", wantErr: settingRegistryURL},
		{name: "user mirrors the front host", front: front, user: "mirrors:\n  \"127.0.0.1:4590\": {endpoint: [\"http://x:1\"]}\n", wantErr: settingRegistries},
		{name: "user configures the front", front: front, user: "configs:\n  \"host.docker.internal:4590\": {tls: {insecure_skip_verify: true}}\n", wantErr: settingRegistries},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			o := testOptions(newRecDocker())
			o.Registry, o.EdgeTLS, o.Config.RegistryURL = tt.front, tt.tls, tt.explicit
			if tt.user != "" {
				o.Config.Registries = writeRegistries(t, tt.user)
			}
			b, err := New(t.Context(), o)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("New() error = %v, want one naming %s", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if b.registries.frontURL != tt.want {
				t.Errorf("front URL = %q, want %q", b.registries.frontURL, tt.want)
			}
			out, err := b.registries.forNode("nmock-node.x")
			if err != nil {
				t.Fatal(err)
			}
			got := parseRegistries(t, string(out))
			if cfg := got.Configs[strings.TrimPrefix(strings.TrimPrefix(tt.want, "https://"), "http://")]; (cfg.TLS != nil) != tt.tls {
				t.Errorf("tls section = %+v, want one only for an https front", cfg.TLS)
			}
		})
	}
}
