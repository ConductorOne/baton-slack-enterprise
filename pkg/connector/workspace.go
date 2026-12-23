package connector

import (
	"context"
	"errors"
	"fmt"
	"strings"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/annotations"
	"github.com/conductorone/baton-sdk/pkg/types/entitlement"
	"github.com/conductorone/baton-sdk/pkg/types/grant"
	resources "github.com/conductorone/baton-sdk/pkg/types/resource"
	"github.com/conductorone/baton-sdk/pkg/uhttp"
	"github.com/conductorone/baton-slack-enterprise/pkg"
	enterprise "github.com/conductorone/baton-slack-enterprise/pkg/connector/client"
	"github.com/grpc-ecosystem/go-grpc-middleware/logging/zap/ctxzap"
	"github.com/slack-go/slack"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
)

const memberEntitlement = "member"

type workspaceResourceType struct {
	resourceType      *v2.ResourceType
	client            *slack.Client
	enterpriseID      string
	enterpriseService enterprise.SlackEnterpriseService
	enterpriseClient  *enterprise.Client
	// skip*ResourceType report whether the cross-type targets of Grants are
	// excluded from the sync filter. Named for the skip condition so the zero
	// value is safe: main.go registers a zero-value Slack{} as the
	// capabilities factory.
	skipWorkspaceRoleResourceType  bool
	skipEnterpriseRoleResourceType bool
	exclusiveWorkspaceRoles        bool
	skipDeletedUsers               bool
}

func (o *workspaceResourceType) ResourceType(_ context.Context) *v2.ResourceType {
	return o.resourceType
}

func workspaceBuilder(
	client *slack.Client,
	enterpriseID string,
	enterpriseClient *enterprise.Client,
	skipWorkspaceRoleResourceType bool,
	skipEnterpriseRoleResourceType bool,
	exclusiveWorkspaceRoles bool,
	skipDeletedUsers bool,
) *workspaceResourceType {
	return &workspaceResourceType{
		resourceType:                   resourceTypeWorkspace,
		client:                         client,
		enterpriseID:                   enterpriseID,
		enterpriseClient:               enterpriseClient,
		enterpriseService:              enterprise.NewSlackEnterpriseService(enterpriseClient),
		skipWorkspaceRoleResourceType:  skipWorkspaceRoleResourceType,
		skipEnterpriseRoleResourceType: skipEnterpriseRoleResourceType,
		exclusiveWorkspaceRoles:        exclusiveWorkspaceRoles,
		skipDeletedUsers:               skipDeletedUsers,
	}
}

// workspaceRoleIDs returns the workspace roles a user holds. Slack reports roles as flags and sets
// is_admin on Owners too; when exclusive, only the highest of Primary Owner, Owner, Admin and Member is kept.
func workspaceRoleIDs(user enterprise.User, exclusive bool) []string {
	var ids []string
	hasRole := false
	add := func(roleID string, ok bool, ranked bool) {
		if !ok || (ranked && exclusive && hasRole) {
			return
		}
		ids = append(ids, roleID)
		if ranked {
			hasRole = true
		}
	}

	add(PrimaryOwnerRoleID, user.IsPrimaryOwner, true)
	add(OwnerRoleID, user.IsOwner, true)
	add(AdminRoleID, user.IsAdmin, true)
	add(SingleChannelGuestRoleID, user.IsRestricted && user.IsUltraRestricted, false)
	add(MultiChannelGuestRoleID, user.IsRestricted && !user.IsUltraRestricted, false)
	add(InvitedMemberRoleID, user.IsInvitedUser, false)
	add(MemberRoleID, !user.IsRestricted && !user.IsUltraRestricted && !user.IsInvitedUser && !user.IsBot && !user.Deleted, true)
	add(BotRoleID, user.IsBot, false)
	return ids
}

// Create a new connector resource for a Slack workspace.
func workspaceResource(
	_ context.Context,
	workspace slack.Team,
	_ *v2.ResourceId,
) (*v2.Resource, error) {
	return resources.NewGroupResource(
		workspace.Name,
		resourceTypeWorkspace,
		workspace.ID,
		[]resources.GroupTraitOption{},
		resources.WithResourceProfile(
			map[string]interface{}{
				"workspace_id":     workspace.ID,
				"workspace_name":   workspace.Name,
				"workspace_domain": workspace.Domain,
			},
		),
		resources.WithAnnotation(
			&v2.ChildResourceType{ResourceTypeId: resourceTypeUser.Id},
			&v2.ChildResourceType{ResourceTypeId: resourceTypeUserGroup.Id},
			&v2.ChildResourceType{ResourceTypeId: resourceTypeWorkspaceRole.Id},
		),
	)
}

func (o *workspaceResourceType) List(
	ctx context.Context,
	parentID *v2.ResourceId,
	attrs resources.SyncOpAttrs,
) ([]*v2.Resource, *resources.SyncOpResults, error) {
	bag, err := pkg.ParsePageToken(attrs.PageToken.Token, &v2.ResourceId{ResourceType: resourceTypeWorkspace.Id})
	if err != nil {
		return nil, nil, err
	}

	var (
		workspaces    []slack.Team
		nextCursor    string
		ratelimitData *v2.RateLimitDescription
	)
	outputAnnotations := annotations.New()

	workspaces, nextCursor, ratelimitData, err = o.enterpriseClient.GetAuthTeamsList(ctx, bag.PageToken())
	outputAnnotations.WithRateLimiting(ratelimitData)
	if err != nil {
		return nil, &resources.SyncOpResults{Annotations: outputAnnotations}, err
	}

	pageToken, err := bag.NextToken(nextCursor)
	if err != nil {
		return nil, nil, err
	}

	err = o.enterpriseClient.SetWorkspaceNames(ctx, attrs.Session, workspaces)
	if err != nil {
		return nil, nil, err
	}

	output, err := pkg.MakeResourceList(
		ctx,
		workspaces,
		nil,
		workspaceResource,
	)
	if err != nil {
		return nil, nil, err
	}

	return output, &resources.SyncOpResults{
		NextPageToken: pageToken,
		Annotations:   outputAnnotations,
	}, nil
}

func (o *workspaceResourceType) Entitlements(
	_ context.Context,
	resource *v2.Resource,
	attrs resources.SyncOpAttrs,
) ([]*v2.Entitlement, *resources.SyncOpResults, error) {
	return []*v2.Entitlement{
		entitlement.NewAssignmentEntitlement(
			resource,
			memberEntitlement,
			entitlement.WithGrantableTo(resourceTypeUser),
			entitlement.WithDescription(
				fmt.Sprintf(
					"Member of the %s workspace",
					resource.DisplayName,
				),
			),
			entitlement.WithDisplayName(
				fmt.Sprintf(
					"%s workspace member",
					resource.DisplayName,
				),
			),
		),
	}, &resources.SyncOpResults{}, nil
}

func (o *workspaceResourceType) Grants(
	ctx context.Context,
	resource *v2.Resource,
	attrs resources.SyncOpAttrs,
) ([]*v2.Grant, *resources.SyncOpResults, error) {
	bag, err := pkg.ParsePageToken(attrs.PageToken.Token, &v2.ResourceId{ResourceType: resourceTypeUser.Id})
	if err != nil {
		return nil, nil, err
	}

	outputAnnotations := annotations.New()
	users, nextCursor, ratelimitData, err := o.enterpriseClient.GetUsers(
		ctx,
		resource.Id.Resource,
		bag.PageToken(),
	)
	outputAnnotations.WithRateLimiting(ratelimitData)
	if err != nil {
		return nil, &resources.SyncOpResults{Annotations: outputAnnotations}, err
	}

	pageToken, err := bag.NextToken(nextCursor)
	if err != nil {
		return nil, nil, err
	}

	var deactivated map[string]bool
	if o.skipDeletedUsers {
		var deletedIDs []string
		for _, user := range users {
			if user.Deleted {
				deletedIDs = append(deletedIDs, user.ID)
			}
		}
		deactivated, err = deactivatedUsers(ctx, attrs.Session, deletedIDs)
		if err != nil {
			return nil, &resources.SyncOpResults{Annotations: outputAnnotations}, err
		}
	}

	var rv []*v2.Grant
	skippedDeleted := 0
	for _, user := range users {
		if user.IsStranger {
			continue
		}
		// users.list reports users removed from this team, or deactivated, as deleted.
		// Removed users can still hold org-wide roles, so only deactivated ones are skipped entirely.
		skipWorkspaceGrants := o.skipDeletedUsers && user.Deleted
		if skipWorkspaceGrants {
			skippedDeleted++
			if deactivated[user.ID] {
				continue
			}
		}
		userID, err := resources.NewResourceID(resourceTypeUser, user.ID)
		if err != nil {
			return nil, nil, err
		}

		// Cross-type workspace_role grants, emitted here as an optimization.
		if !o.skipWorkspaceRoleResourceType && !skipWorkspaceGrants {
			for _, roleID := range workspaceRoleIDs(user, o.exclusiveWorkspaceRoles) {
				g, err := newWorkspaceRoleGrant(ctx, roleID, resource.Id, userID)
				if err != nil {
					return nil, nil, err
				}
				rv = append(rv, g)
			}
		}

		// Same for enterprise_role. The workspace member grant below is this
		// type's own, so neither guard can short-circuit the whole loop.
		if !o.skipEnterpriseRoleResourceType {
			if user.Enterprise.IsPrimaryOwner {
				rr, err := enterpriseRoleResource(ctx, OrganizationPrimaryOwnerID, resource.Id)
				if err != nil {
					return nil, nil, err
				}
				rv = append(rv, grant.NewGrant(rr, RoleAssignmentEntitlement, userID))
			}
			if user.Enterprise.IsOwner {
				rr, err := enterpriseRoleResource(ctx, OrganizationOwnerID, resource.Id)
				if err != nil {
					return nil, nil, err
				}
				rv = append(rv, grant.NewGrant(rr, RoleAssignmentEntitlement, userID))
			}
			if user.Enterprise.IsAdmin {
				rr, err := enterpriseRoleResource(ctx, OrganizationAdminID, resource.Id)
				if err != nil {
					return nil, nil, err
				}
				rv = append(rv, grant.NewGrant(rr, RoleAssignmentEntitlement, userID))
			}
		}

		// confused about Workspace vs Workspace Role? check this link:
		// https://github.com/ConductorOne/baton-slack/pull/4
		if !skipWorkspaceGrants {
			rv = append(rv, grant.NewGrant(resource, memberEntitlement, userID))
		}
	}

	if skippedDeleted > 0 {
		ctxzap.Extract(ctx).Debug(
			"skipped workspace grants of deleted users",
			zap.String("team_id", resource.Id.Resource),
			zap.Int("skipped_deleted_users", skippedDeleted),
		)
	}

	return rv, &resources.SyncOpResults{
		NextPageToken: pageToken,
		Annotations:   outputAnnotations,
	}, nil
}

func (o *workspaceResourceType) Grant(
	ctx context.Context,
	principal *v2.Resource,
	entitlement *v2.Entitlement,
) (annotations.Annotations, error) {
	logger := ctxzap.Extract(ctx)

	if principal.Id.ResourceType != resourceTypeUser.Id {
		logger.Warn(
			"baton-slack: only users can be assigned to a workspace",
			zap.String("principal_type", principal.Id.ResourceType),
			zap.String("principal_id", principal.Id.Resource),
		)
		return nil, uhttp.WrapErrors(codes.PermissionDenied, "only users can be assigned to a workspace", errors.New("invalid principal type"))
	}

	outputAnnotations := annotations.New()

	// Add the user to the workspace directly without requiring confirmation
	rateLimitData, err := o.enterpriseService.AddUser(
		ctx,
		entitlement.Resource.Id.Resource,
		principal.Id.Resource,
	)
	outputAnnotations.WithRateLimiting(rateLimitData)

	if err != nil {
		// Check if the error indicates the user is already a member.
		if strings.Contains(err.Error(), codes.AlreadyExists.String()) {
			outputAnnotations.Append(&v2.GrantAlreadyExists{})
			return outputAnnotations, nil
		}
		// Handle other errors.
		return outputAnnotations, fmt.Errorf("baton-slack: failed to add user to workspace: %w", err)
	}

	return outputAnnotations, nil
}

func (o *workspaceResourceType) Revoke(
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
			"baton-slack: only users can be revoked from a workspace",
			zap.String("principal_type", principal.Id.ResourceType),
			zap.String("principal_id", principal.Id.Resource),
		)
		return nil, uhttp.WrapErrors(codes.PermissionDenied, "only users can be revoked from a workspace", errors.New("invalid principal type"))
	}

	outputAnnotations := annotations.New()

	// Remove the user from the workspace directly without requiring confirmation
	rateLimitData, err := o.enterpriseService.RemoveUser(
		ctx,
		grant.Entitlement.Resource.Id.Resource,
		principal.Id.Resource,
	)
	outputAnnotations.WithRateLimiting(rateLimitData)

	if err != nil {
		// Check if the error indicates the user is already deleted/removed.
		if strings.Contains(err.Error(), codes.NotFound.String()) {
			outputAnnotations.Append(&v2.GrantAlreadyRevoked{})
			return outputAnnotations, nil
		}
		// Handle other errors.
		return outputAnnotations, fmt.Errorf("baton-slack: failed to remove user from workspace: %w", err)
	}

	return outputAnnotations, nil
}
