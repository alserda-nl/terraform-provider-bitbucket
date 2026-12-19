package provider

import (
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestWithDefaults_KeepsABranchUnknownUntilTheApplyKnowsIt(t *testing.T) {
	config := repositoryBranchingModelModel{
		Development: types.ObjectUnknown(developmentTypes),
		Production:  types.ObjectUnknown(productionTypes),
		BranchType:  types.SetNull(branchTypeElement),
	}
	var plan repositoryBranchingModelModel

	diags := plan.withDefaults(config)

	require.False(t, diags.HasError(), "%v", diags)
	assert.True(t, plan.Development.IsUnknown())
	assert.True(t, plan.Production.IsUnknown())
}

func TestReadModel_WarnsOfARepositoryThatFollowsItsProjectsModel(t *testing.T) {
	fake := fakebitbucket.New(t)
	workspace := fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	project := fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(workspace), fakebitbucket.Project.WithKey("WEB")))
	// A new repository follows its project's branching model.
	fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(workspace),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug("website"),
	))
	models := &repositoryBranchingModelResource{data: &providerData{client: fakeClient(t, fake), credential: "the fake's API token"}}

	resp := readModel(t, models, "acme", "website")

	assert.True(t, resp.State.Raw.IsNull(), "the resource leaves the state")
	require.Len(t, resp.Diagnostics, 1)
	assert.Equal(t, diag.SeverityWarning, resp.Diagnostics[0].Severity())
	assert.Equal(t, "Repository follows its project's branching model", resp.Diagnostics[0].Summary())
	assert.Contains(t, resp.Diagnostics[0].Detail(), "Repository website in workspace acme has no branching model of its own")
}

func TestDeleteModel_PutsBackTheDefaultOnlyWhileBitbucketHasTheModelInState(t *testing.T) {
	cases := []struct {
		name         string
		writtenSince *models.BranchingModelSettingsUpdate
		expected     string
	}{
		{
			name:     "a model as in state goes back to Bitbucket's default",
			expected: "development on the main branch, feature branches feature/",
		},
		{
			name: "a model another resource wrote after the read stays",
			writtenSince: &models.BranchingModelSettingsUpdate{
				Development: &models.BranchingModelBranchUpdate{Name: new("develop"), UseMainBranch: new(false)},
				BranchTypes: []models.BranchType{
					{
						Kind:    models.BranchTypeFeature,
						Enabled: true,
						Prefix:  "feat/",
					},
				},
			},
			expected: "development on develop, feature branches feat/",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := fakebitbucket.New(t)
			repository := seedWebsite(fake)
			fake.SeedCommit(repository, models.CommitFiles{Branch: "develop", Files: map[string]string{"a.txt": "a"}})
			bitbucket := fakeClient(t, fake)
			require.NoError(t, bitbucket.Repositories.UpdateOverrideSettings(t.Context(), "acme", "website", models.OverrideSettingsUpdate{BranchingModel: new(false)}))
			_, err := bitbucket.BranchingModel.UpdateSettings(t.Context(), "acme", "website", models.BranchingModelSettingsUpdate{
				BranchTypes: []models.BranchType{
					{
						Kind:    models.BranchTypeFeature,
						Enabled: true,
						Prefix:  "f/",
					},
				},
			})
			require.NoError(t, err)

			modelResource := &repositoryBranchingModelResource{data: &providerData{client: bitbucket, credential: "the fake's API token"}}
			state := readModel(t, modelResource, "acme", "website").State
			if testCase.writtenSince != nil {
				_, err := bitbucket.BranchingModel.UpdateSettings(t.Context(), "acme", "website", *testCase.writtenSince)
				require.NoError(t, err)
			}

			resp := &resource.DeleteResponse{State: state}
			modelResource.Delete(t.Context(), resource.DeleteRequest{State: state}, resp)
			require.Empty(t, resp.Diagnostics)

			actual, err := bitbucket.BranchingModel.GetSettings(t.Context(), "acme", "website")
			require.NoError(t, err)
			assert.Equal(t, testCase.expected, modelSummary(actual))
		})
	}
}

// modelSummary says where a model's development branch is and what its feature prefix is.
func modelSummary(model *models.BranchingModelSettings) string {
	development := valueOr(model.Development.Name, "")
	if model.Development.UseMainBranch {
		development = "the main branch"
	}

	var feature models.BranchType
	if i := slices.IndexFunc(model.BranchTypes, func(t models.BranchType) bool { return t.Kind == models.BranchTypeFeature }); i >= 0 {
		feature = model.BranchTypes[i]
	}

	return fmt.Sprintf("development on %s, feature branches %s", development, feature.Prefix)
}

// readModel runs bitbucket_repository_branching_model's Read as Terraform would, on a state naming the repository.
func readModel(t *testing.T, models *repositoryBranchingModelResource, workspace, repository string) *resource.ReadResponse {
	t.Helper()

	schemaResp := &resource.SchemaResponse{}
	models.Schema(t.Context(), resource.SchemaRequest{}, schemaResp)
	objectType := schemaResp.Schema.Type().TerraformType(t.Context()).(tftypes.Object)

	state := tfsdk.State{
		Schema: schemaResp.Schema,
		Raw: nullsBut(objectType, map[string]tftypes.Value{
			"workspace":  tftypes.NewValue(tftypes.String, workspace),
			"repository": tftypes.NewValue(tftypes.String, repository),
		}),
	}
	resp := &resource.ReadResponse{State: state}
	models.Read(t.Context(), resource.ReadRequest{State: state}, resp)

	return resp
}
