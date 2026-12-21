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

// workspaceRunnerType is the resource's type.
const workspaceRunnerType = "bitbucket_workspace_runner"

// workspaceRunnerModel is bitbucket_workspace_runner's arguments and attributes.
type workspaceRunnerModel struct {
	// Workspace is the workspace the runner is in.
	Workspace types.String `tfsdk:"workspace"`
	// runnerFields are the runner's own attributes.
	runnerFields
}

func (m *workspaceRunnerModel) runner() *runnerFields {
	return &m.runnerFields
}

func (m *workspaceRunnerModel) parents() []string {
	return []string{m.Workspace.ValueString()}
}

// newWorkspaceRunnerResource is bitbucket_workspace_runner.
func newWorkspaceRunnerResource() resource.Resource {
	return &runnerResource[workspaceRunnerModel, *workspaceRunnerModel]{
		kind: runnerKind{
			typeName:    workspaceRunnerType,
			description: runnerDescription("A workspace's self-hosted runner", ""),
			parentAttributes: map[string]schema.Attribute{
				"workspace": runnerParentAttribute("The workspace's slug, as in bitbucket.org/acme, or its UUID in braces.", lowercaseSlug{}),
			},
			importID: importID{
				resourceType: workspaceRunnerType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "uuid", uuid: true},
				},
			},
			read: func(ctx context.Context, c *client.Client, parents []string, uuid string) (*models.PipelineRunner, error) {
				return c.Pipelines.GetWorkspaceRunner(ctx, parents[0], uuid)
			},
			update: func(ctx context.Context, c *client.Client, parents []string, uuid string, runner models.PipelineRunnerRequest) (*models.PipelineRunner, error) {
				return c.Pipelines.UpdateWorkspaceRunner(ctx, parents[0], uuid, runner)
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, uuid string) error {
				return c.Pipelines.DeleteWorkspaceRunner(ctx, parents[0], uuid)
			},
		},
		conversion: workspaceRunnerConversion(),
	}
}

// workspaceRunnerConversion converts a workspace's runner of DrFaust92's bitbucket_pipeline_runner, one
// without a repository, and refuses a repository's.
func workspaceRunnerConversion() drfaust92Conversion[workspaceRunnerModel] {
	return drfaust92Conversion[workspaceRunnerModel]{
		typeName:     drfaust92RunnerType,
		identifiedBy: []string{"workspace", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (workspaceRunnerModel, diag.Diagnostics) {
			if !old.StringAt("repository").IsNull() {
				return workspaceRunnerModel{}, otherRunnerKind(old, workspaceRunnerType, "a repository", repositoryRunnerType)
			}

			fields, diags := drfaust92Runner(ctx, old)

			return workspaceRunnerModel{
				Workspace:    old.WorkspaceAt("workspace"),
				runnerFields: fields,
			}, diags
		},
	}
}
