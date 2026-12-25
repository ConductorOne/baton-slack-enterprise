package connector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	resources "github.com/conductorone/baton-sdk/pkg/types/resource"
	"github.com/conductorone/baton-sdk/pkg/uhttp"
	enterprise "github.com/conductorone/baton-slack-enterprise/pkg/connector/client"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newTestExclusiveRoleBuilder(
	t *testing.T,
	current *enterprise.WorkspaceUserRole,
	lookupErr error,
	setErr error,
) (*workspaceRoleType, *roleServiceCalls) {
	t.Helper()
	builder, calls := newTestWorkspaceRoleBuilder(t, current, lookupErr, setErr)
	builder.exclusiveWorkspaceRoles = true
	return builder, calls
}

func workspaceRoleEntitlement(role string) *v2.Entitlement {
	ent := workspaceRoleGrant(role).Entitlement
	ent.Id = fmt.Sprintf("%s:%s:%s", resourceTypeWorkspaceRole.Id, ent.Resource.Id.Resource, RoleAssignmentEntitlement)
	return ent
}

func grantPrincipal() *v2.Resource {
	return &v2.Resource{Id: &v2.ResourceId{ResourceType: resourceTypeUser.Id, Resource: testUserResID}}
}

func TestWorkspaceRoleIDs(t *testing.T) {
	tests := []struct {
		name          string
		user          enterprise.User
		wantLegacy    []string
		wantExclusive []string
	}{
		{
			name:          "primary owner",
			user:          enterprise.User{IsPrimaryOwner: true, IsOwner: true, IsAdmin: true},
			wantLegacy:    []string{PrimaryOwnerRoleID, OwnerRoleID, AdminRoleID, MemberRoleID},
			wantExclusive: []string{PrimaryOwnerRoleID},
		},
		{
			name:          "owner",
			user:          enterprise.User{IsOwner: true, IsAdmin: true},
			wantLegacy:    []string{OwnerRoleID, AdminRoleID, MemberRoleID},
			wantExclusive: []string{OwnerRoleID},
		},
		{
			name:          "admin",
			user:          enterprise.User{IsAdmin: true},
			wantLegacy:    []string{AdminRoleID, MemberRoleID},
			wantExclusive: []string{AdminRoleID},
		},
		{
			name:          "regular member",
			user:          enterprise.User{},
			wantLegacy:    []string{MemberRoleID},
			wantExclusive: []string{MemberRoleID},
		},
		{
			name:          "multi channel guest",
			user:          enterprise.User{IsRestricted: true},
			wantLegacy:    []string{MultiChannelGuestRoleID},
			wantExclusive: []string{MultiChannelGuestRoleID},
		},
		{
			name:          "single channel guest",
			user:          enterprise.User{IsRestricted: true, IsUltraRestricted: true},
			wantLegacy:    []string{SingleChannelGuestRoleID},
			wantExclusive: []string{SingleChannelGuestRoleID},
		},
		{
			name:          "invited member",
			user:          enterprise.User{IsInvitedUser: true},
			wantLegacy:    []string{InvitedMemberRoleID},
			wantExclusive: []string{InvitedMemberRoleID},
		},
		{
			name:          "bot",
			user:          enterprise.User{IsBot: true},
			wantLegacy:    []string{BotRoleID},
			wantExclusive: []string{BotRoleID},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantLegacy, workspaceRoleIDs(tt.user, false))
			assert.Equal(t, tt.wantExclusive, workspaceRoleIDs(tt.user, true))
		})
	}
}

const ownerUsersResponse = `{
  "ok": true,
  "members": [
    {"id": "test-user", "team_id": "test-team", "is_owner": true, "is_admin": true}
  ]
}`

func TestWorkspaceGrants_ExclusiveRoles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(ownerUsersResponse))
	}))
	t.Cleanup(srv.Close)

	c, err := enterprise.NewClient(srv.Client(), "token", "bot-token", "test-enterprise", false, srv.URL)
	require.NoError(t, err)
	res, err := resources.NewResource("acme", resourceTypeWorkspace, testTeamResID)
	require.NoError(t, err)

	for _, tc := range []struct {
		name      string
		exclusive bool
		wantRoles []string
	}{
		{"legacy", false, []string{OwnerRoleID, AdminRoleID, MemberRoleID}},
		{"exclusive", true, []string{OwnerRoleID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := workspaceBuilder(&slack.Client{}, "test-enterprise", c, false, true, tc.exclusive, false)

			grants, _, err := b.Grants(context.Background(), res, resources.SyncOpAttrs{})
			require.NoError(t, err)

			var gotIDs, wantIDs []string
			for _, g := range grants {
				if g.GetEntitlement().GetResource().GetId().GetResourceType() == resourceTypeWorkspaceRole.Id {
					gotIDs = append(gotIDs, g.GetId())
				}
			}
			for _, role := range tc.wantRoles {
				wantIDs = append(wantIDs, workspaceRoleGrant(role).Id)
			}
			// Grant reports replaced grants with workspaceRoleGrant IDs, so they must match what sync emits.
			assert.Equal(t, wantIDs, gotIDs)
		})
	}
}

func TestWorkspaceRoleEntitlementExclusionGroup(t *testing.T) {
	workspaceID := &v2.ResourceId{ResourceType: resourceTypeWorkspace.Id, Resource: testTeamResID}
	wantOrder := map[string]uint32{
		PrimaryOwnerRoleID: 4,
		OwnerRoleID:        3,
		AdminRoleID:        2,
		MemberRoleID:       1,
	}

	for roleID := range roles {
		t.Run(roleID, func(t *testing.T) {
			rr, err := roleResource(context.Background(), roleID, workspaceID)
			require.NoError(t, err)

			for _, exclusive := range []bool{false, true} {
				b, _ := newTestWorkspaceRoleBuilder(t, nil, nil, nil)
				b.exclusiveWorkspaceRoles = exclusive

				ent := b.roleEntitlement(rr, "Acme")

				group := &v2.EntitlementExclusionGroup{}
				found := false
				for _, a := range ent.GetAnnotations() {
					if a.MessageIs(group) {
						require.NoError(t, a.UnmarshalTo(group))
						found = true
					}
				}

				order, inGroup := wantOrder[roleID]
				if !exclusive || !inGroup {
					assert.False(t, found)
					continue
				}
				require.True(t, found)
				assert.Equal(t, "workspace-role-"+testTeamResID, group.GetExclusionGroupId())
				assert.Equal(t, order, group.GetOrder())
				assert.False(t, group.GetIsDefault())
			}
		})
	}
}

func TestWorkspaceRoleGrantExclusive(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name         string
		role         string
		current      *enterprise.WorkspaceUserRole
		wantSetRoles []string
		wantReplaced []string
		wantExists   bool
	}{
		{name: "member to admin", role: AdminRoleID, current: roleNotAdminOrOwner, wantSetRoles: []string{AdminRoleID}, wantReplaced: []string{MemberRoleID}},
		{name: "member to owner", role: OwnerRoleID, current: roleNotAdminOrOwner, wantSetRoles: []string{OwnerRoleID}, wantReplaced: []string{MemberRoleID}},
		{name: "admin to owner", role: OwnerRoleID, current: roleAdmin, wantSetRoles: []string{OwnerRoleID}, wantReplaced: []string{AdminRoleID}},
		{name: "owner to admin", role: AdminRoleID, current: roleOwner, wantSetRoles: []string{AdminRoleID}, wantReplaced: []string{OwnerRoleID}},
		{name: "owner to member", role: MemberRoleID, current: roleOwner, wantSetRoles: []string{MemberRoleID}, wantReplaced: []string{OwnerRoleID}},
		{name: "admin to member", role: MemberRoleID, current: roleAdmin, wantSetRoles: []string{MemberRoleID}, wantReplaced: []string{AdminRoleID}},
		{name: "member on non admin/owner replaces nothing", role: MemberRoleID, current: roleNotAdminOrOwner, wantSetRoles: []string{MemberRoleID}},
		{name: "owner already held", role: OwnerRoleID, current: roleOwner, wantExists: true},
		{name: "admin already held", role: AdminRoleID, current: roleAdmin, wantExists: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder, calls := newTestExclusiveRoleBuilder(t, tt.current, nil, nil)

			grants, annos, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(tt.role))
			require.NoError(t, err)
			require.Len(t, grants, 1)
			assert.Equal(t, workspaceRoleGrant(tt.role).Id, grants[0].GetId())

			assert.Equal(t, 1, calls.lookups)
			assert.Equal(t, tt.wantSetRoles, calls.setRoles)
			assert.Equal(t, tt.wantExists, annos.Contains(&v2.GrantAlreadyExists{}))

			var gotIDs, wantIDs []string
			for _, a := range annos {
				r := &v2.GrantReplaced{}
				if a.MessageIs(r) {
					require.NoError(t, a.UnmarshalTo(r))
					gotIDs = append(gotIDs, r.GetReplacedGrantId())
				}
			}
			for _, role := range tt.wantReplaced {
				wantIDs = append(wantIDs, workspaceRoleGrant(role).Id)
			}
			assert.Equal(t, wantIDs, gotIDs)
		})
	}
}

func TestWorkspaceRoleGrantExclusiveErrors(t *testing.T) {
	ctx := context.Background()

	for _, role := range []string{OwnerRoleID, AdminRoleID, MemberRoleID} {
		t.Run(fmt.Sprintf("primary owner refused for %s", role), func(t *testing.T) {
			builder, calls := newTestExclusiveRoleBuilder(t, rolePrimaryOwner, nil, nil)

			_, _, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(role))

			require.Error(t, err)
			assert.Equal(t, codes.FailedPrecondition, status.Code(err))
			assert.Empty(t, calls.setRoles)
		})
	}

	t.Run("lookup error is returned and nothing is written", func(t *testing.T) {
		builder, calls := newTestExclusiveRoleBuilder(t, nil, errors.New("boom"), nil)

		_, _, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(AdminRoleID))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "boom")
		assert.Empty(t, calls.setRoles)
	})

	t.Run("user not found is a failed precondition", func(t *testing.T) {
		setErr := uhttp.WrapErrors(codes.NotFound, "not found", errors.New("user_not_found"))
		builder, _ := newTestExclusiveRoleBuilder(t, roleNotAdminOrOwner, nil, setErr)

		grants, annos, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(OwnerRoleID))

		require.Error(t, err)
		assert.Empty(t, grants)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.False(t, annos.Contains(&v2.GrantReplaced{}))
	})

	t.Run("slack refusal keeps its code and reason", func(t *testing.T) {
		setErr := uhttp.WrapErrors(codes.FailedPrecondition, "Slack API error: user_must_be_in_workspace", errors.New("user_must_be_in_workspace"))
		builder, _ := newTestExclusiveRoleBuilder(t, roleNotAdminOrOwner, nil, setErr)

		grants, annos, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(OwnerRoleID))

		require.Error(t, err)
		assert.Empty(t, grants)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Contains(t, err.Error(), "user_must_be_in_workspace")
		assert.False(t, annos.Contains(&v2.GrantReplaced{}))
	})

	t.Run("member on org admin points to the org level", func(t *testing.T) {
		setErr := uhttp.WrapErrors(
			codes.FailedPrecondition,
			"Slack API error: "+enterprise.SlackErrOrgAdminToRegular,
			errors.New(enterprise.SlackErrOrgAdminToRegular),
		)
		builder, _ := newTestExclusiveRoleBuilder(t, roleAdmin, nil, setErr)

		grants, annos, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(MemberRoleID))

		require.Error(t, err)
		assert.Empty(t, grants)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Contains(t, err.Error(), "change their role at the org level")
		assert.False(t, annos.Contains(&v2.GrantReplaced{}))
	})
}

func TestWorkspaceRoleRevokeExclusive(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name         string
		role         string
		current      *enterprise.WorkspaceUserRole
		wantCode     codes.Code
		wantSetRoles []string
		wantRevoked  bool
	}{
		{name: "owner: owner is set to regular", role: OwnerRoleID, current: roleOwner, wantSetRoles: []string{RegularRoleID}},
		{name: "owner: admin is already revoked", role: OwnerRoleID, current: roleAdmin, wantRevoked: true},
		{name: "owner: regular user is already revoked", role: OwnerRoleID, current: roleNotAdminOrOwner, wantRevoked: true},
		{name: "owner: primary owner is refused", role: OwnerRoleID, current: rolePrimaryOwner, wantCode: codes.FailedPrecondition},
		{name: "admin: admin is set to regular", role: AdminRoleID, current: roleAdmin, wantSetRoles: []string{RegularRoleID}},
		{name: "admin: owner is already revoked", role: AdminRoleID, current: roleOwner, wantRevoked: true},
		{name: "admin: regular user is already revoked", role: AdminRoleID, current: roleNotAdminOrOwner, wantRevoked: true},
		{name: "admin: primary owner is refused", role: AdminRoleID, current: rolePrimaryOwner, wantCode: codes.FailedPrecondition},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder, calls := newTestExclusiveRoleBuilder(t, tt.current, nil, nil)

			annos, err := builder.Revoke(ctx, workspaceRoleGrant(tt.role))

			assert.Equal(t, 1, calls.lookups)
			assert.Equal(t, tt.wantSetRoles, calls.setRoles)
			assert.Zero(t, calls.removes)
			if tt.wantCode != codes.OK {
				require.Error(t, err)
				assert.Equal(t, tt.wantCode, status.Code(err))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantRevoked, annos.Contains(&v2.GrantAlreadyRevoked{}))
		})
	}
}

func TestWorkspaceRoleRevokeExclusiveErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("lookup error is returned and nothing is written", func(t *testing.T) {
		builder, calls := newTestExclusiveRoleBuilder(t, nil, errors.New("boom"), nil)

		_, err := builder.Revoke(ctx, workspaceRoleGrant(OwnerRoleID))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "boom")
		assert.Empty(t, calls.setRoles)
	})

	t.Run("not found on set is already revoked", func(t *testing.T) {
		builder, _ := newTestExclusiveRoleBuilder(t, roleOwner, nil, status.Error(codes.NotFound, "user_not_found"))

		annos, err := builder.Revoke(ctx, workspaceRoleGrant(OwnerRoleID))

		require.NoError(t, err)
		assert.True(t, annos.Contains(&v2.GrantAlreadyRevoked{}))
	})

	t.Run("org admin points to the org level", func(t *testing.T) {
		setErr := uhttp.WrapErrors(
			codes.FailedPrecondition,
			"Slack API error: "+enterprise.SlackErrOrgAdminToRegular,
			errors.New(enterprise.SlackErrOrgAdminToRegular),
		)
		builder, _ := newTestExclusiveRoleBuilder(t, roleAdmin, nil, setErr)

		_, err := builder.Revoke(ctx, workspaceRoleGrant(AdminRoleID))

		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Contains(t, err.Error(), "change their role at the org level")
	})
}
