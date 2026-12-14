package enterprise

import (
	"context"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/types/sessions"
)

// MockSlackEnterpriseService is a mock implementation of the SlackEnterpriseService interface for testing.
type MockSlackEnterpriseService struct {
	AddUserFunc              func(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error)
	RemoveUserFunc           func(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error)
	GetWorkspaceUserRoleFunc func(ctx context.Context, teamID, userID string) (*WorkspaceUserRole, *v2.RateLimitDescription, error)
	SetWorkspaceRoleFunc     func(ctx context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error)
	GetWorkspaceNamesFunc    func(ctx context.Context, ss sessions.SessionStore, workspaceIDs []string) (map[string]string, []string, error)
}

func (m *MockSlackEnterpriseService) AddUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
	return m.AddUserFunc(ctx, teamID, userID)
}

func (m *MockSlackEnterpriseService) RemoveUser(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error) {
	return m.RemoveUserFunc(ctx, teamID, userID)
}

func (m *MockSlackEnterpriseService) GetWorkspaceUserRole(
	ctx context.Context,
	teamID, userID string,
) (*WorkspaceUserRole, *v2.RateLimitDescription, error) {
	return m.GetWorkspaceUserRoleFunc(ctx, teamID, userID)
}

func (m *MockSlackEnterpriseService) SetWorkspaceRole(ctx context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error) {
	return m.SetWorkspaceRoleFunc(ctx, teamID, userID, roleID)
}

func (m *MockSlackEnterpriseService) GetWorkspaceNames(
	ctx context.Context,
	ss sessions.SessionStore,
	workspaceIDs []string,
) (map[string]string, []string, error) {
	return m.GetWorkspaceNamesFunc(ctx, ss, workspaceIDs)
}
