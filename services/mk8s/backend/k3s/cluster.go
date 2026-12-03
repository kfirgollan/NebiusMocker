package k3s

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/kfirgollan/NebiusMocker/pkg/dockerhost"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/domain"
)

// Paths inside the server container.
const (
	adminKubeconfigPath = "/etc/rancher/k3s/k3s.yaml"
	webhookConfigPath   = "/etc/nebius-mocker/token-webhook.yaml"
	auditPolicyPath     = "/etc/nebius-mocker/audit-policy.yaml"
	auditWebhookPath    = "/etc/nebius-mocker/audit-webhook.yaml"
	// rbacManifestPath is in k3s's auto-deploy directory: the server applies
	// it at startup.
	rbacManifestPath = "/var/lib/rancher/k3s/server/manifests/nebius-mocker-rbac.yaml"
	dataDir          = "/var/lib/rancher/k3s"
)

// defaultServiceBase is the k3s default service network; a service CIDR
// given only as a prefix length ("/16") is taken from it.
var defaultServiceBase = netip.MustParseAddr("10.43.0.0")

// rbacManifest binds the groups the TokenReview webhook returns (the groups
// Nebius documents for users with Nebius credentials) to the built-in
// Kubernetes roles.
const rbacManifest = `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: nebius:viewer
  labels: {app.kubernetes.io/managed-by: nebius-mocker}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects:
- {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "nebius:viewer"}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: nebius:editor
  labels: {app.kubernetes.io/managed-by: nebius-mocker}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: edit}
subjects:
- {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "nebius:editor"}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: nebius:admin
  labels: {app.kubernetes.io/managed-by: nebius-mocker}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects:
- {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "nebius:admin"}
---
# view and edit are namespaced roles: they do not cover Nodes, which every
# cluster user reads (kubectl get nodes).
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: nebius:node-reader
  labels: {app.kubernetes.io/managed-by: nebius-mocker}
rules:
- {apiGroups: [""], resources: [nodes], verbs: [get, list, watch]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: nebius:node-reader
  labels: {app.kubernetes.io/managed-by: nebius-mocker}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: "nebius:node-reader"}
subjects:
- {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "nebius:viewer"}
- {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "nebius:editor"}
`

// auditPolicy is the API server's audit policy when audit logs are on.
// Nebius documents audit logs as "metadata about operations that modify a
// cluster": Metadata level for the writing verbs, nothing else (mock: the
// exact policy is not documented).
const auditPolicy = `apiVersion: audit.k8s.io/v1
kind: Policy
omitStages: [RequestReceived]
rules:
- level: Metadata
  verbs: [create, update, patch, delete, deletecollection]
- level: None
`

// auditWebhookConfig is the kubeconfig the API server posts audit event
// batches with: the mocker's audit webhook, authenticated by a per-cluster
// token.
func auditWebhookConfig(base, clusterID, token string) string {
	server := base + "/mk8s/v1/clusters/" + clusterID + "/audit"
	insecure := ""
	if strings.HasPrefix(base, "https://") {
		insecure = "\n    insecure-skip-tls-verify: true"
	}
	return `apiVersion: v1
kind: Config
clusters:
- name: nebius-mocker
  cluster:
    server: ` + server + insecure + `
users:
- name: kube-apiserver
  user: {token: ` + token + `}
contexts:
- name: audit
  context: {cluster: nebius-mocker, user: kube-apiserver}
current-context: audit
`
}

// serverKey is what a server container is started with, beyond its data:
// a different key replaces the container (same volume and ports).
func serverKey(image string, c domain.BackendCluster) string {
	if c.AuditLogs {
		return image + " audit-logs"
	}
	return image
}

// webhookConfig is the kubeconfig the API server calls the TokenReview
// webhook with. The webhook is the mocker's own edge; with a TLS edge the
// certificate is the user's (issued for the API names, not for
// host.docker.internal), so it is not verified on this internal hop.
func webhookConfig(base, clusterID string) string {
	server := base + "/mk8s/v1/clusters/" + clusterID + "/tokenreview"
	insecure := ""
	if strings.HasPrefix(base, "https://") {
		insecure = "\n    insecure-skip-tls-verify: true"
	}
	return `apiVersion: v1
kind: Config
clusters:
- name: nebius-mocker
  cluster:
    server: ` + server + insecure + `
users:
- name: kube-apiserver
  user: {}
contexts:
- name: webhook
  context: {cluster: nebius-mocker, user: kube-apiserver}
current-context: webhook
`
}

// EnsureCluster implements domain.Backend. It starts the cluster's k3s
// server (or replaces it with the image of a new version, keeping its data
// volume and port) and returns once the API server is ready.
func (b *Backend) EnsureCluster(ctx context.Context, c domain.BackendCluster) (domain.ClusterEndpoint, error) {
	image, ok := b.versions[c.Version]
	if !ok {
		return domain.ClusterEndpoint{}, b.CheckVersion(c.Version)
	}
	ep, serverID, err := b.ensureServer(ctx, c, image)
	if err != nil {
		return domain.ClusterEndpoint{}, err
	}
	if err := b.applyFirewall(ctx, c.ID, serverID, c.AllowedCIDRs); err != nil {
		return domain.ClusterEndpoint{}, err
	}
	return forCluster(ep, c), nil
}

// ensureServer starts, replaces or reattaches the cluster's server and
// returns its endpoints and container ID.
func (b *Backend) ensureServer(ctx context.Context, c domain.BackendCluster, image string) (domain.ClusterEndpoint, string, error) {
	key := serverKey(image, c)
	serviceCIDR, err := resolveServiceCIDR(c.ServiceCIDR)
	if err != nil {
		return domain.ClusterEndpoint{}, "", err
	}
	if st, ok := b.cluster(c.ID); ok && st.key == key {
		if _, err := b.docker.InspectContainer(ctx, st.serverID); err == nil {
			b.trackLB(c, st.kube)
			return st.endpoint, st.serverID, nil
		}
	}
	var ports [2]string
	existing, err := b.docker.InspectContainer(ctx, b.serverName(c.ID))
	switch {
	case err == nil && existing.Running && existing.Labels[labelSpec] == key:
		return b.attach(ctx, c, existing, key)
	case err == nil:
		// A new version, audit setting or a stopped server: replace the
		// container, keep the data volume and the published ports.
		ports[0], _ = hostPortOf(existing, apiPort)
		ports[1], _ = hostPortOf(existing, publicPort)
		if err := b.docker.RemoveContainer(ctx, existing.ID); err != nil {
			return domain.ClusterEndpoint{}, "", fmt.Errorf("replace k3s server of %s: %w", c.ID, err)
		}
	case !errors.Is(err, dockerhost.ErrNotFound):
		return domain.ClusterEndpoint{}, "", fmt.Errorf("inspect k3s server of %s: %w", c.ID, err)
	}
	id, err := b.startServer(ctx, c, image, key, serviceCIDR, ports)
	if err != nil {
		return domain.ClusterEndpoint{}, "", err
	}
	ctr, err := b.docker.InspectContainer(ctx, id)
	if err != nil {
		return domain.ClusterEndpoint{}, "", fmt.Errorf("inspect k3s server of %s: %w", c.ID, err)
	}
	return b.attach(ctx, c, ctr, key)
}

func (b *Backend) startServer(ctx context.Context, c domain.BackendCluster, image, key, serviceCIDR string, ports [2]string) (string, error) {
	if err := b.docker.EnsureImage(ctx, image); err != nil {
		return "", fmt.Errorf("pull %s: %w", image, err)
	}
	if _, err := b.docker.EnsureNetwork(ctx, b.networkName(c.ID), b.clusterLabels(c.ID, "")); err != nil {
		return "", fmt.Errorf("network of %s: %w", c.ID, err)
	}
	if err := b.docker.EnsureVolume(ctx, b.volumeName(c.ID), b.clusterLabels(c.ID, roleServer)); err != nil {
		return "", fmt.Errorf("volume of %s: %w", c.ID, err)
	}
	sans := []string{"127.0.0.1", "localhost", serverAlias(c.ID)}
	for _, h := range []string{b.cfg.EndpointHost, b.adminHost()} {
		if !slices.Contains(sans, h) {
			sans = append(sans, h)
		}
	}
	cmd := []string{
		"server",
		"--disable-agent", // like Nebius: the control plane is not one of the cluster's nodes
		"--disable=traefik",
		// LoadBalancer Services get VPC addresses from the mocker (lb.go),
		// not node addresses from k3s's klipper-lb.
		"--disable=servicelb",
		"--service-cidr=" + serviceCIDR,
		"--kube-apiserver-arg=authentication-token-webhook-config-file=" + webhookConfigPath,
		"--kube-apiserver-arg=authentication-token-webhook-version=v1",
		"--kube-apiserver-arg=authentication-token-webhook-cache-ttl=10s",
	}
	for _, s := range sans {
		cmd = append(cmd, "--tls-san="+s)
	}
	files := []dockerhost.File{
		{Path: webhookConfigPath, Mode: 0o600, Content: []byte(webhookConfig(b.webhookURL, c.ID))},
		{Path: rbacManifestPath, Mode: 0o600, Content: []byte(rbacManifest)},
	}
	if c.AuditLogs {
		cmd = append(cmd,
			"--kube-apiserver-arg=audit-policy-file="+auditPolicyPath,
			"--kube-apiserver-arg=audit-webhook-config-file="+auditWebhookPath,
			"--kube-apiserver-arg=audit-webhook-batch-max-wait=1s",
		)
		files = append(files,
			dockerhost.File{Path: auditPolicyPath, Mode: 0o600, Content: []byte(auditPolicy)},
			dockerhost.File{Path: auditWebhookPath, Mode: 0o600, Content: []byte(auditWebhookConfig(b.webhookURL, c.ID, auditToken(b.secret, c.ID)))},
		)
	}
	spec := dockerhost.ContainerSpec{
		Name:       b.serverName(c.ID),
		Image:      image,
		Cmd:        cmd,
		Env:        []string{"K3S_TOKEN=" + joinToken(b.secret, c.ID)},
		Labels:     b.clusterLabels(c.ID, roleServer),
		Privileged: true,
		Tmpfs:      map[string]string{"/run": "", "/var/run": ""},
		Network:    b.networkName(c.ID),
		Aliases:    []string{serverAlias(c.ID)},
		Ports: []dockerhost.PortBinding{
			{ContainerPort: apiPort, HostIP: b.cfg.BindIP, HostPort: ports[0]},
			{ContainerPort: publicPort, HostIP: b.cfg.BindIP, HostPort: ports[1]},
		},
		ExtraHosts: []string{"host.docker.internal:host-gateway"},
		Binds:      []string{b.volumeName(c.ID) + ":" + dataDir},
		Files:      files,
	}
	spec.Labels[labelSpec] = key
	regs, err := b.registries.forServer()
	if err != nil {
		return "", err
	}
	if regs != nil {
		spec.Files = append(spec.Files, dockerhost.File{Path: registriesPath, Mode: 0o600, Content: regs})
	}
	id, err := b.docker.CreateContainer(ctx, spec)
	if err != nil {
		return "", fmt.Errorf("create k3s server of %s: %w", c.ID, err)
	}
	if err := b.docker.StartContainer(ctx, id); err != nil {
		return "", fmt.Errorf("start k3s server of %s: %w", c.ID, err)
	}
	b.log.InfoContext(ctx, "mk8s k3s: server started", "cluster", c.ID, "image", image, "container", spec.Name)
	return id, nil
}

// attach waits for the server's API, reads its admin credentials and CA, and
// records the cluster.
func (b *Backend) attach(ctx context.Context, c domain.BackendCluster, ctr dockerhost.Container, key string) (domain.ClusterEndpoint, string, error) {
	port, err := hostPortOf(ctr, apiPort)
	if err != nil {
		return domain.ClusterEndpoint{}, "", err
	}
	pubPort, err := hostPortOf(ctr, publicPort)
	if err != nil {
		return domain.ClusterEndpoint{}, "", err
	}
	kube, kc, err := b.waitServer(ctx, c.ID, ctr.ID, "https://"+net.JoinHostPort(b.adminHost(), port))
	if err != nil {
		return domain.ClusterEndpoint{}, "", err
	}
	version, err := kube.Version(ctx)
	if err != nil {
		return domain.ClusterEndpoint{}, "", fmt.Errorf("version of %s: %w", c.ID, err)
	}
	ep := domain.ClusterEndpoint{
		// Both endpoints are on the Docker host; the public one is the port
		// public_endpoint.allowed_cidrs applies to (applyFirewall).
		PublicEndpoint:  "https://" + net.JoinHostPort(b.cfg.EndpointHost, pubPort),
		PrivateEndpoint: "https://" + net.JoinHostPort(b.cfg.EndpointHost, port),
		CACertificate:   string(kc.CA), KubernetesVersion: version,
	}
	b.mu.Lock()
	b.clusters[c.ID] = &clusterState{serverID: ctr.ID, endpoint: ep, kube: kube, key: key}
	b.mu.Unlock()
	b.trackLB(c, kube)
	return ep, ctr.ID, nil
}

// trackLB hands the cluster to the LoadBalancer Service controller.
func (b *Backend) trackLB(c domain.BackendCluster, kube kubeAPI) {
	if api, ok := kube.(serviceAPI); ok {
		b.lb.track(c.ID, lbCluster{projectID: c.ProjectID, subnetID: c.SubnetID, api: api})
	}
}

// waitServer polls until the API server answers /readyz with the admin
// credentials, failing early, with the server's last log lines, if the
// container exits.
func (b *Backend) waitServer(ctx context.Context, clusterID, containerID, base string) (kubeAPI, adminKubeconfig, error) {
	deadline := b.clk.Now().Add(b.cfg.StartTimeout)
	var last error
	for {
		ctr, err := b.docker.InspectContainer(ctx, containerID)
		if err != nil {
			return nil, adminKubeconfig{}, fmt.Errorf("inspect k3s server of %s: %w", clusterID, err)
		}
		if !ctr.Running {
			return nil, adminKubeconfig{}, b.startFailure(ctx, clusterID, containerID, fmt.Sprintf("the k3s server exited (code %d)", ctr.ExitCode))
		}
		kube, kc, err := b.tryServer(ctx, containerID, base)
		if err == nil {
			return kube, kc, nil
		}
		last = err
		if !b.clk.Now().Before(deadline) {
			return nil, adminKubeconfig{}, b.startFailure(ctx, clusterID, containerID,
				fmt.Sprintf("the k3s API server was not ready within %s (NEBIUS_MOCKER_MK8S_K3S_START_TIMEOUT): %v", b.cfg.StartTimeout, last))
		}
		if err := b.sleep(ctx, b.poll); err != nil {
			return nil, adminKubeconfig{}, err
		}
	}
}

func (b *Backend) tryServer(ctx context.Context, containerID, base string) (kubeAPI, adminKubeconfig, error) {
	raw, err := b.docker.ReadFile(ctx, containerID, adminKubeconfigPath)
	if err != nil {
		return nil, adminKubeconfig{}, fmt.Errorf("read %s: %w", adminKubeconfigPath, err)
	}
	kc, err := parseAdminKubeconfig(raw)
	if err != nil {
		return nil, adminKubeconfig{}, err
	}
	kube, err := b.newKube(base, kc)
	if err != nil {
		return nil, adminKubeconfig{}, err
	}
	if err := kube.Ready(ctx); err != nil {
		return nil, adminKubeconfig{}, err
	}
	return kube, kc, nil
}

// startFailure is the error a cluster that cannot start fails with: a
// BadState naming the cause and the server's last log lines, so the
// operation's status says what went wrong.
func (b *Backend) startFailure(ctx context.Context, clusterID, containerID, cause string) error {
	logs, err := b.docker.Logs(ctx, containerID, 5)
	if err != nil {
		logs = "(logs unavailable: " + err.Error() + ")"
	}
	b.log.WarnContext(ctx, "mk8s k3s: server failed", "cluster", clusterID, "cause", cause, "logs", logs)
	return errs.BadState(clusterID, "control plane did not start: "+cause+"; last k3s server log lines: "+strings.TrimSpace(logs))
}

// DeleteCluster implements domain.Backend: it removes every container,
// volume and network of the cluster.
func (b *Backend) DeleteCluster(ctx context.Context, clusterID string) error {
	if err := b.lb.forget(ctx, clusterID); err != nil {
		return fmt.Errorf("delete k3s cluster %s: load balancers: %w", clusterID, err)
	}
	b.mu.Lock()
	delete(b.clusters, clusterID)
	b.mu.Unlock()
	if err := b.removeLabeled(ctx, map[string]string{LabelBackend: backendName, LabelCluster: clusterID}); err != nil {
		return fmt.Errorf("delete k3s cluster %s: %w", clusterID, err)
	}
	return nil
}

func (b *Backend) cluster(id string) (*clusterState, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.clusters[id]
	return st, ok
}

// forCluster drops the public endpoint when c does not ask for one.
func forCluster(ep domain.ClusterEndpoint, c domain.BackendCluster) domain.ClusterEndpoint {
	if !c.PublicEndpoint {
		ep.PublicEndpoint = ""
	}
	return ep
}

// resolveServiceCIDR turns spec.kube_network.service_cidrs[0] into the k3s
// --service-cidr: a CIDR as is, "/N" carved from the k3s default network,
// "" the k3s default /16.
func resolveServiceCIDR(s string) (string, error) {
	const field = "spec.kube_network.service_cidrs"
	bits := 16
	if n, ok := strings.CutPrefix(s, "/"); ok {
		v, err := strconv.Atoi(n)
		if err != nil {
			return "", errs.BadRequest(errs.Violation{Field: field, Message: "invalid prefix length " + s})
		}
		bits = v
	} else if s != "" {
		p, err := netip.ParsePrefix(s)
		if err != nil || !p.Addr().Is4() {
			return "", errs.BadRequest(errs.Violation{Field: field, Message: "invalid IPv4 CIDR " + s})
		}
		return p.Masked().String(), nil
	}
	p, err := defaultServiceBase.Prefix(bits)
	if err != nil || bits < 12 || bits > 24 {
		return "", errs.BadRequest(errs.Violation{Field: field, Message: "the service network prefix must be between /12 and /24"})
	}
	return p.String(), nil
}
