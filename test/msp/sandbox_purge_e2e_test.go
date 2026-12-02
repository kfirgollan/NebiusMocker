//go:build e2e_msp

package msp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebius/gosdk"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	iampb "github.com/nebius/gosdk/proto/nebius/iam/v1"
	mlflowpb "github.com/nebius/gosdk/proto/nebius/msp/mlflow/v1alpha1"
	pgpb "github.com/nebius/gosdk/proto/nebius/msp/postgresql/v1alpha1"
	mspv1alpha1pb "github.com/nebius/gosdk/proto/nebius/msp/v1alpha1"
	resourcepb "github.com/nebius/gosdk/proto/nebius/msp/v1alpha1/resource"
	vpcpb "github.com/nebius/gosdk/proto/nebius/vpc/v1"
	iamsvc "github.com/nebius/gosdk/services/nebius/iam/v1"
	mlflowsvc "github.com/nebius/gosdk/services/nebius/msp/mlflow/v1alpha1"
	pgsvc "github.com/nebius/gosdk/services/nebius/msp/postgresql/v1alpha1"
	vpcsvc "github.com/nebius/gosdk/services/nebius/vpc/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/dockerhost"
	"github.com/kfirgollan/NebiusMocker/pkg/mocker"
)

// sandboxRun is one sandbox and what it runs.
type sandboxRun struct {
	view     mocker.SandboxView
	sdk      *gosdk.SDK
	pgID     string
	backupID string
	mlID     string
}

// sandboxAPI calls the sandbox admin API over https with the test CA, the way
// a user does: curl --cacert ca.pem https://localhost:<port>/_mocker/sandboxes.
func (e *env) sandboxAPI(t *testing.T, method, path string, body, out any) int {
	t.Helper()
	c := &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: e.ca.Pool, MinVersion: tls.VersionTLS12},
	}}
	defer c.CloseIdleConnections()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	url := fmt.Sprintf("https://localhost:%d%s", e.port, mocker.SandboxesPath)
	if path != "" {
		url += "/" + path
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }() // fully decoded below
	if resp.StatusCode < 300 && out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decode %s %s: %v", method, url, err)
		}
	}
	return resp.StatusCode
}

func (e *env) createSandbox(t *testing.T, name string) *sandboxRun {
	t.Helper()
	var v mocker.SandboxView
	if st := e.sandboxAPI(t, http.MethodPost, "", mocker.CreateSandboxRequest{Name: name}, &v); st != http.StatusCreated && st != http.StatusOK {
		t.Fatalf("POST sandbox %s: status %d", name, st)
	}
	return &sandboxRun{view: v, sdk: tlsSDK(t, e.addr, e.ca, v.Token)}
}

func (e *env) deleteSandbox(t *testing.T, s *sandboxRun) {
	t.Helper()
	var v mocker.DeleteSandboxView
	if st := e.sandboxAPI(t, http.MethodDelete, s.view.Name, nil, &v); st != http.StatusOK {
		t.Fatalf("DELETE sandbox %s: status %d", s.view.Name, st)
	}
	if len(v.Leftovers) > 0 {
		t.Errorf("sandbox %s: leftovers %+v", s.view.Name, v.Leftovers)
	}
}

// create makes one PostgreSQL cluster with an on-demand backup and one MLflow
// cluster (service account in the editors group; the service makes its own
// bucket), all through the SDK with the sandbox admin's token.
func (s *sandboxRun) create(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	project, tenant := s.view.ProjectIDs[0], s.view.TenantID
	network, err := vpcsvc.NewNetworkService(s.sdk).GetByName(ctx, &vpcpb.GetNetworkByNameRequest{ParentId: project, Name: "default-network"})
	if err != nil {
		t.Fatalf("Network.GetByName: %v", err)
	}

	pgOp, err := pgsvc.NewClusterService(s.sdk).Create(ctx, &pgpb.CreateClusterRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: project, Name: "purge-pg"},
		Spec: &pgpb.ClusterSpec{
			NetworkId: network.GetMetadata().GetId(),
			Config: &pgpb.ConfigSpec{Version: "16", Template: &pgpb.TemplateSpec{
				Resources: &resourcepb.ResourcesSpec{Platform: "cpu-e2", Preset: "2vcpu-8gb"},
				Hosts:     &resourcepb.HostSpec{Count: 1},
				Disk:      &resourcepb.DiskSpec{Type: "network-ssd", SizeGibibytes: 10},
			}},
			Bootstrap: &pgpb.BootstrapSpec{UserName: pgUser, UserPassword: pgPassOne, DbName: pgDB},
		},
	})
	if err != nil {
		t.Fatalf("PostgreSQL Cluster.Create: %v", err)
	}
	if pgOp, err = pgOp.Wait(ctx); err != nil {
		t.Fatalf("PostgreSQL Cluster.Create wait: %v", err)
	}
	s.pgID = pgOp.ResourceID()
	bkOp, err := pgsvc.NewBackupService(s.sdk).Create(ctx, &pgpb.CreateBackupRequest{ClusterId: s.pgID})
	if err != nil {
		t.Fatalf("Backup.Create: %v", err)
	}
	if bkOp, err = bkOp.Wait(ctx); err != nil {
		t.Fatalf("Backup.Create wait: %v", err)
	}
	s.backupID = bkOp.ResourceID()

	editors, err := iamsvc.NewGroupService(s.sdk).GetByName(ctx, &iampb.GetGroupByNameRequest{ParentId: tenant, Name: "editors"})
	if err != nil {
		t.Fatalf("Group.GetByName: %v", err)
	}
	saOp, err := iamsvc.NewServiceAccountService(s.sdk).Create(ctx, &iampb.CreateServiceAccountRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: project, Name: "purge-mlflow-sa"},
		Spec:     &iampb.ServiceAccountSpec{},
	})
	if err != nil {
		t.Fatalf("ServiceAccount.Create: %v", err)
	}
	if saOp, err = saOp.Wait(ctx); err != nil {
		t.Fatalf("ServiceAccount.Create wait: %v", err)
	}
	memOp, err := iamsvc.NewGroupMembershipService(s.sdk).Create(ctx, &iampb.CreateGroupMembershipRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: editors.GetMetadata().GetId()},
		Spec:     &iampb.GroupMembershipSpec{MemberId: saOp.ResourceID()},
	})
	if err != nil {
		t.Fatalf("GroupMembership.Create: %v", err)
	}
	if _, err = memOp.Wait(ctx); err != nil {
		t.Fatalf("GroupMembership.Create wait: %v", err)
	}
	mlOp, err := mlflowsvc.NewClusterService(s.sdk).Create(ctx, &mlflowpb.CreateClusterRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: project, Name: "purge-mlflow"},
		Spec: &mlflowpb.ClusterSpec{
			NetworkId: network.GetMetadata().GetId(), ServiceAccountId: saOp.ResourceID(),
			AdminUsername: mlAdminUser, AdminPassword: mlAdminPass,
		},
	})
	if err != nil {
		t.Fatalf("MLflow Cluster.Create: %v", err)
	}
	if mlOp, err = mlOp.Wait(ctx); err != nil {
		t.Fatalf("MLflow Cluster.Create wait: %v", err)
	}
	s.mlID = mlOp.ResourceID()
}

// objects lists the docker objects (containers, volumes, networks) carrying
// the cluster label, as "kind:name".
func (d *docker) objects(t *testing.T, clusterID string) []string {
	t.Helper()
	label := "label=nebius-mocker.cluster=" + clusterID
	var out []string
	for _, q := range []struct {
		kind string
		args []string
	}{
		{"container", []string{"ps", "-a", "--filter", label, "--format", "{{.Names}}"}},
		{"volume", []string{"volume", "ls", "--filter", label, "--format", "{{.Name}}"}},
		{"network", []string{"network", "ls", "--filter", label, "--format", "{{.Name}}"}},
	} {
		for _, n := range strings.Fields(d.run(t, q.args...)) {
			out = append(out, q.kind+":"+n)
		}
	}
	return out
}

// archives lists /backups of the PostgreSQL backups volume with a throwaway
// read-only container.
func (d *docker) archives(t *testing.T) []string {
	t.Helper()
	vol := "nmock-pg-backups-" + dockerhost.OwnerTag(d.owner)
	return strings.Fields(d.run(t, "run", "--rm", "-v", vol+":/backups:ro", "--entrypoint", "ls", postgresImage, "/backups"))
}

func hasKind(objs []string, kind string) bool {
	return slices.ContainsFunc(objs, func(o string) bool { return strings.HasPrefix(o, kind+":") })
}

// readMLflow GETs /health of the cluster through its published port with the
// managed-service CA and the admin login, as a user's client does.
func (e *env) readMLflow(ctx context.Context, s *sandboxRun) error {
	c, err := mlflowsvc.NewClusterService(s.sdk).Get(ctx, &mlflowpb.GetClusterRequest{Id: s.mlID})
	if err != nil {
		return err
	}
	ep := strings.TrimPrefix(c.GetStatus().GetTrackingEndpoint(), "https://")
	host, port, err := net.SplitHostPort(ep)
	if err != nil {
		return fmt.Errorf("tracking endpoint %q: %w", ep, err)
	}
	ca, err := os.ReadFile(e.mspCA)
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	cl := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: host, MinVersion: tls.VersionTLS12},
		// host.docker.internal is only a name in the user machines' hosts file.
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, "127.0.0.1:"+port)
		},
	}}
	defer cl.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+ep+"/health", http.NoBody)
	if err != nil {
		return err
	}
	req.SetBasicAuth(mlAdminUser, mlAdminPass)
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }() // status only
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /health: status %d", resp.StatusCode)
	}
	return nil
}

func TestSandboxPurge(t *testing.T) {
	e := startEnv(t)
	a, b := e.createSandbox(t, "purge-a"), e.createSandbox(t, "purge-b")
	a.create(t)
	b.create(t)

	// Both sandboxes' backend objects exist before the delete.
	for _, s := range []*sandboxRun{a, b} {
		for _, id := range []string{s.pgID, s.mlID} {
			objs := e.d.objects(t, id)
			if !hasKind(objs, "container") || !hasKind(objs, "volume") {
				t.Fatalf("cluster %s: docker objects %v, want containers and volumes", id, objs)
			}
		}
		if !hasKind(e.d.objects(t, s.pgID), "network") {
			t.Fatalf("cluster %s has no network", s.pgID)
		}
	}
	arch := e.d.archives(t)
	for _, s := range []*sandboxRun{a, b} {
		if !slices.Contains(arch, s.pgID) {
			t.Fatalf("/backups = %v, want the archive of %s", arch, s.pgID)
		}
	}
	bBefore := append(e.d.objects(t, b.pgID), e.d.objects(t, b.mlID)...)

	e.deleteSandbox(t, a)

	for _, id := range []string{a.pgID, a.mlID} {
		if left := e.d.objects(t, id); len(left) > 0 {
			t.Errorf("sandbox A cluster %s: docker objects left: %v", id, left)
		}
	}
	arch = e.d.archives(t)
	if slices.Contains(arch, a.pgID) {
		t.Errorf("/backups = %v: the archive of A's cluster %s is still there", arch, a.pgID)
	}
	if !slices.Contains(arch, b.pgID) {
		t.Errorf("/backups = %v: B's archive %s is gone", arch, b.pgID)
	}
	if got := append(e.d.objects(t, b.pgID), e.d.objects(t, b.mlID)...); !slices.Equal(got, bBefore) {
		t.Errorf("sandbox B docker objects changed: %v -> %v", bBefore, got)
	}
	// B still works through the user path.
	pg, err := pgsvc.NewClusterService(b.sdk).Get(t.Context(), &pgpb.GetClusterRequest{Id: b.pgID})
	if err != nil || pg.GetStatus().GetPhase() != mspv1alpha1pb.ClusterStatus_PHASE_RUNNING {
		t.Errorf("B PostgreSQL Get = %v, %v; want RUNNING", pg.GetStatus(), err)
	}
	if bk, err := pgsvc.NewBackupService(b.sdk).Get(t.Context(), &pgpb.GetBackupRequest{ClusterId: b.pgID, BackupId: b.backupID}); err != nil || bk.GetSizeBytes() <= 0 {
		t.Errorf("B Backup.Get = %v, %v", bk, err)
	}
	if err := e.readMLflow(t.Context(), b); err != nil {
		t.Errorf("B MLflow health: %v", err)
	}

	// Purge removes containers on purpose: that must not count as a crash.
	e.crashes.Check(t.Context(), t)

	e.deleteSandbox(t, b)
	for _, id := range []string{b.pgID, b.mlID} {
		if left := e.d.objects(t, id); len(left) > 0 {
			t.Errorf("sandbox B cluster %s: docker objects left: %v", id, left)
		}
	}
	if arch := e.d.archives(t); slices.Contains(arch, b.pgID) {
		t.Errorf("/backups = %v: B's archive is still there", arch)
	}
	for _, backend := range []string{"msp-postgresql", "msp-mlflow"} {
		if left := e.d.leftovers(t, "nebius-mocker.owner="+e.addr, "nebius-mocker.backend="+backend); len(left) > 0 {
			t.Errorf("%s containers left: %v", backend, left)
		}
	}
}
