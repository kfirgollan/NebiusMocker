package mk8s

import (
	"context"
	"fmt"
	"net"
	"slices"

	"github.com/kfirgollan/NebiusMocker/pkg/config"
	"github.com/kfirgollan/NebiusMocker/pkg/dockerhost"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
	"github.com/kfirgollan/NebiusMocker/pkg/peer"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/backend/k3s"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/backend/mock"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/domain"
)

// newBackend builds the Kubernetes data plane NEBIUS_MOCKER_MK8S_BACKEND
// selects.
func newBackend(ctx context.Context, cfg config.Config, deps mocker.Deps) (domain.Backend, error) {
	switch cfg.MK8s.Backend {
	case config.MK8sBackendMock:
		return mock.New(deps.Clock), nil
	case config.MK8sBackendK3s:
		docker, err := dockerhost.New(cfg.MK8sK3s.DockerHost)
		if err != nil {
			return nil, fmt.Errorf("mk8s: NEBIUS_MOCKER_MK8S_K3S_DOCKER_HOST: %w", err)
		}
		front, err := registryFront(cfg)
		if err != nil {
			return nil, err
		}
		return k3s.New(ctx, k3s.Options{
			Config: cfg.MK8sK3s, Versions: cfg.MK8s.Versions, EdgeListen: cfg.Listen, EdgeTLS: cfg.TLS.Enabled(),
			Registry: front, Docker: docker, Clock: deps.Clock, Log: deps.Log,
			LoadBalancers: func() (peer.LoadBalancerAddresses, bool) {
				return peer.Lookup(deps.Peers, peer.LoadBalancerAddressesKey)
			},
			IDs: deps.IDs.New,
		})
	default:
		return nil, fmt.Errorf("mk8s: backend %q is not available", cfg.MK8s.Backend)
	}
}

// registryFront locates the Container Registry docker front the registry
// module serves (Harbor backend, NEBIUS_MOCKER_REGISTRY_LISTEN not off), so
// nodes can pull through it; the zero value when none runs. The FQDN
// default matches the registry module's status.registry_fqdn:
// 127.0.0.1:<listen port>.
func registryFront(cfg config.Config) (k3s.RegistryFront, error) {
	r := cfg.Registry
	if r.Backend != config.RegistryHarbor || r.Listen == "off" ||
		(len(cfg.Services) > 0 && !slices.Contains(cfg.Services, "registry")) {
		return k3s.RegistryFront{}, nil
	}
	_, port, err := net.SplitHostPort(r.Listen)
	if err != nil {
		port = ""
	}
	fqdn := r.FQDN
	if fqdn == "" {
		if port == "" || port == "0" {
			return k3s.RegistryFront{}, fmt.Errorf("mk8s: nodes pull from Container Registry by its host name, which is not known "+
				"before the registry front listens (NEBIUS_MOCKER_REGISTRY_LISTEN=%s); set NEBIUS_MOCKER_REGISTRY_FQDN or a fixed listen port", r.Listen)
		}
		fqdn = net.JoinHostPort("127.0.0.1", port)
	}
	return k3s.RegistryFront{FQDN: fqdn, Port: port}, nil
}

// detached reports whether a backend's calls may block for long (every
// backend but the mock starts containers), so that operations run their
// work on their own goroutine.
func detached(b domain.Backend) bool { return b.Name() != mock.Name }
