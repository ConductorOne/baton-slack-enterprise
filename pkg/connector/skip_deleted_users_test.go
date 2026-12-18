package connector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/pagination"
	resources "github.com/conductorone/baton-sdk/pkg/types/resource"
	enterprise "github.com/conductorone/baton-slack-enterprise/pkg/connector/client"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/require"
)

func newTestEnterpriseClient(t *testing.T, body string) *enterprise.Client {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	c, err := enterprise.NewClient(srv.Client(), "token", "bot-token", "test-enterprise", false, srv.URL)
	require.NoError(t, err)
	return c
}

type grantKey struct {
	resourceType string
	resourceID   string
	principalID  string
}

func grantKeys(grants []*v2.Grant) []grantKey {
	keys := make([]grantKey, 0, len(grants))
	for _, g := range grants {
		keys = append(keys, grantKey{
			resourceType: g.GetEntitlement().GetResource().GetId().GetResourceType(),
			resourceID:   g.GetEntitlement().GetResource().GetId().GetResource(),
			principalID:  g.GetPrincipal().GetId().GetResource(),
		})
	}
	return keys
}

func TestWorkspaceGrants_SkipDeletedUsers(t *testing.T) {
	res, err := resources.NewResource("acme", resourceTypeWorkspace, testTeamResID)
	require.NoError(t, err)

	wsRole := func(roleID, userID string) grantKey {
		return grantKey{resourceTypeWorkspaceRole.Id, testTeamResID + ":" + roleID, userID}
	}
	entRole := func(roleID, userID string) grantKey {
		return grantKey{resourceTypeEnterpriseRole.Id, roleID, userID}
	}
	member := func(userID string) grantKey {
		return grantKey{resourceTypeWorkspace.Id, testTeamResID, userID}
	}

	for _, tc := range []struct {
		name          string
		members       string
		nextCursor    string
		skipDeleted   bool
		want          []grantKey
		wantNextToken bool
	}{
		{
			name:        "deleted member skipped",
			members:     `{"id": "U1", "deleted": true}`,
			skipDeleted: true,
			want:        []grantKey{},
		},
		{
			name:        "deleted admin and owner skipped",
			members:     `{"id": "U1", "deleted": true, "is_admin": true, "is_owner": true, "enterprise_user": {"id": "E1", "is_admin": true}}`,
			skipDeleted: true,
			want:        []grantKey{},
		},
		{
			name:        "deleted bot skipped",
			members:     `{"id": "B1", "deleted": true, "is_bot": true}`,
			skipDeleted: true,
			want:        []grantKey{},
		},
		{
			name:        "deleted user still emitted when flag is off",
			members:     `{"id": "U1", "deleted": true, "is_admin": true}`,
			skipDeleted: false,
			want:        []grantKey{wsRole(AdminRoleID, "U1"), member("U1")},
		},
		{
			name:        "active user unaffected",
			members:     `{"id": "U1"}`,
			skipDeleted: true,
			want:        []grantKey{wsRole(MemberRoleID, "U1"), member("U1")},
		},
		{
			name:        "active enterprise admin unaffected",
			members:     `{"id": "U1", "enterprise_user": {"id": "E1", "is_admin": true}}`,
			skipDeleted: true,
			want:        []grantKey{wsRole(MemberRoleID, "U1"), entRole(OrganizationAdminID, "U1"), member("U1")},
		},
		{
			name:          "page of only deleted users keeps paginating",
			members:       `{"id": "U1", "deleted": true}, {"id": "U2", "deleted": true, "is_admin": true}`,
			nextCursor:    "next",
			skipDeleted:   true,
			want:          []grantKey{},
			wantNextToken: true,
		},
		{
			name:        "stranger skipped with flag on",
			members:     `{"id": "U1", "is_stranger": true}`,
			skipDeleted: true,
			want:        []grantKey{},
		},
		{
			name:        "stranger skipped with flag off",
			members:     `{"id": "U1", "is_stranger": true}`,
			skipDeleted: false,
			want:        []grantKey{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"ok": true, "members": [` + tc.members + `], "response_metadata": {"next_cursor": "` + tc.nextCursor + `"}}`
			c := newTestEnterpriseClient(t, body)
			b := workspaceBuilder(&slack.Client{}, "test-enterprise", c, false, false, false, tc.skipDeleted)

			grants, results, err := b.Grants(context.Background(), res, resources.SyncOpAttrs{PageToken: pagination.Token{}})
			require.NoError(t, err)
			require.ElementsMatch(t, tc.want, grantKeys(grants))
			if tc.wantNextToken {
				require.NotEmpty(t, results.NextPageToken)
			} else {
				require.Empty(t, results.NextPageToken)
			}
		})
	}
}

const scimUsersResponse = `{
  "totalResults": 250,
  "itemsPerPage": 3,
  "startIndex": 1,
  "Resources": [
    {"id": "U1", "userName": "active", "active": true},
    {"id": "U2", "userName": "inactive-1", "active": false},
    {"id": "U3", "userName": "inactive-2", "active": false}
  ]
}`

func TestUserList_SkipDeletedUsers(t *testing.T) {
	for _, tc := range []struct {
		name        string
		skipDeleted bool
		wantIDs     []string
	}{
		{"inactive users skipped when flag is on", true, []string{"U1"}},
		{"inactive users kept when flag is off", false, []string{"U1", "U2", "U3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestEnterpriseClient(t, scimUsersResponse)
			b := userBuilder(&slack.Client{}, "test-enterprise", c, tc.skipDeleted)

			users, results, err := b.List(context.Background(), nil, resources.SyncOpAttrs{PageToken: pagination.Token{}})
			require.NoError(t, err)

			ids := make([]string, 0, len(users))
			for _, u := range users {
				ids = append(ids, u.GetId().GetResource())
				if u.GetId().GetResource() != "U1" {
					require.Equal(t, v2.Status_ResourceStatus(v2.UserTrait_Status_STATUS_DISABLED), u.GetStatus().GetStatus())
				}
			}
			require.Equal(t, tc.wantIDs, ids)
			// Paging follows the SCIM counts, not the number of emitted users.
			require.Equal(t, "101", results.NextPageToken)
		})
	}
}
