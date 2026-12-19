package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForkedRepositoryConversion_ConvertsDrFaust92sFork(t *testing.T) {
	// DrFaust92 keeps the fork's name as its slug, and false for has_issues and has_wiki never set.
	entry := `{"clone_https": "https://bitbucket.org/acme/website-fork.git", "clone_ssh": "git@bitbucket.org:acme/website-fork.git",
		"description": "", "fork_policy": "allow_forks", "has_issues": false, "has_wiki": false, "id": "acme/Website fork",
		"is_private": true, "language": "", "link": [], "name": "Website fork", "owner": "Acme",
		"parent": {"owner": "Acme", "slug": "website"}, "pipelines_enabled": false, "project_key": "WEB", "scm": "git",
		"slug": "Website fork", "uuid": "` + repositoryUUID + `", "website": ""}`
	expected := forkedRepositoryModel{
		repositoryModel: repositoryModel{
			Workspace:                   types.StringValue("acme"),
			Name:                        types.StringValue("Website fork"),
			Slug:                        types.StringNull(),
			ProjectKey:                  types.StringValue("WEB"),
			IsPrivate:                   types.BoolValue(true),
			Description:                 types.StringValue(""),
			Website:                     types.StringValue(""),
			ForkPolicy:                  types.StringValue("allow_forks"),
			Language:                    types.StringValue(""),
			HasIssues:                   types.BoolNull(),
			HasWiki:                     types.BoolNull(),
			SCM:                         types.StringValue("git"),
			PipelinesEnabled:            types.BoolValue(false),
			InheritBranchingModel:       types.BoolNull(),
			InheritDefaultMergeStrategy: types.BoolNull(),
			Avatar:                      types.StringNull(),
			UUID:                        types.StringValue(repositoryUUID),
			CloneHTTPS:                  types.StringValue("https://bitbucket.org/acme/website-fork.git"),
			CloneSSH:                    types.StringValue("git@bitbucket.org:acme/website-fork.git"),
			resourceSettings:            noSettings(t.Context()),
		},
		Parent: types.ObjectValueMust(forkParentTypes, map[string]attr.Value{
			"workspace":  types.StringValue("acme"),
			"repository": types.StringValue("website"),
			"uuid":       types.StringNull(),
		}),
	}

	actual, diags := forkedRepositoryConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(t, expected, actual)
}
