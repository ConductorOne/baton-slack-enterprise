package connector

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/annotations"
	"github.com/conductorone/baton-sdk/pkg/types/entitlement"
	"github.com/conductorone/baton-sdk/pkg/types/grant"
	resources "github.com/conductorone/baton-sdk/pkg/types/resource"
	"github.com/conductorone/baton-sdk/pkg/uhttp"

	"github.com/conductorone/baton-slack-enterprise/pkg"
	enterprise "github.com/conductorone/baton-slack-sdk/pkg/slackapi"
	"github.com/grpc-ecosystem/go-grpc-middleware/logging/zap/ctxzap"
	"github.com/slack-go/slack"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	PrimaryOwnerRoleID        = enterprise.PrimaryOwnerRoleID
	OwnerRoleID               = enterprise.OwnerRoleID
	AdminRoleID               = enterprise.AdminRoleID
	MultiChannelGuestRoleID   = enterprise.MultiChannelGuestRoleID
	SingleChannelGuestRoleID  = enterprise.SingleChannelGuestRoleID
	InvitedMemberRoleID       = enterprise.InvitedMemberRoleID
	BotRoleID                 = enterprise.BotRoleID
	MemberRoleID              = enterprise.MemberRoleID
	RoleAssignmentEntitlement = "assigned"
	RegularRoleID             = enterprise.RegularRoleID
)

var roles = map[string]string{
	PrimaryOwnerRoleID:       "Primary Owner",
	OwnerRoleID:              "Owner",
	AdminRoleID:              "Admin",
	MultiChannelGuestRoleID:  "Multi Channel Guest",
	SingleChannelGuestRoleID: "Single Channel Guest",
	InvitedMemberRoleID:      "Invited member",
	BotRoleID:                "Bot",
	MemberRoleID:             "Member",
}

// workspaceRoleOrder ranks the roles of the per-workspace exclusion group used when roles are exclusive.
var workspaceRoleOrder = map[string]uint32{
	PrimaryOwnerRoleID: 4,
	OwnerRoleID:        3,
	AdminRoleID:        2,
	MemberRoleID:       1,
}

func workspaceRoleExclusionGroup(teamID string) string {
	return "workspace-role-" + teamID
}

type workspaceRoleType struct {
	resourceType      *v2.ResourceType
	client            *slack.Client
	enterpriseService enterprise.SlackEnterpriseService
	enterpriseID      string
	// exclusiveWorkspaceRoles models Primary Owner, Owner, Admin and Member as one role per user and workspace.
	exclusiveWorkspaceRoles bool
}

func (o *workspaceRoleType) ResourceType(_ context.Context) *v2.ResourceType {
	return o.resourceType
}

func workspaceRoleBuilder(
	client *slack.Client,
	enterpriseID string,
	enterpriseClient *enterprise.Client,
	exclusiveWorkspaceRoles bool,
) *workspaceRoleType {
	return &workspaceRoleType{
		resourceType:            resourceTypeWorkspaceRole,
		client:                  client,
		enterpriseService:       enterprise.NewSlackEnterpriseService(enterpriseClient),
		enterpriseID:            enterpriseID,
		exclusiveWorkspaceRoles: exclusiveWorkspaceRoles,
	}
}

func roleResource(
	_ context.Context,
	roleID string,
	parentResourceID *v2.ResourceId,
) (*v2.Resource, error) {
	roleName, ok := roles[roleID]
	if !ok {
		return nil, fmt.Errorf("invalid roleID: %s", roleID)
	}

	roleId := fmt.Sprintf("%s:%s", parentResourceID.Resource, roleID)

	r, err := resources.NewRoleResource(
		roleName,
		resourceTypeWorkspaceRole,
		roleId,
		nil,
		resources.WithParentResourceID(parentResourceID))
	if err != nil {
		return nil, err
	}

	return r, nil
}

// newWorkspaceRoleGrant builds the grant of roleID in a workspace. Grant uses it too, so GrantReplaced IDs match sync.
func newWorkspaceRoleGrant(
	ctx context.Context,
	roleID string,
	workspaceID *v2.ResourceId,
	principalID *v2.ResourceId,
) (*v2.Grant, error) {
	rr, err := roleResource(ctx, roleID, workspaceID)
	if err != nil {
		return nil, err
	}
	return grant.NewGrant(rr, RoleAssignmentEntitlement, principalID), nil
}

func (o *workspaceRoleType) List(
	ctx context.Context,
	parentResourceID *v2.ResourceId,
	_ resources.SyncOpAttrs,
) (
	[]*v2.Resource,
	*resources.SyncOpResults,
	error,
) {
	if parentResourceID == nil {
		return nil, &resources.SyncOpResults{}, nil
	}

	output, err := pkg.MakeResourceList(
		ctx,
		slices.Collect(maps.Keys(roles)),
		parentResourceID,
		roleResource,
	)
	if err != nil {
		return nil, nil, err
	}
	return output, &resources.SyncOpResults{}, nil
}

func (o *workspaceRoleType) Entitlements(
	ctx context.Context,
	resource *v2.Resource,
	attrs resources.SyncOpAttrs,
) (
	[]*v2.Entitlement,
	*resources.SyncOpResults,
	error,
) {
	found, missing, err := o.enterpriseService.GetWorkspaceNames(ctx, attrs.Session, []string{resource.ParentResourceId.Resource})
	if err != nil {
		return nil, nil, fmt.Errorf("error getting workspace name for workspace id %s: %w", resource.ParentResourceId.Resource, err)
	}
	workspaceName, exists := found[resource.ParentResourceId.Resource]
	if !exists {
		return nil, nil, fmt.Errorf("workspace not found in cache: %s (missing: %v)", resource.ParentResourceId.Resource, missing)
	}
	return []*v2.Entitlement{o.roleEntitlement(resource, workspaceName)}, &resources.SyncOpResults{}, nil
}

func (o *workspaceRoleType) roleEntitlement(resource *v2.Resource, workspaceName string) *v2.Entitlement {
	opts := []entitlement.EntitlementOption{
		entitlement.WithGrantableTo(resourceTypeUser),
		entitlement.WithDescription(
			fmt.Sprintf(
				"Has the %s role in the Slack %s workspace",
				resource.DisplayName,
				workspaceName,
			),
		),
		entitlement.WithDisplayName(
			fmt.Sprintf(
				"%s workspace %s role",
				workspaceName,
				resource.DisplayName,
			),
		),
	}
	if o.exclusiveWorkspaceRoles {
		teamID := resource.ParentResourceId.Resource
		roleID := strings.TrimPrefix(resource.Id.Resource, teamID+":")
		if order, ok := workspaceRoleOrder[roleID]; ok {
			opts = append(opts, entitlement.WithExclusionGroupOrder(workspaceRoleExclusionGroup(teamID), order))
		}
	}
	return entitlement.NewAssignmentEntitlement(resource, RoleAssignmentEntitlement, opts...)
}

// Grants would normally return the grants for each role resource. Due to how
// the Slack API works, it is more efficient to emit these roles while listing
// grants for each individual user. Instead of having to list users for each
// role we can divine which roles a user should be granted when calculating
// their grants.
func (o *workspaceRoleType) Grants(
	_ context.Context,
	_ *v2.Resource,
	_ resources.SyncOpAttrs,
) (
	[]*v2.Grant,
	*resources.SyncOpResults,
	error,
) {
	return nil, &resources.SyncOpResults{}, nil
}

func (o *workspaceRoleType) Grant(
	ctx context.Context,
	principal *v2.Resource,
	entitlement *v2.Entitlement,
) (
	[]*v2.Grant,
	annotations.Annotations,
	error,
) {
	logger := ctxzap.Extract(ctx)

	if principal.Id.ResourceType != resourceTypeUser.Id {
		logger.Warn(
			"baton-slack: only users can be assigned a role",
			zap.String("principal_type", principal.Id.ResourceType),
			zap.String("principal_id", principal.Id.Resource),
		)
		return nil, nil, uhttp.WrapErrors(codes.InvalidArgument, "only users can be granted workspace role assignments", errors.New("invalid principal type"))
	}

	// teamID is in the entitlement ID at second position
	teamID, err := pkg.ParseID(entitlement.Id)
	if err != nil {
		return nil, nil, err
	}

	roleID, err := pkg.ParseRole(entitlement.Id)
	if err != nil {
		return nil, nil, err
	}

	if roleID == PrimaryOwnerRoleID {
		return nil, nil, primaryOwnerNotGrantableError(teamID)
	}

	if o.exclusiveWorkspaceRoles {
		switch roleID {
		case OwnerRoleID, AdminRoleID, MemberRoleID:
			return o.grantExclusiveRole(ctx, principal, teamID, roleID)
		}
	}

	var rateLimitData *v2.RateLimitDescription
	rateLimitData, err = o.enterpriseService.SetWorkspaceRole(
		ctx,
		teamID,
		principal.Id.Resource,
		roleID,
	)

	outputAnnotations := annotations.New()
	outputAnnotations.WithRateLimiting(rateLimitData)
	if err != nil {
		return nil, outputAnnotations, fmt.Errorf("baton-slack-enterprise: failed to assign workspace role during grant operation: %w", err)
	}

	return nil, outputAnnotations, nil
}

// grantExclusiveRole moves the user to roleID and reports the role it replaced. Slack's setOwner and
// setAdmin only accept regular users, admins or owners, so success on a non-admin/owner means they were a Member.
func (o *workspaceRoleType) grantExclusiveRole(
	ctx context.Context,
	principal *v2.Resource,
	teamID string,
	roleID string,
) (
	[]*v2.Grant,
	annotations.Annotations,
	error,
) {
	userID := principal.Id.Resource
	outputAnnotations := annotations.New()

	current, rateLimitData, err := o.enterpriseService.GetWorkspaceUserRole(
		ctx,
		teamID,
		userID,
	)
	outputAnnotations.WithRateLimiting(rateLimitData)
	if err != nil {
		return nil, outputAnnotations, fmt.Errorf("baton-slack-enterprise: failed to get workspace role of user %s in %s: %w", userID, teamID, err)
	}

	if current.IsPrimaryOwner {
		return nil, outputAnnotations, primaryOwnerError(userID, teamID)
	}

	workspaceID := &v2.ResourceId{ResourceType: resourceTypeWorkspace.Id, Resource: teamID}
	newGrant, err := newWorkspaceRoleGrant(ctx, roleID, workspaceID, principal.Id)
	if err != nil {
		return nil, outputAnnotations, fmt.Errorf("baton-slack-enterprise: failed to build grant of workspace role %s: %w", roleID, err)
	}

	currentRole := ""
	switch {
	case current.IsOwner:
		currentRole = OwnerRoleID
	case current.IsAdmin:
		currentRole = AdminRoleID
	}

	if currentRole == roleID {
		outputAnnotations.Append(&v2.GrantAlreadyExists{})
		return []*v2.Grant{newGrant}, outputAnnotations, nil
	}

	rateLimitData, err = o.enterpriseService.SetWorkspaceRole(ctx, teamID, userID, roleID)
	outputAnnotations.WithRateLimiting(rateLimitData)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, outputAnnotations, uhttp.WrapErrors(
				codes.FailedPrecondition,
				fmt.Sprintf("baton-slack-enterprise: user %s is not a member of workspace %s", userID, teamID),
				err,
			)
		}
		if orgErr := orgAdminToRegularError(userID, err); orgErr != nil {
			return nil, outputAnnotations, orgErr
		}
		return nil, outputAnnotations, fmt.Errorf("baton-slack-enterprise: failed to set workspace role %s for user %s in %s: %w", roleID, userID, teamID, err)
	}

	replacedRole := currentRole
	if replacedRole == "" {
		// The admins/owners lookup can't tell a regular member from a guest, so Member has nothing to replace.
		if roleID == MemberRoleID {
			return []*v2.Grant{newGrant}, outputAnnotations, nil
		}
		replacedRole = MemberRoleID
	}

	replaced, err := newWorkspaceRoleGrant(ctx, replacedRole, workspaceID, principal.Id)
	if err != nil {
		return nil, outputAnnotations, fmt.Errorf("baton-slack-enterprise: failed to build replaced grant of workspace role %s: %w", replacedRole, err)
	}
	outputAnnotations.Append(grant.NewGrantReplaced(replaced.GetId()))

	return []*v2.Grant{newGrant}, outputAnnotations, nil
}

// orgAdminToRegularError explains Slack's refusal to make an org Admin or Owner regular in one workspace.
func orgAdminToRegularError(userID string, err error) error {
	if !strings.Contains(err.Error(), enterprise.SlackErrOrgAdminToRegular) {
		return nil
	}
	return uhttp.WrapErrors(
		codes.FailedPrecondition,
		fmt.Sprintf("baton-slack-enterprise: user %s is an org Admin or Owner; change their role at the org level", userID),
		err,
	)
}

// primaryOwnerNotGrantableError refuses a Primary Owner grant before calling Slack, which has no API to assign that role.
func primaryOwnerNotGrantableError(teamID string) error {
	return uhttp.WrapErrors(
		codes.FailedPrecondition,
		fmt.Sprintf(
			"baton-slack-enterprise: the Primary Owner role of workspace %s can't be granted; Slack does not allow assigning it through the API",
			teamID,
		),
		errors.New("cannot grant primary owner"),
	)
}

func primaryOwnerError(userID string, teamID string) error {
	return uhttp.WrapErrors(
		codes.FailedPrecondition,
		fmt.Sprintf(
			"baton-slack-enterprise: user %s is the workspace Primary Owner in %s; Slack does not allow changing the Primary Owner's role through the API",
			userID,
			teamID,
		),
		errors.New("cannot modify primary owner"),
	)
}

func (o *workspaceRoleType) Revoke(
	ctx context.Context,
	grant *v2.Grant,
) (
	annotations.Annotations,
	error,
) {
	logger := ctxzap.Extract(ctx)

	principal := grant.Principal

	if principal.Id.ResourceType != resourceTypeUser.Id {
		logger.Warn(
			"baton-slack: only users can have role revoked",
			zap.String("principal_type", principal.Id.ResourceType),
			zap.String("principal_id", principal.Id.Resource),
		)
		return nil, uhttp.WrapErrors(codes.InvalidArgument, "only users can have workspace role assignments revoked", errors.New("invalid principal type"))
	}

	// teamID is in the grant ID at second position
	teamID, err := pkg.ParseID(grant.Id)
	if err != nil {
		return nil, err
	}

	role, err := pkg.ParseRole(grant.Id)
	if err != nil {
		return nil, err
	}

	if o.exclusiveWorkspaceRoles && (role == AdminRoleID || role == OwnerRoleID) {
		return o.revokeExclusiveRole(ctx, teamID, principal.Id.Resource, role)
	}

	outputAnnotations := annotations.New()

	var rateLimitData *v2.RateLimitDescription
	switch role {
	case AdminRoleID, OwnerRoleID:
		rateLimitData, err = o.enterpriseService.SetWorkspaceRole(
			ctx,
			teamID,
			principal.Id.Resource,
			RegularRoleID,
		)

	case MemberRoleID:
		rateLimitData, err = o.enterpriseService.RemoveUser(
			ctx,
			teamID,
			principal.Id.Resource,
		)

	default:
		return outputAnnotations, uhttp.WrapErrors(
			codes.FailedPrecondition,
			fmt.Sprintf("baton-slack-enterprise: the %s workspace role can't be revoked; only the owner, admin and member roles can", role),
		)
	}
	outputAnnotations.WithRateLimiting(rateLimitData)

	if err != nil {
		// Check if the error indicates the user is already deleted/removed.
		if status.Code(err) == codes.NotFound {
			outputAnnotations.Append(&v2.GrantAlreadyRevoked{})
			return outputAnnotations, nil
		}
		return outputAnnotations, fmt.Errorf("baton-slack-enterprise: failed to revoke workspace role during revoke operation: %w", err)
	}

	return outputAnnotations, nil
}

// revokeExclusiveRole lands an Owner or Admin on Member. A user who no longer holds the role is left untouched.
func (o *workspaceRoleType) revokeExclusiveRole(
	ctx context.Context,
	teamID string,
	userID string,
	role string,
) (
	annotations.Annotations,
	error,
) {
	outputAnnotations := annotations.New()

	current, rateLimitData, err := o.enterpriseService.GetWorkspaceUserRole(
		ctx,
		teamID,
		userID,
	)
	outputAnnotations.WithRateLimiting(rateLimitData)
	if err != nil {
		return outputAnnotations, fmt.Errorf("baton-slack-enterprise: failed to get workspace role of user %s in %s: %w", userID, teamID, err)
	}

	if current.IsPrimaryOwner {
		return outputAnnotations, primaryOwnerError(userID, teamID)
	}

	holdsRole := current.IsOwner
	if role == AdminRoleID {
		// Owners also carry is_admin, but in this model they don't hold the Admin role.
		holdsRole = current.IsAdmin && !current.IsOwner
	}
	if !holdsRole {
		ctxzap.Extract(ctx).Debug(
			"baton-slack-enterprise: user no longer holds the workspace role, grant already revoked",
			zap.String("role", role),
			zap.String("user_id", userID),
			zap.String("team_id", teamID),
		)
		outputAnnotations.Append(&v2.GrantAlreadyRevoked{})
		return outputAnnotations, nil
	}

	rateLimitData, err = o.enterpriseService.SetWorkspaceRole(ctx, teamID, userID, RegularRoleID)
	outputAnnotations.WithRateLimiting(rateLimitData)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			outputAnnotations.Append(&v2.GrantAlreadyRevoked{})
			return outputAnnotations, nil
		}
		if orgErr := orgAdminToRegularError(userID, err); orgErr != nil {
			return outputAnnotations, orgErr
		}
		return outputAnnotations, fmt.Errorf("baton-slack-enterprise: failed to revoke workspace role %s from user %s: %w", role, userID, err)
	}

	return outputAnnotations, nil
}
