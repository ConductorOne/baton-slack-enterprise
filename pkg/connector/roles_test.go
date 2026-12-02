package connector

import (
	"context"
	"errors"
	"fmt"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/uhttp"
	enterprise "github.com/conductorone/baton-slack-enterprise/pkg/connector/client"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type roleServiceCalls struct {
	lookups  int
	setRoles []string
	removes  int
}

func newTestWorkspaceRoleBuilder(
	t *testing.T,
	current *enterprise.WorkspaceUserRole,
	lookupErr error,
	setErr error,
) (*workspaceRoleType, *roleServiceCalls) {
	t.Helper()
	calls := &roleServiceCalls{}
	builder := workspaceRoleBuilder(&slack.Client{}, "test-enterprise", &enterprise.Client{})
	builder.enterpriseService = &enterprise.MockSlackEnterpriseService{
		GetWorkspaceUserRoleFunc: func(
			_ context.Context,
			teamID, userID string,
			filter *enterprise.WorkspaceUserFilter,
		) (*enterprise.WorkspaceUserRole, *v2.RateLimitDescription, error) {
			assert.Equal(t, testTeamResID, teamID)
			assert.Equal(t, testUserResID, userID)
			assert.Equal(t, &enterprise.WorkspaceUserFilter{AdminsOnly: true, OwnersOnly: true}, filter)
			calls.lookups++
			return current, nil, lookupErr
		},
		SetWorkspaceRoleFunc: func(_ context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error) {
			assert.Equal(t, testTeamResID, teamID)
			assert.Equal(t, testUserResID, userID)
			calls.setRoles = append(calls.setRoles, roleID)
			return nil, setErr
		},
		RemoveUserFunc: func(_ context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
			assert.Equal(t, testTeamResID, teamID)
			assert.Equal(t, testUserResID, userID)
			calls.removes++
			return nil, nil
		},
	}
	return builder, calls
}

func workspaceRoleGrant(role string) *v2.Grant {
	roleResID := fmt.Sprintf("%s:%s", testTeamResID, role)
	return &v2.Grant{
		Id: fmt.Sprintf("%s:%s:%s:%s:%s", resourceTypeWorkspaceRole.Id, roleResID, RoleAssignmentEntitlement, resourceTypeUser.Id, testUserResID),
		Principal: &v2.Resource{
			Id: &v2.ResourceId{ResourceType: resourceTypeUser.Id, Resource: testUserResID},
		},
		Entitlement: &v2.Entitlement{
			Resource: &v2.Resource{
				Id: &v2.ResourceId{ResourceType: resourceTypeWorkspaceRole.Id, Resource: roleResID},
			},
		},
	}
}

var (
	roleNotAdminOrOwner = &enterprise.WorkspaceUserRole{}
	roleAdmin           = &enterprise.WorkspaceUserRole{Found: true, IsAdmin: true}
	roleOwner           = &enterprise.WorkspaceUserRole{Found: true, IsOwner: true, IsAdmin: true}
	rolePrimaryOwner    = &enterprise.WorkspaceUserRole{Found: true, IsPrimaryOwner: true, IsOwner: true, IsAdmin: true}
)

func TestWorkspaceRoleRevokeAdminOrOwner(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name           string
		role           string
		current        *enterprise.WorkspaceUserRole
		wantCode       codes.Code
		wantErrContain string
		wantSetRoles   []string
		wantRevoked    bool
	}{
		{
			name: "admin: owner is refused", role: AdminRoleID, current: roleOwner,
			wantCode: codes.FailedPrecondition, wantErrContain: "Admin role is part of Owner",
		},
		{
			name: "admin: primary owner is refused", role: AdminRoleID, current: rolePrimaryOwner,
			wantCode: codes.FailedPrecondition, wantErrContain: "Primary Owner",
		},
		{name: "admin: admin is set to regular", role: AdminRoleID, current: roleAdmin, wantSetRoles: []string{RegularRoleID}},
		{name: "admin: regular user or non-member is already revoked", role: AdminRoleID, current: roleNotAdminOrOwner, wantRevoked: true},
		{
			name: "owner: primary owner is refused", role: OwnerRoleID, current: rolePrimaryOwner,
			wantCode: codes.FailedPrecondition, wantErrContain: "Primary Owner",
		},
		{name: "owner: owner is moved to admin", role: OwnerRoleID, current: roleOwner, wantSetRoles: []string{AdminRoleID}},
		{name: "owner: admin is already revoked", role: OwnerRoleID, current: roleAdmin, wantRevoked: true},
		{name: "owner: regular user or non-member is never promoted", role: OwnerRoleID, current: roleNotAdminOrOwner, wantRevoked: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder, calls := newTestWorkspaceRoleBuilder(t, tt.current, nil, nil)

			annos, err := builder.Revoke(ctx, workspaceRoleGrant(tt.role))

			assert.Equal(t, 1, calls.lookups)
			assert.Equal(t, tt.wantSetRoles, calls.setRoles)
			assert.Zero(t, calls.removes)
			if tt.wantCode != codes.OK {
				require.Error(t, err)
				assert.Equal(t, tt.wantCode, status.Code(err))
				assert.Contains(t, err.Error(), tt.wantErrContain)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantRevoked, annos.Contains(&v2.GrantAlreadyRevoked{}))
		})
	}
}

func TestWorkspaceRoleRevokeErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("lookup error is returned and nothing is written", func(t *testing.T) {
		builder, calls := newTestWorkspaceRoleBuilder(t, nil, errors.New("boom"), nil)

		_, err := builder.Revoke(ctx, workspaceRoleGrant(OwnerRoleID))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "boom")
		assert.Empty(t, calls.setRoles)
	})

	t.Run("not found on set is already revoked", func(t *testing.T) {
		builder, calls := newTestWorkspaceRoleBuilder(t, roleOwner, nil, status.Error(codes.NotFound, "user_not_found"))

		annos, err := builder.Revoke(ctx, workspaceRoleGrant(OwnerRoleID))

		require.NoError(t, err)
		assert.True(t, annos.Contains(&v2.GrantAlreadyRevoked{}))
		assert.Equal(t, []string{AdminRoleID}, calls.setRoles)
	})

	t.Run("other set error is returned", func(t *testing.T) {
		builder, _ := newTestWorkspaceRoleBuilder(t, roleAdmin, nil, errors.New("invalid_role_for_user"))

		_, err := builder.Revoke(ctx, workspaceRoleGrant(AdminRoleID))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid_role_for_user")
	})
}

func TestWorkspaceRoleRevokeMember(t *testing.T) {
	builder, calls := newTestWorkspaceRoleBuilder(t, nil, nil, nil)

	_, err := builder.Revoke(context.Background(), workspaceRoleGrant(MemberRoleID))

	require.NoError(t, err)
	assert.Equal(t, 1, calls.removes)
	assert.Zero(t, calls.lookups)
	assert.Empty(t, calls.setRoles)
}

func TestWorkspaceRoleRevokeMemberNotFound(t *testing.T) {
	builder, _ := newTestWorkspaceRoleBuilder(t, nil, nil, nil)
	builder.enterpriseService.(*enterprise.MockSlackEnterpriseService).RemoveUserFunc = func(
		_ context.Context, _, _ string,
	) (*v2.RateLimitDescription, error) {
		return nil, fmt.Errorf("wrapped: %w", uhttp.WrapErrors(codes.NotFound, "not found", errors.New("user_not_found")))
	}

	annos, err := builder.Revoke(context.Background(), workspaceRoleGrant(MemberRoleID))

	require.NoError(t, err)
	assert.True(t, annos.Contains(&v2.GrantAlreadyRevoked{}))
}

func TestWorkspaceRoleRevokeUnsupported(t *testing.T) {
	unsupported := []string{
		PrimaryOwnerRoleID,
		MultiChannelGuestRoleID,
		SingleChannelGuestRoleID,
		InvitedMemberRoleID,
		BotRoleID,
	}

	for _, role := range unsupported {
		t.Run(role, func(t *testing.T) {
			builder, calls := newTestWorkspaceRoleBuilder(t, nil, nil, nil)

			annos, err := builder.Revoke(context.Background(), workspaceRoleGrant(role))

			require.Error(t, err)
			assert.Equal(t, codes.Unimplemented, status.Code(err))
			assert.Contains(t, err.Error(), role)
			assert.False(t, annos.Contains(&v2.GrantAlreadyRevoked{}))
			assert.Zero(t, calls.lookups)
			assert.Empty(t, calls.setRoles)
			assert.Zero(t, calls.removes)
		})
	}
}
