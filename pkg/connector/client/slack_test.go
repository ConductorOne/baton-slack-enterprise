package enterprise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func newUsersListServer(t *testing.T, pages map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, UrlPathGetUsers, r.URL.Path)
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "T1", r.PostForm.Get(teamIDKey))
		assert.Equal(t, "Bearer "+fakeBot, r.Header.Get("Authorization"))

		body, ok := pages[r.PostForm.Get("cursor")]
		assert.True(t, ok, "unexpected cursor %q", r.PostForm.Get("cursor"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
}

func TestGetWorkspaceUserRole(t *testing.T) {
	pages := map[string]string{
		"":       `{"ok":true,"members":[{"id":"U0"},{"id":"U9","is_stranger":true,"is_owner":true}],"response_metadata":{"next_cursor":"page-2"}}`,
		"page-2": `{"ok":true,"members":[{"id":"U1","is_owner":true,"is_admin":true}],"response_metadata":{"next_cursor":""}}`,
	}
	server := newUsersListServer(t, pages)
	defer server.Close()

	c, err := NewClient(server.Client(), fakeUser, fakeBot, "E1", false, server.URL)
	require.NoError(t, err)

	t.Run("found on a later page", func(t *testing.T) {
		role, _, err := c.GetWorkspaceUserRole(context.Background(), "T1", "U1")
		require.NoError(t, err)
		require.Equal(t, &WorkspaceUserRole{Found: true, IsOwner: true, IsAdmin: true}, role)
	})

	t.Run("not in workspace", func(t *testing.T) {
		role, _, err := c.GetWorkspaceUserRole(context.Background(), "T1", "U404")
		require.NoError(t, err)
		require.False(t, role.Found)
	})

	t.Run("stranger is treated as absent", func(t *testing.T) {
		role, _, err := c.GetWorkspaceUserRole(context.Background(), "T1", "U9")
		require.NoError(t, err)
		require.False(t, role.Found)
	})
}
