package domain_test

import (
	"strings"
	"testing"
	"time"

	commonpb "github.com/nebius/gosdk/proto/nebius/common/v1"
	iampb "github.com/nebius/gosdk/proto/nebius/iam/v1"

	"github.com/kfirgollan/NebiusMocker/pkg/authz"
	"github.com/kfirgollan/NebiusMocker/pkg/clock"
	"github.com/kfirgollan/NebiusMocker/pkg/errs"
	"github.com/kfirgollan/NebiusMocker/services/iam/domain"
)

const (
	userID  = "tenantuseraccount-e00test0000000000001"
	userID2 = "tenantuseraccount-e00test0000000000002"
	saID    = "serviceaccount-e00test00000000000001"
)

type accessFixture struct {
	groups      *fakeGroups
	memberships *fakeMemberships
	permits     *fakePermits
	users       *fakeTUAs
	sas         *fakeSAs
	invites     *fakeInvitations
	dir         *domain.MemberDirectory
	members     *domain.MembershipService
	grants      *domain.PermitService
	clk         *clock.Manual
	groupID     string
	hier        tenantMap
}

func newAccess(t *testing.T) *accessFixture {
	t.Helper()
	f := &accessFixture{
		groups:      &fakeGroups{byID: map[string]*iampb.Group{}},
		memberships: newFakeMemberships(),
		permits:     newFakePermits(),
		users:       newFakeTUAs(),
		sas:         &fakeSAs{},
		invites:     newFakeInvitations(),
		clk:         clock.NewManual(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		groupID:     "group-e00test0000000000001",
		hier:        tenantMap{roots: map[string]string{}},
	}
	f.groups.byID[f.groupID] = &iampb.Group{Metadata: &commonpb.ResourceMetadata{Id: f.groupID, ParentId: tenantID, Name: "g"}}
	ids := &seqIDs{}
	var err error
	for _, id := range []string{userID, userID2} {
		if err := domain.SeedTenantUserAccount(t.Context(), f.users, f.clk, tenantID, id); err != nil {
			t.Fatal(err)
		}
	}
	if f.dir, err = domain.NewMemberDirectory(f.users, f.users, f.invites, f.sas, f.hier, f.clk); err != nil {
		t.Fatal(err)
	}
	if f.members, err = domain.NewMembershipService(f.memberships, f.groups, f.dir, inlineOps{}, ids, f.clk); err != nil {
		t.Fatal(err)
	}
	f.grants, err = domain.NewPermitService(domain.PermitDeps{
		Permits: f.permits, Groups: f.groups, Roles: authz.DefaultCatalog(), Ops: inlineOps{}, IDs: ids, Clock: f.clk,
		Hierarchy: fakeHierarchy{known: map[string]bool{tenantID: true, f.groupID: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *accessFixture) addMember(t *testing.T, member string, revokeAfterHours int64) error {
	t.Helper()
	_, err := f.members.Create(t.Context(), domain.CreateMembershipCmd{
		Metadata:         &commonpb.ResourceMetadata{ParentId: f.groupID},
		Spec:             &iampb.GroupMembershipSpec{MemberId: member},
		RevokeAfterHours: revokeAfterHours,
	})
	return err
}

func (f *accessFixture) grant(t *testing.T, resourceID, role string) error {
	t.Helper()
	_, err := f.grants.Create(t.Context(), domain.CreatePermitCmd{
		Metadata: &commonpb.ResourceMetadata{ParentId: f.groupID},
		Spec:     &iampb.AccessPermitSpec{ResourceId: resourceID, Role: role},
	})
	return err
}

func TestMembershipValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		member string
		want   errs.Kind
	}{
		{"user account", userID, errs.KindUnknown},
		{"service account", saID, errs.KindUnknown},
		{"empty", "", errs.KindBadRequest},
		{"not a NID", "bob", errs.KindBadRequest},
		{"wrong kind", "group-e00test0000000000009", errs.KindBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAccess(t)
			if got := errs.KindOf(f.addMember(t, tt.member, 0)); got != tt.want {
				t.Fatalf("kind = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPermitValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, resource, role string
		want                 errs.Kind
	}{
		{"tenant editor", tenantID, authz.RoleEditor, errs.KindUnknown},
		{"unknown role", tenantID, "superuser", errs.KindBadRequest},
		{"unknown resource", "group-e00test0000000000099", authz.RoleViewer, errs.KindNotFound},
		{"no resource", "", authz.RoleViewer, errs.KindBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAccess(t)
			if got := errs.KindOf(f.grant(t, tt.resource, tt.role)); got != tt.want {
				t.Fatalf("kind = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBindingsRolesOn(t *testing.T) {
	t.Parallel()
	f := newAccess(t)
	if err := f.addMember(t, userID, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.addMember(t, saID, 1); err != nil { // revoked after one hour
		t.Fatal(err)
	}
	if err := f.grant(t, tenantID, authz.RoleEditor); err != nil {
		t.Fatal(err)
	}
	b := domain.NewBindings(f.memberships, f.permits, f.users, f.clk)

	roles, err := b.RolesOn(t.Context(), userID, tenantID)
	if err != nil || len(roles) != 1 || roles[0] != authz.RoleEditor {
		t.Fatalf("user roles on tenant = %v, %v; want [editor]", roles, err)
	}
	if roles, _ := b.RolesOn(t.Context(), userID, f.groupID); len(roles) != 0 {
		t.Errorf("roles on the group itself = %v, want none (inheritance is the engine's job)", roles)
	}
	if roles, _ := b.RolesOn(t.Context(), saID, tenantID); len(roles) != 1 {
		t.Errorf("SA roles before revoke_at = %v, want [editor]", roles)
	}
	f.clk.Advance(2 * time.Hour)
	if roles, _ := b.RolesOn(t.Context(), saID, tenantID); len(roles) != 0 {
		t.Errorf("SA roles after revoke_at = %v, want none", roles)
	}
}

func TestGroupDeleteCascades(t *testing.T) {
	t.Parallel()
	f := newAccess(t)
	if err := f.addMember(t, userID, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.grant(t, tenantID, authz.RoleViewer); err != nil {
		t.Fatal(err)
	}
	svc, err := domain.NewGroupService(domain.GroupDeps{
		Groups: f.groups, Tenants: fakeTenants{}, Memberships: f.memberships, Permits: f.permits,
		Ops: inlineOps{}, IDs: &seqIDs{}, Clock: f.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	g, err := svc.Get(t.Context(), f.groupID)
	if err != nil || g.GetStatus().GetMembersCount() != 1 || g.GetStatus().GetTenantUserAccountsCount() != 1 {
		t.Fatalf("group status = %v, %v; want 1 user member", g.GetStatus(), err)
	}
	if _, err := svc.Delete(t.Context(), f.groupID, nil); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(f.memberships.items) != 0 || len(f.permits.items) != 0 {
		t.Fatalf("children survived group delete: %d memberships, %d permits", len(f.memberships.items), len(f.permits.items))
	}
}

func TestMembershipRejectsForeignTenantServiceAccount(t *testing.T) {
	t.Parallel()
	f := newAccess(t)
	f.sas.items = append(f.sas.items, &iampb.ServiceAccount{Metadata: &commonpb.ResourceMetadata{Id: saID, ParentId: "project-e00other", Name: "foreign"}})
	f.hier.roots[saID] = otherTenantID
	err := f.addMember(t, saID, 0)
	if errs.KindOf(err) != errs.KindNotFound {
		t.Fatalf("foreign service account: kind %v, want NotFound (%v)", errs.KindOf(err), err)
	}
	if strings.Contains(err.Error(), otherTenantID) || strings.Contains(err.Error(), "project-e00other") {
		t.Fatalf("error leaks the other tenant: %v", err)
	}
	// Same tenant: accepted, and its status is readable.
	f.hier.roots[saID] = tenantID
	if err := f.addMember(t, saID, 0); err != nil {
		t.Fatalf("same-tenant service account: %v", err)
	}
}

func TestMembershipStatusHidesForeignServiceAccount(t *testing.T) {
	t.Parallel()
	f := newAccess(t)
	f.sas.items = append(f.sas.items, &iampb.ServiceAccount{
		Metadata: &commonpb.ResourceMetadata{Id: saID, ParentId: projectID, Name: "sa"}, Status: &iampb.ServiceAccountStatus{Active: true},
	})
	if err := f.addMember(t, saID, 0); err != nil {
		t.Fatal(err)
	}
	page, err := f.members.ListMembers(t.Context(), f.groupID, 10, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].GetStatus().GetServiceAccountStatus() == nil {
		t.Fatalf("same-tenant status = %v, %v", page.Items, err)
	}
	f.hier.roots[saID] = otherTenantID
	page, err = f.members.ListMembers(t.Context(), f.groupID, 10, "")
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("list = %v, %v", page.Items, err)
	}
	if page.Items[0].GetStatus().GetServiceAccountStatus() != nil {
		t.Fatal("status of a foreign-tenant service account is exposed")
	}
}
