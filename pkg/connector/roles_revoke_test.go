package connector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-slack-enterprise/pkg"
	enterprise "github.com/conductorone/baton-slack-enterprise/pkg/connector/client"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newRevokeTestContext(t *testing.T, respondNotFound bool) (*workspaceRoleType, *int32) {
	t.Helper()

	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.Header().Set("Content-Type", "application/json")
		if respondNotFound {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)

	c, err := enterprise.NewClient(srv.Client(), "token", "bot-token", "test-enterprise", false, srv.URL)
	require.NoError(t, err)

	return workspaceRoleBuilder(&slack.Client{}, "test-enterprise", c), &requests
}

func revokeGrant(role string) *v2.Grant {
	return &v2.Grant{
		Id:        "workspace-role:test-team:" + role,
		Principal: &v2.Resource{Id: &v2.ResourceId{Resource: "u1", ResourceType: resourceTypeUser.Id}},
	}
}

func TestRevoke_UnsupportedRolesFailClosed(t *testing.T) {
	ctx := context.Background()

	for _, role := range []string{
		PrimaryOwnerRoleID,
		MultiChannelGuestRoleID,
		SingleChannelGuestRoleID,
		InvitedMemberRoleID,
		BotRoleID,
	} {
		t.Run(role, func(t *testing.T) {
			builder, requests := newRevokeTestContext(t, false)

			annotations, err := builder.Revoke(ctx, revokeGrant(role))

			require.Error(t, err)
			require.Contains(t, err.Error(), "invalid role type: "+role)
			require.Equal(t, codes.InvalidArgument, status.Code(err))
			require.Zero(t, atomic.LoadInt32(requests))
			require.False(t, annotations.Contains(&v2.GrantAlreadyRevoked{}))
		})
	}
}

func TestRevoke_EmptyRoleFailsClosed(t *testing.T) {
	ctx := context.Background()
	builder, requests := newRevokeTestContext(t, false)

	role, err := pkg.ParseRole("workspace-role:test-team:")
	require.NoError(t, err)
	require.Equal(t, "", role)

	_, revErr := builder.Revoke(ctx, revokeGrant(""))

	require.Error(t, revErr)
	require.Contains(t, revErr.Error(), "invalid role type: ")
	require.Equal(t, codes.InvalidArgument, status.Code(revErr))
	require.Zero(t, atomic.LoadInt32(requests))
}

func TestRevoke_SupportedRolesUnchanged(t *testing.T) {
	ctx := context.Background()

	for _, role := range []string{AdminRoleID, OwnerRoleID, MemberRoleID} {
		t.Run(role, func(t *testing.T) {
			builder, requests := newRevokeTestContext(t, false)

			_, err := builder.Revoke(ctx, revokeGrant(role))

			require.NoError(t, err)
			require.Equal(t, int32(1), atomic.LoadInt32(requests))
		})
	}
}

func TestRevoke_NotFoundStillAnnotates(t *testing.T) {
	ctx := context.Background()
	builder, requests := newRevokeTestContext(t, true)

	annotations, err := builder.Revoke(ctx, revokeGrant(AdminRoleID))

	require.NoError(t, err)
	require.Equal(t, int32(1), atomic.LoadInt32(requests))
	require.True(t, annotations.Contains(&v2.GrantAlreadyRevoked{}))
}

// TestRevoke_NotFoundInRoleTextStillFails pins that an unsupported role whose
// name merely contains the text "NotFound" is NOT misclassified as an
// already-revoked grant (fake success); it must still fail closed with
// InvalidArgument and make no Slack API call.
func TestRevoke_NotFoundInRoleTextStillFails(t *testing.T) {
	ctx := context.Background()
	builder, requests := newRevokeTestContext(t, false)

	role := BotRoleID + "NotFound"
	annotations, err := builder.Revoke(ctx, revokeGrant(role))

	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid role type: "+role)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Zero(t, atomic.LoadInt32(requests))
	require.False(t, annotations.Contains(&v2.GrantAlreadyRevoked{}))
}

// TestRevoke_UserNotFoundBodyStillAnnotates pins that the HTTP-200
// ok:false "user_not_found" shape (the other already-revoked production
// shape, mapped to codes.NotFound by the client) still yields the
// GrantAlreadyRevoked annotation and a nil error under the code-based
// classifier.
func TestRevoke_UserNotFoundBodyStillAnnotates(t *testing.T) {
	ctx := context.Background()

	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error":"user_not_found"}`))
	}))
	t.Cleanup(srv.Close)

	c, err := enterprise.NewClient(srv.Client(), "token", "bot-token", "test-enterprise", false, srv.URL)
	require.NoError(t, err)
	builder := workspaceRoleBuilder(&slack.Client{}, "test-enterprise", c)

	annotations, err := builder.Revoke(ctx, revokeGrant(AdminRoleID))

	require.NoError(t, err)
	require.Equal(t, int32(1), atomic.LoadInt32(&requests))
	require.True(t, annotations.Contains(&v2.GrantAlreadyRevoked{}))
}
