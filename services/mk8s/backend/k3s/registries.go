package k3s

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"

	"go.yaml.in/yaml/v3"
)

// registriesPath is where k3s reads its registry mirrors and credentials
// (https://docs.k3s.io/installation/private-registry), in the server and in
// every agent.
const registriesPath = "/etc/rancher/k3s/registries.yaml"

// Settings the registry configuration comes from, named in errors.
const (
	settingRegistries  = "NEBIUS_MOCKER_MK8S_K3S_REGISTRIES"
	settingRegistryURL = "NEBIUS_MOCKER_MK8S_K3S_REGISTRY_URL"
)

// nodeRegistryUsername is the user name nodes present with their node
// credential, the one Nebius documents for docker login (iam).
const nodeRegistryUsername = "iam"

// RegistryFront locates the mocker's Container Registry front (the docker
// endpoint of NEBIUS_MOCKER_REGISTRY_BACKEND=harbor). The zero value means
// none runs, and nodes get no Container Registry mirror.
type RegistryFront struct {
	// FQDN is status.registry_fqdn, the host of image names
	// (cr.<region>.nebius.cloud, or 127.0.0.1:<port> by default).
	FQDN string
	// Port is the front's listen port; with EdgeTLS it derives the default
	// NEBIUS_MOCKER_MK8S_K3S_REGISTRY_URL.
	Port string
}

// registriesYAML is the k3s registries.yaml. Decoding is strict, so a field
// k3s would read differently (a typo) is an error instead of being dropped.
type registriesYAML struct {
	Mirrors map[string]registryMirror `yaml:"mirrors,omitempty"`
	Configs map[string]registryConfig `yaml:"configs,omitempty"`
}

type registryMirror struct {
	Endpoint []string          `yaml:"endpoint,omitempty"`
	Rewrite  map[string]string `yaml:"rewrite,omitempty"`
}

type registryConfig struct {
	Auth *registryAuth `yaml:"auth,omitempty"`
	TLS  *registryTLS  `yaml:"tls,omitempty"`
}

type registryAuth struct {
	Username      string `yaml:"username,omitempty"`
	Password      string `yaml:"password,omitempty"`
	Auth          string `yaml:"auth,omitempty"`
	IdentityToken string `yaml:"identity_token,omitempty"`
}

type registryTLS struct {
	CAFile             string `yaml:"ca_file,omitempty"`
	CertFile           string `yaml:"cert_file,omitempty"`
	KeyFile            string `yaml:"key_file,omitempty"`
	InsecureSkipVerify bool   `yaml:"insecure_skip_verify,omitempty"`
}

// registries renders the registries.yaml of the server and of each node:
// the user's file (NEBIUS_MOCKER_MK8S_K3S_REGISTRIES) plus, on nodes, the
// mocker's Container Registry front with the node's credential.
type registries struct {
	user registriesYAML
	// frontFQDN is the image host nodes pull through frontURL ("": no front).
	frontFQDN string
	frontURL  string
	// frontHost is frontURL's host:port, the configs key of its credentials.
	frontHost string
}

// loadRegistries reads and checks the user's registries.yaml and resolves
// the registry front URL.
func loadRegistries(o Options) (*registries, error) {
	r := &registries{}
	if path := o.Config.Registries; path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("mk8s k3s backend: %s: %w", settingRegistries, err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if err := dec.Decode(&r.user); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("mk8s k3s backend: %s: %s is not a valid k3s registries.yaml: %w", settingRegistries, path, err)
		}
	}
	if o.Registry.FQDN == "" {
		if o.Config.RegistryURL != "" {
			return nil, fmt.Errorf("mk8s k3s backend: %s is set, but no Container Registry front runs "+
				"(it needs NEBIUS_MOCKER_REGISTRY_BACKEND=harbor and the registry service)", settingRegistryURL)
		}
		return r, nil
	}
	front := o.Config.RegistryURL
	if front == "" {
		if o.Registry.Port == "" || o.Registry.Port == "0" {
			return nil, fmt.Errorf("mk8s k3s backend: cannot derive where nodes reach the Container Registry front "+
				"(NEBIUS_MOCKER_REGISTRY_LISTEN has no fixed port); set %s", settingRegistryURL)
		}
		scheme := "http"
		if o.EdgeTLS {
			scheme = "https"
		}
		front = (&url.URL{Scheme: scheme, Host: net.JoinHostPort("host.docker.internal", o.Registry.Port)}).String()
	}
	u, err := url.Parse(front)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("mk8s k3s backend: %s: want http(s)://host:port, got %q", settingRegistryURL, front)
	}
	r.frontFQDN, r.frontURL, r.frontHost = o.Registry.FQDN, front, u.Host
	if _, ok := r.user.Mirrors[r.frontFQDN]; ok {
		return nil, fmt.Errorf("mk8s k3s backend: %s mirrors %s, the Container Registry host nodes already pull through the mocker; remove that entry",
			settingRegistries, r.frontFQDN)
	}
	if _, ok := r.user.Configs[r.frontHost]; ok {
		return nil, fmt.Errorf("mk8s k3s backend: %s configures %s, where nodes reach the Container Registry front with their own credentials; remove that entry",
			settingRegistries, r.frontHost)
	}
	return r, nil
}

// forServer is the server's registries.yaml (nil: none). The server runs no
// pods (--disable-agent), but k3s reads the file there too.
func (r *registries) forServer() ([]byte, error) {
	if len(r.user.Mirrors) == 0 && len(r.user.Configs) == 0 {
		return nil, nil
	}
	return yamlBytes(r.user)
}

// forNode is a node's registries.yaml (nil: none): the user's entries plus
// the Container Registry front, authenticated with the node's credential.
// The internal hop to an https front skips verification, as the TokenReview
// webhook does: the user's certificate is issued for the registry FQDN
// (cr.<region>.nebius.cloud), not for host.docker.internal.
func (r *registries) forNode(credential string) ([]byte, error) {
	if r.frontFQDN == "" {
		return r.forServer()
	}
	out := registriesYAML{Mirrors: map[string]registryMirror{}, Configs: map[string]registryConfig{}}
	maps.Copy(out.Mirrors, r.user.Mirrors)
	maps.Copy(out.Configs, r.user.Configs)
	out.Mirrors[r.frontFQDN] = registryMirror{Endpoint: []string{r.frontURL}}
	cfg := registryConfig{Auth: &registryAuth{Username: nodeRegistryUsername, Password: credential}}
	if u, err := url.Parse(r.frontURL); err == nil && u.Scheme == "https" {
		cfg.TLS = &registryTLS{InsecureSkipVerify: true}
	}
	out.Configs[r.frontHost] = cfg
	return yamlBytes(out)
}

func yamlBytes(v registriesYAML) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("render registries.yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("render registries.yaml: %w", err)
	}
	return buf.Bytes(), nil
}
