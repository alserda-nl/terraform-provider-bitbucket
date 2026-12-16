package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// deploymentVariableModel is bitbucket_deployment_variable's arguments and attributes.
type deploymentVariableModel struct {
	// Workspace is the workspace of the environment's repository.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the environment's repository.
	Repository types.String `tfsdk:"repository"`
	// Environment is the UUID of the variable's deployment environment, in braces.
	Environment types.String `tfsdk:"environment"`
	// variableFields are the variable's own attributes.
	variableFields
}

func (m *deploymentVariableModel) variable() *variableFields {
	return &m.variableFields
}

func (m *deploymentVariableModel) parents() []string {
	return []string{m.Workspace.ValueString(), m.Repository.ValueString(), m.Environment.ValueString()}
}

// deploymentVariableType is the resource's type, the same as DrFaust92's.
const deploymentVariableType = "bitbucket_deployment_variable"

// newDeploymentVariableResource is bitbucket_deployment_variable.
func newDeploymentVariableResource() resource.Resource {
	return &variableResource[deploymentVariableModel, *deploymentVariableModel]{
		kind: variableKind{
			typeName: deploymentVariableType,
			what:     "deployment variable",
			description: "A variable of a repository's deployment environment, which the builds that deploy to it get. It " +
				"wins over a repository's and a workspace's variable with the same key. Bitbucket does not check that the " +
				"environment exists: after its delete, its variables are still listed and take updates, and the state keeps " +
				"them. " +
				"A refresh that does not find the variable lists its environment's variables once more after the `verify` " +
				"interval, as a list can leave out a variable for a few seconds. " +
				"An API token needs the scopes `read:pipeline:bitbucket` and `admin:pipeline:bitbucket`.",
			parentAttributes: map[string]schema.Attribute{
				"workspace":   workspaceAttribute(),
				"repository":  repositoryAttribute(),
				"environment": environmentAttribute(),
			},
			importID: importID{
				resourceType: deploymentVariableType,
				drfaust92:    "workspace/repo-slug:{environment}/{uuid}",
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "repository"},
					{attribute: "environment", uuid: true},
					variableIDPart(),
				},
			},
			create: func(ctx context.Context, c *client.Client, parents []string, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return c.Pipelines.CreateDeploymentVariable(ctx, parents[0], parents[1], parents[2], variable)
			},
			update: func(ctx context.Context, c *client.Client, parents []string, uuid string, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return c.Pipelines.UpdateDeploymentVariable(ctx, parents[0], parents[1], parents[2], uuid, variable)
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, uuid string) error {
				return c.Pipelines.DeleteDeploymentVariable(ctx, parents[0], parents[1], parents[2], uuid)
			},
			list: func(ctx context.Context, c *client.Client, parents []string) ([]models.PipelineVariable, error) {
				return c.Pipelines.ListDeploymentVariables(ctx, parents[0], parents[1], parents[2])
			},
		},
		conversion: drfaust92Conversion[deploymentVariableModel]{
			typeName:     deploymentVariableType,
			identifiedBy: []string{"workspace", "repository", "environment", "uuid"},
			convert: func(ctx context.Context, old drfaust92State) (deploymentVariableModel, diag.Diagnostics) {
				workspace, repository, environment := old.WorkspaceRepositoryAndEnvironment("deployment")

				return deploymentVariableModel{
					Workspace:      workspace,
					Repository:     repository,
					Environment:    environment,
					variableFields: drfaust92Variable(ctx, old),
				}, nil
			},
		},
	}
}

// environmentAttribute is the deployment environment a variable is in, which a change of replaces it.
func environmentAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The UUID of the deployment environment, in braces and in lowercase, as Bitbucket's list of the " +
			"repository's environments gives it. Changing it makes a new variable.",
		Required: true,
		Validators: []validator.String{
			stringvalidator.RegexMatches(lowercaseUUID, "must be a UUID in braces, in lowercase"),
			notTheAllZeroEnvironment{},
		},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// noEnvironment is the all-zero UUID, which Bitbucket refuses as an environment.
const noEnvironment = "{00000000-0000-0000-0000-000000000000}"

// notTheAllZeroEnvironment refuses the all-zero UUID, which Bitbucket refuses as an environment.
type notTheAllZeroEnvironment struct{}

func (notTheAllZeroEnvironment) Description(context.Context) string {
	return "not the all-zero UUID, which Bitbucket refuses as an environment"
}

func (v notTheAllZeroEnvironment) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (notTheAllZeroEnvironment) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.ValueString() == noEnvironment {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid environment",
			fmt.Sprintf("%s is the all-zero UUID, which Bitbucket refuses as an environment.", req.Path),
		)
	}
}
