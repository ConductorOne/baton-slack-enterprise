package connector

import (
	"context"
	"errors"
	"fmt"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/connectorbuilder"
	resources "github.com/conductorone/baton-sdk/pkg/types/resource"
	"github.com/conductorone/baton-sdk/pkg/types/sessions"
	enterprise "github.com/conductorone/baton-slack-enterprise/pkg/connector/client"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The SDK silently wraps V1 provisioners and drops their grants, so keep this on the V2 interface.
var _ connectorbuilder.ResourceProvisionerV2 = (*workspaceRoleType)(nil)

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
	builder := workspaceRoleBuilder(&slack.Client{}, "test-enterprise", &enterprise.Client{}, false)
	builder.enterpriseService = &enterprise.MockSlackEnterpriseService{
		GetWorkspaceUserRoleFunc: func(
			_ context.Context,
			teamID, userID string,
		) (*enterprise.WorkspaceUserRole, *v2.RateLimitDescription, error) {
			assert.Equal(t, testTeamResID, teamID)
			assert.Equal(t, testUserResID, userID)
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

// With exclusive roles off, Revoke keeps its original behavior: no role lookup, Owner and Admin go to regular.
func TestWorkspaceRoleRevokeLegacy(t *testing.T) {
	ctx := context.Background()

	for _, role := range []string{OwnerRoleID, AdminRoleID} {
		t.Run(role, func(t *testing.T) {
			builder, calls := newTestWorkspaceRoleBuilder(t, nil, nil, nil)

			_, err := builder.Revoke(ctx, workspaceRoleGrant(role))

			require.NoError(t, err)
			assert.Zero(t, calls.lookups)
			assert.Equal(t, []string{RegularRoleID}, calls.setRoles)
			assert.Zero(t, calls.removes)
		})
	}

	t.Run("member removes the user from the workspace", func(t *testing.T) {
		builder, calls := newTestWorkspaceRoleBuilder(t, nil, nil, nil)

		_, err := builder.Revoke(ctx, workspaceRoleGrant(MemberRoleID))

		require.NoError(t, err)
		assert.Equal(t, 1, calls.removes)
		assert.Empty(t, calls.setRoles)
	})

	t.Run("not found is already revoked", func(t *testing.T) {
		builder, _ := newTestWorkspaceRoleBuilder(t, nil, nil, status.Error(codes.NotFound, "user_not_found"))

		annos, err := builder.Revoke(ctx, workspaceRoleGrant(AdminRoleID))

		require.NoError(t, err)
		assert.True(t, annos.Contains(&v2.GrantAlreadyRevoked{}))
	})

	t.Run("other errors are returned", func(t *testing.T) {
		builder, _ := newTestWorkspaceRoleBuilder(t, nil, nil, errors.New("invalid_role_for_user"))

		_, err := builder.Revoke(ctx, workspaceRoleGrant(OwnerRoleID))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid_role_for_user")
	})
}

// A role Slack can't revoke must fail, never report success without a call.
func TestWorkspaceRoleRevokeUnsupportedRoles(t *testing.T) {
	for _, exclusive := range []bool{false, true} {
		for _, role := range []string{PrimaryOwnerRoleID, MultiChannelGuestRoleID, SingleChannelGuestRoleID, InvitedMemberRoleID, BotRoleID} {
			t.Run(fmt.Sprintf("%s exclusive=%t", role, exclusive), func(t *testing.T) {
				builder, calls := newTestWorkspaceRoleBuilder(t, nil, nil, nil)
				builder.exclusiveWorkspaceRoles = exclusive

				annos, err := builder.Revoke(context.Background(), workspaceRoleGrant(role))

				require.Equal(t, codes.FailedPrecondition, status.Code(err))
				assert.False(t, annos.Contains(&v2.GrantAlreadyRevoked{}))
				assert.Equal(t, roleServiceCalls{}, *calls)
			})
		}
	}
}

// With exclusive roles off, Grant sets the requested role directly, without a role lookup.
func TestWorkspaceRoleGrantLegacy(t *testing.T) {
	ctx := context.Background()

	for _, role := range []string{OwnerRoleID, AdminRoleID, MemberRoleID} {
		t.Run(role, func(t *testing.T) {
			builder, calls := newTestWorkspaceRoleBuilder(t, nil, nil, nil)

			grants, _, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(role))

			require.NoError(t, err)
			assert.Empty(t, grants)
			assert.Zero(t, calls.lookups)
			assert.Equal(t, []string{role}, calls.setRoles)
		})
	}

	t.Run("slack errors are returned with the connector prefix", func(t *testing.T) {
		builder, _ := newTestWorkspaceRoleBuilder(t, nil, nil, errors.New("invalid_role_for_user"))

		_, _, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(AdminRoleID))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "baton-slack-enterprise:")
		assert.Contains(t, err.Error(), "invalid_role_for_user")
	})
}

// Slack has no API to assign the Primary Owner role, so Grant refuses it before calling Slack in both modes.
func TestWorkspaceRoleGrantPrimaryOwnerRefused(t *testing.T) {
	ctx := context.Background()

	for _, exclusive := range []bool{false, true} {
		t.Run(fmt.Sprintf("exclusive=%t", exclusive), func(t *testing.T) {
			builder, calls := newTestWorkspaceRoleBuilder(t, nil, nil, nil)
			builder.exclusiveWorkspaceRoles = exclusive

			grants, _, err := builder.Grant(ctx, grantPrincipal(), workspaceRoleEntitlement(PrimaryOwnerRoleID))

			require.Error(t, err)
			assert.Empty(t, grants)
			assert.Equal(t, codes.FailedPrecondition, status.Code(err))
			assert.Contains(t, err.Error(), "Primary Owner role")
			assert.Zero(t, calls.lookups)
			assert.Empty(t, calls.setRoles)
		})
	}
}

func TestWorkspaceRoleEntitlementsUseService(t *testing.T) {
	builder, _ := newTestWorkspaceRoleBuilder(t, nil, nil, nil)
	mock, ok := builder.enterpriseService.(*enterprise.MockSlackEnterpriseService)
	require.True(t, ok)
	mock.GetWorkspaceNamesFunc = func(_ context.Context, _ sessions.SessionStore, ids []string) (map[string]string, []string, error) {
		assert.Equal(t, []string{testTeamResID}, ids)
		return map[string]string{testTeamResID: "Acme"}, nil, nil
	}

	workspaceID := &v2.ResourceId{ResourceType: resourceTypeWorkspace.Id, Resource: testTeamResID}
	rr, err := roleResource(context.Background(), AdminRoleID, workspaceID)
	require.NoError(t, err)

	ents, _, err := builder.Entitlements(context.Background(), rr, resources.SyncOpAttrs{})

	require.NoError(t, err)
	require.Len(t, ents, 1)
	assert.Equal(t, "Acme workspace Admin role", ents[0].GetDisplayName())
}
