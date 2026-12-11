package enterprise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
)

const (
	fakeBot  = "xoxb-bot"
	fakeUser = "xoxp-user"
)

func TestGetAuthTeamsList_UsesBotToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, UrlPathAuthTeamsList, r.URL.Path)
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "next-page", r.PostForm.Get("cursor"))
		assert.Equal(t, "Bearer "+fakeBot, r.Header.Get("Authorization"))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"teams":[{"id":"T1","name":"Member Workspace"},{"id":"T2","name":"Other Workspace"}],"response_metadata":{"next_cursor":"cursor-2"}}`))
	}))
	defer server.Close()

	c, err := NewClient(server.Client(), fakeUser, fakeBot, "E1", false, server.URL)
	require.NoError(t, err)

	teams, nextCursor, _, err := c.GetAuthTeamsList(context.Background(), "next-page")
	require.NoError(t, err)
	require.Len(t, teams, 2)
	require.Equal(t, "T2", teams[1].ID)
	require.Equal(t, "Other Workspace", teams[1].Name)
	require.Equal(t, "cursor-2", nextCursor)
}

func newAdminUsersListServer(t *testing.T, wantFilter string, pages map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, UrlPathGetUsersAdmin, r.URL.Path)
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "T1", r.PostForm.Get(teamIDKey))
		assert.Equal(t, wantFilter, r.PostForm.Get("include_admins"))
		assert.Equal(t, wantFilter, r.PostForm.Get("include_owners"))
		assert.Equal(t, "Bearer "+fakeUser, r.Header.Get("Authorization"))

		body, ok := pages[r.PostForm.Get("cursor")]
		assert.True(t, ok, "unexpected cursor %q", r.PostForm.Get("cursor"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
}

func TestGetWorkspaceUserRole(t *testing.T) {
	adminsAndOwners := &WorkspaceUserFilter{AdminsOnly: true, OwnersOnly: true}
	pages := map[string]string{
		"":       `{"ok":true,"users":[{"id":"U0","is_admin":true}],"response_metadata":{"next_cursor":"page-2"}}`,
		"page-2": `{"ok":true,"users":[{"id":"U1","is_owner":true,"is_admin":true}],"response_metadata":{"next_cursor":""}}`,
	}

	newClient := func(t *testing.T, wantFilter string, pages map[string]string) *Client {
		server := newAdminUsersListServer(t, wantFilter, pages)
		t.Cleanup(server.Close)
		c, err := NewClient(server.Client(), fakeUser, fakeBot, "E1", false, server.URL)
		require.NoError(t, err)
		return c
	}

	t.Run("found on a later page with filter", func(t *testing.T) {
		c := newClient(t, "true", pages)
		role, _, err := c.GetWorkspaceUserRole(context.Background(), "T1", "U1", adminsAndOwners)
		require.NoError(t, err)
		require.Equal(t, &WorkspaceUserRole{Found: true, IsOwner: true, IsAdmin: true}, role)
	})

	t.Run("excluded by filter", func(t *testing.T) {
		c := newClient(t, "true", pages)
		role, _, err := c.GetWorkspaceUserRole(context.Background(), "T1", "U404", adminsAndOwners)
		require.NoError(t, err)
		require.False(t, role.Found)
	})

	t.Run("no filter sends no include params", func(t *testing.T) {
		c := newClient(t, "", map[string]string{
			"": `{"ok":true,"users":[{"id":"U2"}],"response_metadata":{"next_cursor":""}}`,
		})
		role, _, err := c.GetWorkspaceUserRole(context.Background(), "T1", "U2", nil)
		require.NoError(t, err)
		require.Equal(t, &WorkspaceUserRole{Found: true}, role)
	})

	t.Run("repeated cursor is an error", func(t *testing.T) {
		c := newClient(t, "true", map[string]string{
			"":     `{"ok":true,"users":[],"response_metadata":{"next_cursor":"same"}}`,
			"same": `{"ok":true,"users":[],"response_metadata":{"next_cursor":"same"}}`,
		})
		_, _, err := c.GetWorkspaceUserRole(context.Background(), "T1", "U1", adminsAndOwners)
		require.Error(t, err)
	})
}

func TestMapSlackErrorToGRPCCode_RoleChanges(t *testing.T) {
	for _, slackErr := range []string{
		"cannot_modify_primary_owner",
		"invalid_role_for_user",
		"user_must_be_in_workspace",
		SlackErrOrgAdminToRegular,
	} {
		require.Equal(t, codes.FailedPrecondition, MapSlackErrorToGRPCCode(slackErr), slackErr)
	}
	require.Equal(t, codes.NotFound, MapSlackErrorToGRPCCode("user_not_found"))
}
