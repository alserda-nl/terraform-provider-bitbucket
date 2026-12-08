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

// workspaceVariableModel is bitbucket_workspace_variable's arguments and attributes.
type workspaceVariableModel struct {
	// Workspace is the workspace the variable is in.
	Workspace types.String `tfsdk:"workspace"`
	// variableFields are the variable's own attributes.
	variableFields
}

func (m *workspaceVariableModel) variable() *variableFields {
	return &m.variableFields
}

func (m *workspaceVariableModel) parents() []string {
	return []string{m.Workspace.ValueString()}
}

// workspaceVariableType is the resource's type, the same as DrFaust92's.
const workspaceVariableType = "bitbucket_workspace_variable"

// newWorkspaceVariableResource is bitbucket_workspace_variable.
func newWorkspaceVariableResource() resource.Resource {
	return &variableResource[workspaceVariableModel, *workspaceVariableModel]{
		kind: variableKind{
			typeName: workspaceVariableType,
			what:     "workspace variable",
			description: "A pipeline variable of a workspace, which every build in its repositories gets. A repository's " +
				"or a deployment environment's variable with the same key wins over it. " +
				"An API token needs the scopes `read:pipeline:bitbucket` and `admin:pipeline:bitbucket`.",
			parentAttributes: map[string]schema.Attribute{
				"workspace": workspaceAttribute(),
			},
			importID: importID{
				resourceType: workspaceVariableType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					variableIDPart(),
				},
			},
			create: func(ctx context.Context, c *client.Client, parents []string, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return c.Pipelines.CreateWorkspaceVariable(ctx, parents[0], variable)
			},
			read: func(ctx context.Context, c *client.Client, parents []string, uuid string) (*models.PipelineVariable, error) {
				return c.Pipelines.GetWorkspaceVariable(ctx, parents[0], uuid)
			},
			update: func(ctx context.Context, c *client.Client, parents []string, uuid string, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return c.Pipelines.UpdateWorkspaceVariable(ctx, parents[0], uuid, variable)
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, uuid string) error {
				return c.Pipelines.DeleteWorkspaceVariable(ctx, parents[0], uuid)
			},
			list: func(ctx context.Context, c *client.Client, parents []string) ([]models.PipelineVariable, error) {
				return c.Pipelines.ListWorkspaceVariables(ctx, parents[0])
			},
		},
		conversion: drfaust92Conversion[workspaceVariableModel]{
			typeName:     workspaceVariableType,
			identifiedBy: []string{"workspace", "uuid"},
			convert: func(ctx context.Context, old drfaust92State) (workspaceVariableModel, diag.Diagnostics) {
				return workspaceVariableModel{
					Workspace:      old.WorkspaceAt("workspace"),
					variableFields: drfaust92Variable(ctx, old),
				}, nil
			},
		},
	}
}
