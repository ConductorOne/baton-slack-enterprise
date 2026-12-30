package connector

import (
	"context"
	"fmt"

	"github.com/conductorone/baton-sdk/pkg/session"
	"github.com/conductorone/baton-sdk/pkg/types/sessions"
)

// deactivatedUserNamespace holds the IDs of SCIM users with active=false, recorded while listing users.
// The SDK lists every resource before it syncs grants, so grant syncers can read it within the same sync.
var deactivatedUserNamespace = sessions.WithPrefix("deactivated_user")

func recordDeactivatedUsers(ctx context.Context, ss sessions.SessionStore, userIDs []string) error {
	if len(userIDs) == 0 {
		return nil
	}
	items := make(map[string]bool, len(userIDs))
	for _, id := range userIDs {
		items[id] = true
	}
	if err := session.SetManyJSON(ctx, ss, items, deactivatedUserNamespace); err != nil {
		return fmt.Errorf("baton-slack-enterprise: failed to record deactivated users: %w", err)
	}
	return nil
}

// deactivatedUsers returns which of userIDs were recorded as deactivated during this sync.
// Users the sync did not list are not in the result, so their grants are kept.
func deactivatedUsers(ctx context.Context, ss sessions.SessionStore, userIDs []string) (map[string]bool, error) {
	keys := make([]string, 0, len(userIDs))
	seen := make(map[string]struct{}, len(userIDs))
	for _, id := range userIDs {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		keys = append(keys, id)
	}
	if len(keys) == 0 {
		return map[string]bool{}, nil
	}
	found, err := session.GetManyJSON[bool](ctx, ss, keys, deactivatedUserNamespace)
	if err != nil {
		return nil, fmt.Errorf("baton-slack-enterprise: failed to read deactivated users: %w", err)
	}
	return found, nil
}
