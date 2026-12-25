package connector

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/pagination"
	resources "github.com/conductorone/baton-sdk/pkg/types/resource"
	"github.com/conductorone/baton-sdk/pkg/types/sessions"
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
		deactivated   []string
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
			name:        "deactivated admin and owner skipped",
			members:     `{"id": "U1", "deleted": true, "is_admin": true, "is_owner": true, "enterprise_user": {"id": "E1", "is_admin": true}}`,
			skipDeleted: true,
			deactivated: []string{"U1"},
			want:        []grantKey{},
		},
		{
			name:        "removed user keeps only organization roles",
			members:     `{"id": "U1", "deleted": true, "is_admin": true, "enterprise_user": {"id": "E1", "is_admin": true, "is_owner": true, "is_primary_owner": true}}`,
			skipDeleted: true,
			deactivated: []string{"U2"},
			want: []grantKey{
				entRole(OrganizationPrimaryOwnerID, "U1"),
				entRole(OrganizationOwnerID, "U1"),
				entRole(OrganizationAdminID, "U1"),
			},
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

			ctx := context.Background()
			ss := newMemSessionStore()
			require.NoError(t, recordDeactivatedUsers(ctx, ss, tc.deactivated))

			grants, results, err := b.Grants(ctx, res, resources.SyncOpAttrs{PageToken: pagination.Token{}, Session: ss})
			require.NoError(t, err)
			require.ElementsMatch(t, tc.want, grantKeys(grants))
			if tc.wantNextToken {
				require.NotEmpty(t, results.NextPageToken)
			} else {
				require.Empty(t, results.NextPageToken)
			}
		})
	}

	t.Run("session read error is returned", func(t *testing.T) {
		ss := newMemSessionStore()
		ss.getManyErr = errors.New("session unavailable")
		c := newTestEnterpriseClient(t, `{"ok": true, "members": [{"id": "U1", "deleted": true}]}`)
		b := workspaceBuilder(&slack.Client{}, "test-enterprise", c, false, false, false, true)

		grants, _, err := b.Grants(context.Background(), res, resources.SyncOpAttrs{PageToken: pagination.Token{}, Session: ss})
		require.Error(t, err)
		require.Empty(t, grants)
	})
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
		name            string
		skipDeleted     bool
		wantDeactivated map[string]bool
	}{
		{"deactivated users synced and recorded when flag is on", true, map[string]bool{"U2": true, "U3": true}},
		{"deactivated users synced and not recorded when flag is off", false, map[string]bool{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			ss := newMemSessionStore()
			c := newTestEnterpriseClient(t, scimUsersResponse)
			b := userBuilder(&slack.Client{}, "test-enterprise", c, tc.skipDeleted)

			users, results, err := b.List(ctx, nil, resources.SyncOpAttrs{PageToken: pagination.Token{}, Session: ss})
			require.NoError(t, err)

			ids := make([]string, 0, len(users))
			for _, u := range users {
				ids = append(ids, u.GetId().GetResource())
				if u.GetId().GetResource() != "U1" {
					require.Equal(t, v2.Status_ResourceStatus(v2.UserTrait_Status_STATUS_DISABLED), u.GetStatus().GetStatus())
				}
			}
			require.Equal(t, []string{"U1", "U2", "U3"}, ids)
			require.Equal(t, "101", results.NextPageToken)

			got, err := deactivatedUsers(ctx, ss, []string{"U1", "U2", "U3"})
			require.NoError(t, err)
			require.Equal(t, tc.wantDeactivated, got)
		})
	}
}

// memSessionStore is an in-memory sessions.SessionStore keyed by prefix and key.
type memSessionStore struct {
	data       map[string][]byte
	getManyErr error
}

func newMemSessionStore() *memSessionStore {
	return &memSessionStore{data: map[string][]byte{}}
}

func memSessionPrefix(ctx context.Context, opt []sessions.SessionStoreOption) string {
	bag := &sessions.SessionStoreBag{}
	for _, o := range opt {
		_ = o(ctx, bag)
	}
	return bag.Prefix + "/"
}

func (m *memSessionStore) Get(ctx context.Context, key string, opt ...sessions.SessionStoreOption) ([]byte, bool, error) {
	v, ok := m.data[memSessionPrefix(ctx, opt)+key]
	return v, ok, nil
}

func (m *memSessionStore) GetMany(ctx context.Context, keys []string, opt ...sessions.SessionStoreOption) (map[string][]byte, []string, error) {
	if m.getManyErr != nil {
		return nil, nil, m.getManyErr
	}
	prefix := memSessionPrefix(ctx, opt)
	out := map[string][]byte{}
	for _, k := range keys {
		if v, ok := m.data[prefix+k]; ok {
			out[k] = v
		}
	}
	return out, nil, nil
}

func (m *memSessionStore) Set(ctx context.Context, key string, value []byte, opt ...sessions.SessionStoreOption) error {
	m.data[memSessionPrefix(ctx, opt)+key] = value
	return nil
}

func (m *memSessionStore) SetMany(ctx context.Context, values map[string][]byte, opt ...sessions.SessionStoreOption) error {
	prefix := memSessionPrefix(ctx, opt)
	for k, v := range values {
		m.data[prefix+k] = v
	}
	return nil
}

func (m *memSessionStore) Delete(ctx context.Context, key string, opt ...sessions.SessionStoreOption) error {
	delete(m.data, memSessionPrefix(ctx, opt)+key)
	return nil
}

func (m *memSessionStore) Clear(ctx context.Context, opt ...sessions.SessionStoreOption) error {
	prefix := memSessionPrefix(ctx, opt)
	for k := range m.data {
		if strings.HasPrefix(k, prefix) {
			delete(m.data, k)
		}
	}
	return nil
}

func (m *memSessionStore) GetAll(ctx context.Context, _ string, opt ...sessions.SessionStoreOption) (map[string][]byte, string, error) {
	prefix := memSessionPrefix(ctx, opt)
	out := map[string][]byte{}
	for k, v := range m.data {
		if strings.HasPrefix(k, prefix) {
			out[strings.TrimPrefix(k, prefix)] = v
		}
	}
	return out, "", nil
}

type grantSyncer interface {
	Grants(ctx context.Context, resource *v2.Resource, attrs resources.SyncOpAttrs) ([]*v2.Grant, *resources.SyncOpResults, error)
}

// Members U1 (active), U2 (recorded as deactivated) and U9 (not listed by this sync).
func TestMemberGrants_SkipDeactivatedUsers(t *testing.T) {
	ctx := context.Background()
	workspaceID := &v2.ResourceId{ResourceType: resourceTypeWorkspace.Id, Resource: testTeamResID}

	userGroupRes, err := userGroupResource(ctx, slack.UserGroup{ID: "S1", Name: "eng"}, workspaceID)
	require.NoError(t, err)
	roleRes, err := enterpriseRoleResource(ctx, ChannelAdmin, nil)
	require.NoError(t, err)
	idpGroupRes, err := groupResource(ctx, enterprise.GroupResource{ID: "G1", DisplayName: "eng"}, nil)
	require.NoError(t, err)

	syncers := []struct {
		name    string
		body    string
		res     *v2.Resource
		builder func(c *enterprise.Client, skipDeleted bool) grantSyncer
	}{
		{
			name: "user group",
			body: `{"ok": true, "users": ["U1", "U2", "U9"]}`,
			res:  userGroupRes,
			builder: func(c *enterprise.Client, skipDeleted bool) grantSyncer {
				return userGroupBuilder("test-enterprise", c, skipDeleted)
			},
		},
		{
			name: "enterprise role",
			body: `{"ok": true, "role_assignments": [{"role_id": "Rl01", "user_id": "U1"}, {"role_id": "Rl01", "user_id": "U2"}, {"role_id": "Rl01", "user_id": "U9"}]}`,
			res:  roleRes,
			builder: func(c *enterprise.Client, skipDeleted bool) grantSyncer {
				return enterpriseRoleBuilder("test-enterprise", c, skipDeleted)
			},
		},
		{
			name: "IdP group",
			body: `{"id": "G1", "displayName": "eng", "members": [{"value": "U1"}, {"value": "U2"}, {"value": "U9"}]}`,
			res:  idpGroupRes,
			builder: func(c *enterprise.Client, skipDeleted bool) grantSyncer {
				return groupBuilder(c, "test-enterprise", false, skipDeleted)
			},
		},
	}

	for _, s := range syncers {
		for _, tc := range []struct {
			name        string
			skipDeleted bool
			want        []string
		}{
			{"deactivated member skipped when flag is on", true, []string{"U1", "U9"}},
			{"deactivated member kept when flag is off", false, []string{"U1", "U2", "U9"}},
		} {
			t.Run(s.name+"/"+tc.name, func(t *testing.T) {
				ss := newMemSessionStore()
				require.NoError(t, recordDeactivatedUsers(ctx, ss, []string{"U2"}))
				b := s.builder(newTestEnterpriseClient(t, s.body), tc.skipDeleted)

				grants, _, err := b.Grants(ctx, s.res, resources.SyncOpAttrs{PageToken: pagination.Token{}, Session: ss})
				require.NoError(t, err)

				principals := make([]string, 0, len(grants))
				for _, g := range grants {
					principals = append(principals, g.GetPrincipal().GetId().GetResource())
				}
				require.ElementsMatch(t, tc.want, principals)
			})
		}

		t.Run(s.name+"/session read error is returned", func(t *testing.T) {
			ss := newMemSessionStore()
			ss.getManyErr = errors.New("session unavailable")
			b := s.builder(newTestEnterpriseClient(t, s.body), true)

			grants, _, err := b.Grants(ctx, s.res, resources.SyncOpAttrs{PageToken: pagination.Token{}, Session: ss})
			require.Error(t, err)
			require.Empty(t, grants)
		})
	}
}

// Users listed with the flag on lose their user group grants in the same sync.
func TestUserListThenUserGroupGrants_SkipDeactivatedUsers(t *testing.T) {
	ctx := context.Background()
	ss := newMemSessionStore()

	users := userBuilder(&slack.Client{}, "test-enterprise", newTestEnterpriseClient(t, scimUsersResponse), true)
	_, _, err := users.List(ctx, nil, resources.SyncOpAttrs{PageToken: pagination.Token{}, Session: ss})
	require.NoError(t, err)

	workspaceID := &v2.ResourceId{ResourceType: resourceTypeWorkspace.Id, Resource: testTeamResID}
	res, err := userGroupResource(ctx, slack.UserGroup{ID: "S1", Name: "eng"}, workspaceID)
	require.NoError(t, err)
	groups := userGroupBuilder("test-enterprise", newTestEnterpriseClient(t, `{"ok": true, "users": ["U1", "U2", "U3"]}`), true)

	grants, _, err := groups.Grants(ctx, res, resources.SyncOpAttrs{PageToken: pagination.Token{}, Session: ss})
	require.NoError(t, err)
	require.Len(t, grants, 1)
	require.Equal(t, "U1", grants[0].GetPrincipal().GetId().GetResource())
}
