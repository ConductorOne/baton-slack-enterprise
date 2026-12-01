package enterprise

import (
	"context"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
)

// MockSlackEnterpriseService is a mock implementation of the SlackEnterpriseService interface for testing.
type MockSlackEnterpriseService struct {
	AddUserFunc              func(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error)
	RemoveUserFunc           func(ctx context.Context, teamID, userID string) (*v2.RateLimitDescription, error)
	GetWorkspaceUserRoleFunc func(ctx context.Context, teamID, userID string, filter *WorkspaceUserFilter) (*WorkspaceUserRole, *v2.RateLimitDescription, error)
	SetWorkspaceRoleFunc     func(ctx context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error)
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
	filter *WorkspaceUserFilter,
) (*WorkspaceUserRole, *v2.RateLimitDescription, error) {
	return m.GetWorkspaceUserRoleFunc(ctx, teamID, userID, filter)
}

func (m *MockSlackEnterpriseService) SetWorkspaceRole(ctx context.Context, teamID, userID, roleID string) (*v2.RateLimitDescription, error) {
	return m.SetWorkspaceRoleFunc(ctx, teamID, userID, roleID)
}
