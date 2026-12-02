//go:build e2e_storage

package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/nebius/gosdk"
	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	iampb "github.com/nebius/gosdk/proto/nebius/iam/v1"
	iamv2pb "github.com/nebius/gosdk/proto/nebius/iam/v2"
	storagepb "github.com/nebius/gosdk/proto/nebius/storage/v1"
	iamsvc "github.com/nebius/gosdk/services/nebius/iam/v1"
	iamv2svc "github.com/nebius/gosdk/services/nebius/iam/v2"
	storagesvc "github.com/nebius/gosdk/services/nebius/storage/v1"
)

// sandbox is one isolated tenant created through the mocker's sandbox API.
type sandbox struct {
	tenantID, projectID, adminToken string
	sdk                             *gosdk.SDK // admin of the sandbox
}

// createSandbox creates a sandbox with one project over plain HTTP on the gRPC
// edge and deletes it when the test ends.
func createSandbox(t *testing.T, e *env, name string) *sandbox {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"name":     name,
		"projects": []map[string]string{{"name": "default", "region": "eu-north1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + e.inst.Addr + "/_mocker/sandboxes"
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create sandbox %s: %v", name, err)
	}
	defer func() { _ = resp.Body.Close() }() // fully decoded below
	if resp.StatusCode/100 != 2 {
		t.Fatalf("create sandbox %s: HTTP %d", name, resp.StatusCode)
	}
	var out struct {
		TenantID   string   `json:"tenant_id"`
		ProjectIDs []string `json:"project_ids"`
		Token      string   `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode sandbox %s: %v", name, err)
	}
	if out.TenantID == "" || len(out.ProjectIDs) != 1 || out.Token == "" {
		t.Fatalf("sandbox %s response incomplete: %+v", name, out)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		del, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/"+out.TenantID, http.NoBody)
		if err != nil {
			return
		}
		if r, err := http.DefaultClient.Do(del); err == nil { // best-effort cleanup
			_ = r.Body.Close()
		}
	})
	return &sandbox{tenantID: out.TenantID, projectID: out.ProjectIDs[0], adminToken: out.Token, sdk: e.inst.SDKAs(t, out.Token)}
}

// editorKey creates a service account in the sandbox project, adds it to the
// sandbox tenant's editors group and returns an S3 access key for it, all
// through the Nebius Go SDK as the sandbox admin.
func (sb *sandbox) editorKey(t *testing.T) (keyID, secret string) {
	t.Helper()
	ctx := t.Context()
	sa := wait(t)(iamsvc.NewServiceAccountService(sb.sdk).Create(ctx, &iampb.CreateServiceAccountRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: sb.projectID, Name: unique("sa")},
		Spec:     &iampb.ServiceAccountSpec{},
	})).ResourceID()
	group, err := iamsvc.NewGroupService(sb.sdk).GetByName(ctx, &iampb.GetGroupByNameRequest{ParentId: sb.tenantID, Name: "editors"})
	if err != nil {
		t.Fatalf("find editors group of %s: %v", sb.tenantID, err)
	}
	wait(t)(iamsvc.NewGroupMembershipService(sb.sdk).Create(ctx, &iampb.CreateGroupMembershipRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: group.GetMetadata().GetId()}, Spec: &iampb.GroupMembershipSpec{MemberId: sa},
	}))
	keys := iamv2svc.NewAccessKeyService(sb.sdk)
	id := wait(t)(keys.Create(ctx, &iamv2pb.CreateAccessKeyRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: sb.projectID},
		Spec: &iamv2pb.AccessKeySpec{
			Account:            &iampb.Account{Type: &iampb.Account_ServiceAccount_{ServiceAccount: &iampb.Account_ServiceAccount{Id: sa}}},
			SecretDeliveryMode: iamv2pb.SecretDeliveryMode_EXPLICIT,
		},
	})).ResourceID()
	sec, err := keys.GetSecret(ctx, &iamv2pb.GetAccessKeySecretRequest{Id: id})
	if err != nil {
		t.Fatalf("GetSecret: %v", err)
	}
	return sec.GetAwsAccessKeyId(), sec.GetSecret()
}

func (sb *sandbox) createBucket(t *testing.T, name string) {
	t.Helper()
	wait(t)(storagesvc.NewBucketService(sb.sdk).Create(t.Context(), &storagepb.CreateBucketRequest{
		Metadata: &commonpb.ResourceMetadata{ParentId: sb.projectID, Name: name},
		Spec:     &storagepb.BucketSpec{},
	}))
}

// TestSandboxS3Isolation proves one sandbox's access key cannot touch another
// sandbox's bucket through the S3 front, while its own bucket works normally.
func TestSandboxS3Isolation(t *testing.T) {
	e := start(t)
	ctx := t.Context()
	a, b := createSandbox(t, e, unique("iso-a")), createSandbox(t, e, unique("iso-b"))
	bucketA, bucketB := unique("iso-bucket-a"), unique("iso-bucket-b")
	a.createBucket(t, bucketA)
	b.createBucket(t, bucketB)
	keyA, secretA := a.editorKey(t)
	keyB, secretB := b.editorKey(t)
	ca, cb := e.s3Client(keyA, secretA), e.s3Client(keyB, secretB)

	put := func(c *s3.Client, bucket, key, data string) error {
		_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader(data)})
		return err
	}

	// Each key works in its own sandbox.
	if err := put(ca, bucketA, "a.txt", "from a"); err != nil {
		t.Fatalf("A PutObject on A's bucket: %v", err)
	}
	if err := put(cb, bucketB, "b.txt", "from b"); err != nil {
		t.Fatalf("B PutObject on B's bucket: %v", err)
	}
	if got := getObject(t, ca, bucketA, "a.txt"); string(got) != "from a" {
		t.Fatalf("A GetObject = %q", got)
	}
	if keys := listKeys(t, ca, bucketA); fmt.Sprint(keys) != "[a.txt]" {
		t.Fatalf("A ListObjectsV2 on A's bucket = %v", keys)
	}

	// A's key is denied on B's bucket, for every operation.
	denied := map[string]error{"PutObject": put(ca, bucketB, "intruder.txt", "x")}
	_, denied["GetObject"] = ca.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucketB), Key: aws.String("b.txt")})
	_, denied["ListObjectsV2"] = ca.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucketB)})
	_, denied["DeleteObject"] = ca.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucketB), Key: aws.String("b.txt")})
	for op, err := range denied {
		if got := s3Code(err); got != "AccessDenied" {
			t.Errorf("A %s on B's bucket: S3 error %q (%v), want AccessDenied", op, got, err)
		}
	}

	// ListBuckets shows only the caller's sandbox.
	lb, err := ca.ListBuckets(ctx, &s3.ListBucketsInput{})
	if err != nil {
		t.Fatalf("A ListBuckets: %v", err)
	}
	var names []string
	for _, bk := range lb.Buckets {
		names = append(names, aws.ToString(bk.Name))
	}
	if !slices.Contains(names, bucketA) || slices.Contains(names, bucketB) {
		t.Errorf("A ListBuckets = %v, want %s and not %s", names, bucketA, bucketB)
	}

	// B's data is intact and B's key still works.
	if got := getObject(t, cb, bucketB, "b.txt"); string(got) != "from b" {
		t.Errorf("B object after A's attempts = %q, want %q", got, "from b")
	}
	if keys := listKeys(t, cb, bucketB); fmt.Sprint(keys) != "[b.txt]" {
		t.Errorf("B bucket keys = %v, want only b.txt (A's PutObject must not have landed)", keys)
	}
}
