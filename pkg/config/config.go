package config

//go:generate go run ./gen

import (
	"github.com/conductorone/baton-sdk/pkg/field"
)

var (
	AccessTokenField = field.StringField(
		"token",
		field.WithDisplayName("Access Token"),
		field.WithDescription("The Slack bot user oauth token used to connect to the Slack API"),
		field.WithRequired(true),
		field.WithIsSecret(true),
	)
	EnterpriseTokenField = field.StringField(
		"enterprise-token",
		field.WithDisplayName("Enterprise Token"),
		field.WithDescription("The Slack user oauth token used to connect to the Slack Enterprise Grid Admin API"),
		field.WithRequired(true),
		field.WithIsSecret(true),
	)
	GovEnvironmentField = field.BoolField(
		"gov-env",
		field.WithDisplayName("Gov Environment"),
		field.WithDescription("Flag indicating to use Slack-Gov environment."),
		field.WithDefaultValue(false),
	)
	ExclusiveWorkspaceRolesField = field.BoolField(
		"exclusive-workspace-roles",
		field.WithDisplayName("One workspace role per user"),
		field.WithDescription("Model each user's Slack workspace role as a single role (Owner, Admin or Member). "+
			"Changing a role replaces the previous one, and revoking Owner or Admin returns the user to Member."),
		// Suggested rather than default, so connectors whose stored config lacks the field keep today's behavior.
		field.WithSuggestedValue(true),
		field.WithDefaultValue(false),
	)
	SkipDeletedUsersField = field.BoolField(
		"skip-deleted-users",
		field.WithDisplayName("Skip deleted users"),
		field.WithDescription("Don't sync access of deactivated users, or workspace access and roles of users Slack reports as removed from a workspace. Deactivated users still sync, as disabled."),
		field.WithSuggestedValue(true),
		field.WithDefaultValue(false),
	)
	BaseURLField = field.StringField(
		"base-url",
		field.WithDescription("Override the Slack API URL (for testing)"),
		field.WithHidden(true),
		field.WithExportTarget(field.ExportTargetCLIOnly),
	)

	// ConfigurationFields defines the external configuration required for the
	// connector to run. Note: these fields can be marked as optional or
	// required.
	ConfigurationFields = []field.SchemaField{
		AccessTokenField,
		EnterpriseTokenField,
		GovEnvironmentField,
		ExclusiveWorkspaceRolesField,
		SkipDeletedUsersField,
		BaseURLField,
	}

	// FieldRelationships defines relationships between the fields listed in
	// ConfigurationFields that can be automatically validated.
	// Every Gov Slack instance is an Enterprise Grid instance.
	FieldRelationships = []field.SchemaFieldRelationship{
		field.FieldsDependentOn(
			[]field.SchemaField{GovEnvironmentField},
			[]field.SchemaField{EnterpriseTokenField},
		),
	}

	Configuration = field.NewConfiguration(
		ConfigurationFields,
		field.WithConnectorDisplayName("Slack Enterprise Grid"),
		field.WithHelpUrl("/docs/baton/slack-enterprise"),
		field.WithIconUrl("/static/app-icons/slack.svg"),
		field.WithConstraints(FieldRelationships...),
	)
)
