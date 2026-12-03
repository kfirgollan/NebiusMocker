package k3s

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/kfirgollan/NebiusMocker/pkg/dockerhost"
	"github.com/kfirgollan/NebiusMocker/services/mk8s/domain"
)

// Labels on every Docker object the backend creates. LabelBackend marks them
// all, so the reaper finds leftovers of a mocker that was killed; the others
// say what an object belongs to.
const (
	LabelBackend   = "nebius-mocker.backend"
	LabelCluster   = "nebius-mocker.cluster"
	LabelNodeGroup = "nebius-mocker.node-group"
	LabelNode      = "nebius-mocker.node"
	LabelInstance  = "nebius-mocker.instance"
	LabelRole      = "nebius-mocker.role"
	// LabelOwner is the mocker that created an object: its webhook URL,
	// which carries the edge port no two live mockers share. Startup and
	// shutdown reap only their own objects, so a second mocker on the same
	// Docker host (a dev instance and a test run) never removes the other's.
	LabelOwner = "nebius-mocker.owner"
	// labelSpec is a hash of what an agent was started with (image, labels,
	// taints, GPUs); a change recreates the agent.
	labelSpec = "nebius-mocker.spec"
)

// backendName is the LabelBackend value and the NEBIUS_MOCKER_MK8S_BACKEND
// value of this backend.
const backendName = "k3s"

// Container roles (LabelRole).
const (
	roleServer = "server"
	roleAgent  = "agent"
)

// apiPort is the k3s API server port inside the server container.
const apiPort = "6443/tcp"

// gpuResource is the extended resource GPU nodes advertise (what the NVIDIA
// device plugin would report on a real GPU node).
const gpuResource = "nvidia.com/gpu"

// Object names carry the owner tag (dockerhost.OwnerTag of the owner label):
// concurrent mockers on one Docker host allocate the same sequential cluster
// IDs, and their objects must not collide.
func (b *Backend) prefix(clusterID string) string {
	return "nebius-mocker-" + dockerhost.OwnerTag(b.webhookURL) + "-" + clusterID
}

func (b *Backend) networkName(clusterID string) string { return b.prefix(clusterID) }
func (b *Backend) serverName(clusterID string) string  { return b.prefix(clusterID) + "-server" }
func (b *Backend) volumeName(clusterID string) string  { return b.prefix(clusterID) + "-server" }

func (b *Backend) agentName(clusterID, node string) string { return b.prefix(clusterID) + "-" + node }

// serverAlias is the server's host name inside the cluster's own network
// (agents dial it; the API server certificate covers it). It needs no owner
// tag, the network is the cluster's, and it must stay a valid DNS label (at
// most 63 characters), which the tagged container name may not be.
func serverAlias(clusterID string) string { return "nebius-mocker-" + clusterID + "-server" }

func (b *Backend) clusterLabels(clusterID, role string) map[string]string {
	return map[string]string{LabelBackend: backendName, LabelOwner: b.webhookURL, LabelCluster: clusterID, LabelRole: role}
}

// joinToken is the cluster's k3s join token, derived from the backend's
// per-process secret so a recreated server (an upgrade) keeps it.
func joinToken(secret []byte, clusterID string) string {
	return mac(secret, "token/"+clusterID)
}

// nodePassword is the password a k3s agent registers its node with. k3s
// rejects a node name registered before with another password, so a
// recreated agent (an upgrade, a template change) must present the same one.
func nodePassword(secret []byte, clusterID, node string) string {
	return mac(secret, "node/"+clusterID+"/"+node)
}

func mac(secret []byte, s string) string {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(s))
	return hex.EncodeToString(h.Sum(nil))
}

// agentSpec is what an agent container is started with. specHash covers
// what needs a new agent (image, GPUs, the kubelet's max pods); labels and
// taints are reconciled on the Node in place, as a template's metadata and
// taints change nodes without recreating them.
type agentSpec struct {
	Image  string             `json:"image"`
	Labels map[string]string  `json:"labels"`
	Taints []domain.NodeTaint `json:"taints"`
	GPUs   int                `json:"gpus"`
	// MaxPods is the kubelet's max-pods; 0 keeps the kubelet default (110).
	MaxPods int `json:"max_pods"`
	// Registries is the node's registries.yaml ("": none); it carries the
	// node's Container Registry credential.
	Registries string `json:"-"`
}

func specHash(s agentSpec) string {
	b, _ := json.Marshal(struct {
		Image string `json:"image"`
		GPUs  int    `json:"gpus"`
		// omitempty: agents started before max_pods existed keep their hash.
		MaxPods int `json:"max_pods,omitempty"`
		// Registries is a digest: the file holds a credential.
		Registries string `json:"registries,omitempty"`
	}{s.Image, s.GPUs, s.MaxPods, digest(s.Registries)}) //nolint:errchkjson // plain strings, maps and ints always marshal
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func digest(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// LabelNodeGroupID is the Kubernetes Node label naming the node's node group;
// Nebius' own public deployments (nebius/soperator,
// nebius-solutions-library) select mk8s nodes with it.
const LabelNodeGroupID = "nebius.com/node-group-id"

// withNodeGroupLabel is the group's labels plus LabelNodeGroupID.
func withNodeGroupLabel(labels map[string]string, nodeGroupID string) map[string]string {
	out := maps.Clone(labels)
	if out == nil {
		out = map[string]string{}
	}
	out[LabelNodeGroupID] = nodeGroupID
	return out
}

// providerID is a Node's spec.providerID, naming its compute instance. The
// format is the mock's: Nebius does not document its providerID.
func providerID(instanceID string) string { return "nebius://" + instanceID }

// kubeletLabel reports whether the kubelet may set label key on its own
// Node (the NodeRestriction admission plugin keeps kubernetes.io and k8s.io
// keys to an allowed set). Other labels are applied by the backend.
func kubeletLabel(key string) bool {
	prefix, _, ok := strings.Cut(key, "/")
	if !ok {
		return true
	}
	if prefix != "kubernetes.io" && prefix != "k8s.io" &&
		!strings.HasSuffix(prefix, ".kubernetes.io") && !strings.HasSuffix(prefix, ".k8s.io") {
		return true
	}
	if prefix == "kubelet.kubernetes.io" || prefix == "node.kubernetes.io" {
		return true
	}
	return slices.Contains([]string{
		"kubernetes.io/hostname", "kubernetes.io/arch", "kubernetes.io/os",
		"beta.kubernetes.io/instance-type", "node.kubernetes.io/instance-type",
		"failure-domain.beta.kubernetes.io/region", "failure-domain.beta.kubernetes.io/zone",
		"topology.kubernetes.io/region", "topology.kubernetes.io/zone",
	}, key)
}
