package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// repositoryVariableModel is bitbucket_repository_variable's arguments and attributes.
type repositoryVariableModel struct {
	// Workspace is the workspace of the variable's repository.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the variable's repository.
	Repository types.String `tfsdk:"repository"`
	// variableFields are the variable's own attributes.
	variableFields
}

func (m *repositoryVariableModel) variable() *variableFields {
	return &m.variableFields
}

func (m *repositoryVariableModel) parents() []string {
	return []string{m.Workspace.ValueString(), m.Repository.ValueString()}
}

// repositoryVariableType is the resource's type, the same as DrFaust92's.
const repositoryVariableType = "bitbucket_repository_variable"

// newRepositoryVariableResource is bitbucket_repository_variable.
func newRepositoryVariableResource() resource.Resource {
	return &variableResource[repositoryVariableModel, *repositoryVariableModel]{
		kind: variableKind{
			typeName: repositoryVariableType,
			what:     "repository variable",
			description: "A pipeline variable of a repository, which its builds get. A deployment environment's variable " +
				"with the same key wins over it, and it wins over a workspace's. Right after a repository is made, " +
				"Bitbucket can answer a variable's create with 404 for a few seconds; the provider then creates it " +
				"again at the `verify` interval, as many times as `verify` allows. " +
				"An API token needs the scopes `read:pipeline:bitbucket` and `admin:pipeline:bitbucket`.",
			parentAttributes: map[string]schema.Attribute{
				"workspace":  workspaceAttribute(),
				"repository": repositoryAttribute(),
			},
			importID: importID{
				resourceType: repositoryVariableType,
				drfaust92:    "workspace/repo-slug/KEY/{uuid}",
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "repository"},
					variableIDPart(),
				},
			},
			waitsForParent: true,
			create: func(ctx context.Context, c *client.Client, parents []string, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return c.Pipelines.CreateRepositoryVariable(ctx, parents[0], parents[1], variable)
			},
			read: func(ctx context.Context, c *client.Client, parents []string, uuid string) (*models.PipelineVariable, error) {
				return c.Pipelines.GetRepositoryVariable(ctx, parents[0], parents[1], uuid)
			},
			update: func(ctx context.Context, c *client.Client, parents []string, uuid string, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return c.Pipelines.UpdateRepositoryVariable(ctx, parents[0], parents[1], uuid, variable)
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, uuid string) error {
				return c.Pipelines.DeleteRepositoryVariable(ctx, parents[0], parents[1], uuid)
			},
			list: func(ctx context.Context, c *client.Client, parents []string) ([]models.PipelineVariable, error) {
				return c.Pipelines.ListRepositoryVariables(ctx, parents[0], parents[1])
			},
		},
		conversion: drfaust92Conversion[repositoryVariableModel]{
			typeName:     repositoryVariableType,
			identifiedBy: []string{"workspace", "repository", "uuid"},
			convert: func(ctx context.Context, old drfaust92State) (repositoryVariableModel, diag.Diagnostics) {
				workspace, repository := old.WorkspaceAndRepository("repository")

				return repositoryVariableModel{
					Workspace:      workspace,
					Repository:     repository,
					variableFields: drfaust92Variable(ctx, old),
				}, nil
			},
		},
	}
}
