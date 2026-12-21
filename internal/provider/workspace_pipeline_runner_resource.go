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

// workspacePipelineRunnerType is the resource's type.
const workspacePipelineRunnerType = "bitbucket_workspace_pipeline_runner"

// workspacePipelineRunnerModel is bitbucket_workspace_pipeline_runner's arguments and attributes.
type workspacePipelineRunnerModel struct {
	// Workspace is the workspace the runner is in.
	Workspace types.String `tfsdk:"workspace"`
	// runnerFields are the runner's own attributes.
	runnerFields
}

func (m *workspacePipelineRunnerModel) runner() *runnerFields {
	return &m.runnerFields
}

func (m *workspacePipelineRunnerModel) parents() []string {
	return []string{m.Workspace.ValueString()}
}

// newWorkspacePipelineRunnerResource is bitbucket_workspace_pipeline_runner.
func newWorkspacePipelineRunnerResource() resource.Resource {
	return &runnerResource[workspacePipelineRunnerModel, *workspacePipelineRunnerModel]{
		kind: runnerKind{
			typeName:    workspacePipelineRunnerType,
			description: runnerDescription("A workspace's self-hosted runner", ""),
			parentAttributes: map[string]schema.Attribute{
				"workspace": runnerParentAttribute("The workspace's slug, as in bitbucket.org/acme, or its UUID in braces.", lowercaseSlug{}),
			},
			importID: importID{
				resourceType: workspacePipelineRunnerType,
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
		conversion: workspacePipelineRunnerConversion(),
	}
}

// workspacePipelineRunnerConversion converts a workspace's runner of DrFaust92's
// bitbucket_pipeline_runner, one without a repository, and refuses a repository's.
func workspacePipelineRunnerConversion() drfaust92Conversion[workspacePipelineRunnerModel] {
	return drfaust92Conversion[workspacePipelineRunnerModel]{
		typeName:     drfaust92RunnerType,
		identifiedBy: []string{"workspace", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (workspacePipelineRunnerModel, diag.Diagnostics) {
			if !old.StringAt("repository").IsNull() {
				return workspacePipelineRunnerModel{}, otherRunnerKind(old, workspacePipelineRunnerType, "a repository", repositoryPipelineRunnerType)
			}

			fields, diags := drfaust92Runner(ctx, old)

			return workspacePipelineRunnerModel{
				Workspace:    old.WorkspaceAt("workspace"),
				runnerFields: fields,
			}, diags
		},
	}
}
