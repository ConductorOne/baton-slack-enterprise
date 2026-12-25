package config

import (
	"testing"

	"github.com/conductorone/baton-sdk/pkg/field"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateConfig(t *testing.T) {
	tests := []struct {
		name    string
		config  *SlackEnterprise
		wantErr bool
	}{
		{
			name: "valid config",
			config: &SlackEnterprise{ //nolint:gosec // Not real credentials, test values only
				Token:           "xoxb-test-token",
				EnterpriseToken: "xoxp-test-enterprise-token",
			},
			wantErr: false,
		},
		{
			name: "valid config - skip deleted users enabled",
			config: &SlackEnterprise{ //nolint:gosec // Not real credentials, test values only
				Token:            "xoxb-test-token",
				EnterpriseToken:  "xoxp-test-enterprise-token",
				SkipDeletedUsers: true,
			},
			wantErr: false,
		},
		{
			name:    "invalid config - missing required fields",
			config:  &SlackEnterprise{},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := field.Validate(Configuration, tt.config)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// Only new connectors get the suggested value; configs without the field keep the legacy role model.
func TestExclusiveWorkspaceRolesField(t *testing.T) {
	assert.Equal(t, true, ExclusiveWorkspaceRolesField.SuggestedValue)
	assert.Equal(t, false, ExclusiveWorkspaceRolesField.DefaultValue)
	assert.False(t, (&SlackEnterprise{}).ExclusiveWorkspaceRoles)
}

// Only new connectors get the suggested value; configs without the field keep syncing these grants.
func TestSkipDeletedUsersField(t *testing.T) {
	assert.Equal(t, true, SkipDeletedUsersField.SuggestedValue)

	def, err := field.GetDefaultValue[bool](SkipDeletedUsersField)
	require.NoError(t, err)
	require.NotNil(t, def)
	assert.False(t, *def)

	assert.False(t, (&SlackEnterprise{}).GetBool(SkipDeletedUsersField.FieldName))
	assert.True(t, (&SlackEnterprise{SkipDeletedUsers: true}).GetBool(SkipDeletedUsersField.FieldName))
}
