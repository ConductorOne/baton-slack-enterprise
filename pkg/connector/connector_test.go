package connector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cfg "github.com/conductorone/baton-slack-enterprise/pkg/config"
)

// Fake Slack credentials for the auth.test stub; named like client/slack_test.go's so gosec doesn't read them as secrets.
const (
	fakeBot  = "xoxb-bot"
	fakeUser = "xoxp-user"
)

// newAuthTestServer answers the auth.test call New makes during initialization.
func newAuthTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/auth.test", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"user_id":"U1","team_id":"T1","enterprise_id":"E1"}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// New must hand the exclusive-workspace-roles setting to both builders that read it.
func TestNewPassesExclusiveWorkspaceRoles(t *testing.T) {
	for _, exclusive := range []bool{false, true} {
		t.Run(map[bool]string{false: "off", true: "on"}[exclusive], func(t *testing.T) {
			server := newAuthTestServer(t)

			cb, _, err := New(context.Background(), &cfg.SlackEnterprise{
				Token:                   fakeBot,
				EnterpriseToken:         fakeUser,
				BaseUrl:                 server.URL + "/",
				ExclusiveWorkspaceRoles: exclusive,
			}, nil)
			require.NoError(t, err)

			s, ok := cb.(*Slack)
			require.True(t, ok)

			var roleBuilder *workspaceRoleType
			var wsBuilder *workspaceResourceType
			for _, rs := range s.ResourceSyncers(context.Background()) {
				switch b := rs.(type) {
				case *workspaceRoleType:
					roleBuilder = b
				case *workspaceResourceType:
					wsBuilder = b
				}
			}
			require.NotNil(t, roleBuilder)
			require.NotNil(t, wsBuilder)
			assert.Equal(t, exclusive, wsBuilder.exclusiveWorkspaceRoles)

			// The flag shows up in the synced entitlements as the workspace role exclusion group.
			workspaceID := &v2.ResourceId{ResourceType: resourceTypeWorkspace.Id, Resource: testTeamResID}
			rr, err := roleResource(context.Background(), AdminRoleID, workspaceID)
			require.NoError(t, err)
			ent := roleBuilder.roleEntitlement(rr, "Acme")
			hasGroup := false
			for _, a := range ent.GetAnnotations() {
				if a.MessageIs(&v2.EntitlementExclusionGroup{}) {
					hasGroup = true
				}
			}
			assert.Equal(t, exclusive, hasGroup)
		})
	}
}
