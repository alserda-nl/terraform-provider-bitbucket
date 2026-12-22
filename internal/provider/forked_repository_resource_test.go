package provider

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestForkedRepositoryResource_ValidateConfigRefusesItsParentsSlugInTheParentsWorkspace(t *testing.T) {
	cases := []struct {
		name      string
		workspace any
		expected  bool
	}{
		{
			name:      "in the parent's workspace",
			workspace: "acme",
			expected:  true,
		},
		{
			name:      "in another workspace",
			workspace: "other",
			expected:  false,
		},
		{
			// Only the plan knows the provider's workspace, and checks the name again.
			name:      "without a workspace",
			workspace: nil,
			expected:  false,
		},
	}

	fork := &forkedRepositoryResource{}
	schemaResp := &resource.SchemaResponse{}
	fork.Schema(t.Context(), resource.SchemaRequest{}, schemaResp)
	objectType := schemaResp.Schema.Type().TerraformType(t.Context()).(tftypes.Object)
	parent := nullsBut(objectType.AttributeTypes["parent"].(tftypes.Object), map[string]tftypes.Value{
		"workspace":  workspaceValue("acme"),
		"repository": tftypes.NewValue(tftypes.String, "website"),
	})

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			config := tfsdk.Config{
				Schema: schemaResp.Schema,
				Raw: nullsBut(objectType, map[string]tftypes.Value{
					"workspace": workspaceValue(testCase.workspace),
					"name":      tftypes.NewValue(tftypes.String, "Website"),
					"parent":    parent,
				}),
			}
			resp := &resource.ValidateConfigResponse{}

			fork.ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: config}, resp)

			assert.Equal(t, testCase.expected, resp.Diagnostics.HasError())
		})
	}
}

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

func TestSameParent_SaysWhyTheParentCannotBeRead(t *testing.T) {
	fake := fakebitbucket.New(t)
	answering := clientWithAnswer(t, fake, func(*http.Request) bool { return true },
		http.StatusUnauthorized, `{"type": "error", "error": {"message": "Unauthorized"}}`)
	resource := &forkedRepositoryResource{repositoryCalls{data: &providerData{client: answering, credential: "the fake's API token"}}}
	planned := forkParent{workspace: "acme", repository: "website"}
	stated := forkParent{
		workspace:  "acme",
		repository: "old-website",
		uuid:       "{00000000-0000-4000-8000-000000000001}",
	}

	same, failure := resource.sameParent(t.Context(), planned, stated)

	assert.False(t, same)
	require.NotNil(t, failure)
	assert.Equal(t, "Cannot read the parent", failure.Summary())
	assert.Contains(t, failure.Detail(), "Reading repository acme/website tells whether it is the fork's parent")
	assert.Contains(t, failure.Detail(), "The provider logged in with the fake's API token.")
}
