//go:build e2e

package isolation

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	auditv2pb "github.com/nebius/gosdk/proto/nebius/audit/v2"
	quotaspb "github.com/nebius/gosdk/proto/nebius/quotas/v1"
	auditsvc "github.com/nebius/gosdk/services/nebius/audit/v2"
	quotassvc "github.com/nebius/gosdk/services/nebius/quotas/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/quota"
)

const region = "eu-north1"

// TestQuotaAllowances: quotas are not created by users, so isolation means a
// tenant reads only its own project's allowances.
func TestQuotaAllowances(t *testing.T) {
	t.Parallel()
	inst := startMocker(t)
	a, b := twoSandboxes(t, inst)
	ctx := t.Context()
	svc := func(s sandbox) quotassvc.QuotaAllowanceService { return quotassvc.NewQuotaAllowanceService(s.SDK) }

	own, err := svc(a).List(ctx, &quotaspb.ListQuotaAllowancesRequest{ParentId: a.ProjectID})
	if err != nil {
		t.Fatalf("A List(A's project) = %v", err)
	}
	for _, q := range own.GetItems() {
		if q.GetMetadata().GetParentId() != a.ProjectID {
			t.Errorf("A's list holds %s with parent %s, want %s", q.GetMetadata().GetId(), q.GetMetadata().GetParentId(), a.ProjectID)
		}
	}
	_, err = svc(a).List(ctx, &quotaspb.ListQuotaAllowancesRequest{ParentId: b.ProjectID})
	wantCode(t, "A QuotaAllowanceService.List(B's project)", err, codes.PermissionDenied)
	_, err = svc(a).GetByName(ctx, &quotaspb.GetByNameRequest{ParentId: b.ProjectID, Name: quota.VPCNetworkCount, Region: region})
	wantCode(t, "A QuotaAllowanceService.GetByName(B's project)", err, codes.NotFound)
	if _, err := svc(b).List(ctx, &quotaspb.ListQuotaAllowancesRequest{ParentId: b.ProjectID}); err != nil {
		t.Errorf("B List(own project) = %v", err)
	}
}

// TestAuditEvents: a tenant's audit log is its own.
func TestAuditEvents(t *testing.T) {
	t.Parallel()
	inst := startMocker(t)
	a, b := twoSandboxes(t, inst)
	ctx := t.Context()
	events := func(s sandbox) auditsvc.AuditEventService { return auditsvc.NewAuditEventService(s.SDK) }
	req := func(parent string) *auditv2pb.ListAuditEventRequest {
		now := clock.Real{}.Now()
		return &auditv2pb.ListAuditEventRequest{
			ParentId: parent, Region: region, PageSize: 500,
			Start: timestamppb.New(now.Add(-time.Hour)), End: timestamppb.New(now.Add(time.Hour)),
		}
	}

	// Both tenants are active.
	for _, s := range []sandbox{a, b} {
		if _, err := newServiceAccount(ctx, s.SDK, s.ProjectID, "audited"); err != nil {
			t.Fatalf("create service account in %s: %v", s.ProjectID, err)
		}
	}

	_, err := events(a).List(ctx, req(b.TenantID))
	wantCode(t, "A AuditEventService.List(B's tenant)", err, codes.PermissionDenied)
	_, err = auditsvc.NewAuditEventExportService(a.SDK).List(ctx, &auditv2pb.ListRequest{ParentId: b.TenantID, Region: "eu-north1"})
	wantCode(t, "A AuditEventExportService.List(B's tenant)", err, codes.PermissionDenied)

	var items []*auditv2pb.AuditEvent
	for range 100 {
		resp, err := events(a).List(ctx, req(a.TenantID))
		if err != nil {
			t.Fatalf("A List(A's tenant) = %v", err)
		}
		if items = resp.GetItems(); len(items) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond) //nolint:forbidigo // polling for asynchronously recorded audit events from a test
	}
	if len(items) == 0 {
		t.Fatalf("A List(A's tenant) has no events after A created a service account")
	}
	for _, ev := range items {
		var hierarchy []string
		for _, h := range ev.GetResource().GetHierarchy() {
			hierarchy = append(hierarchy, h.GetId())
		}
		if slices.Contains(hierarchy, b.TenantID) || slices.Contains(hierarchy, b.ProjectID) {
			t.Errorf("A's audit event %s has hierarchy %v mentioning B", ev.GetId(), hierarchy)
		}
	}
}
