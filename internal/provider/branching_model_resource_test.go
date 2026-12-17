package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestWithDefaults_KeepsABranchUnknownUntilTheApplyKnowsIt(t *testing.T) {
	config := branchingModelModel{
		Development: types.ObjectUnknown(developmentTypes),
		Production:  types.ObjectUnknown(productionTypes),
		BranchType:  types.SetNull(branchTypeElement),
	}
	var plan branchingModelModel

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
	models := &branchingModelResource{data: &providerData{client: fakeClient(t, fake), credential: "the fake's API token"}}

	resp := readModel(t, models, "acme", "website")

	assert.True(t, resp.State.Raw.IsNull(), "the resource leaves the state")
	require.Len(t, resp.Diagnostics, 1)
	assert.Equal(t, diag.SeverityWarning, resp.Diagnostics[0].Severity())
	assert.Equal(t, "Repository follows its project's branching model", resp.Diagnostics[0].Summary())
	assert.Contains(t, resp.Diagnostics[0].Detail(), "Repository website in workspace acme has no branching model of its own")
}

// readModel runs bitbucket_branching_model's Read as Terraform would, on a state naming the repository.
func readModel(t *testing.T, models *branchingModelResource, workspace, repository string) *resource.ReadResponse {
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
