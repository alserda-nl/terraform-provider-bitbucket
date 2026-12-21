package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// repositoryPipelineRunnerType is the resource's type.
const repositoryPipelineRunnerType = "bitbucket_repository_pipeline_runner"

// repositoryPipelineRunnerModel is bitbucket_repository_pipeline_runner's arguments and attributes.
type repositoryPipelineRunnerModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the runner is in.
	Repository types.String `tfsdk:"repository"`
	// runnerFields are the runner's own attributes.
	runnerFields
}

func (m *repositoryPipelineRunnerModel) runner() *runnerFields {
	return &m.runnerFields
}

func (m *repositoryPipelineRunnerModel) parents() []string {
	return []string{m.Workspace.ValueString(), m.Repository.ValueString()}
}

// newRepositoryPipelineRunnerResource is bitbucket_repository_pipeline_runner.
func newRepositoryPipelineRunnerResource() resource.Resource {
	return &runnerResource[repositoryPipelineRunnerModel, *repositoryPipelineRunnerModel]{
		kind: runnerKind{
			typeName: repositoryPipelineRunnerType,
			description: runnerDescription(
				"A repository's self-hosted runner",
				" It belongs to its repository alone: the workspace's runners and other repositories' do not include "+
					"it. Deleting the repository deletes its runners, also when Terraform replaces the repository; "+
					"create them in Bitbucket again and import them.",
			),
			parentAttributes: map[string]schema.Attribute{
				"workspace": workspaceAttributeWith(runnerMoveNote),
				"repository": schema.StringAttribute{
					MarkdownDescription: fmt.Sprintf("The repository's slug, as in bitbucket.org/acme/website. %s", runnerMoveNote),
					Required:            true,
					PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				},
			},
			importID: importID{
				resourceType: repositoryPipelineRunnerType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "repository"},
					{attribute: "uuid", uuid: true},
				},
			},
			read: func(ctx context.Context, c *client.Client, parents []string, uuid string) (*models.PipelineRunner, error) {
				return c.Pipelines.GetRepositoryRunner(ctx, parents[0], parents[1], uuid)
			},
			update: func(ctx context.Context, c *client.Client, parents []string, uuid string, runner models.PipelineRunnerRequest) (*models.PipelineRunner, error) {
				return c.Pipelines.UpdateRepositoryRunner(ctx, parents[0], parents[1], uuid, runner)
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, uuid string) error {
				return c.Pipelines.DeleteRepositoryRunner(ctx, parents[0], parents[1], uuid)
			},
		},
		conversion: repositoryPipelineRunnerConversion(),
	}
}

// repositoryPipelineRunnerConversion converts a repository's runner of DrFaust92's
// bitbucket_pipeline_runner, and refuses a workspace's, which has no repository.
func repositoryPipelineRunnerConversion() drfaust92Conversion[repositoryPipelineRunnerModel] {
	return drfaust92Conversion[repositoryPipelineRunnerModel]{
		typeName:     drfaust92RunnerType,
		identifiedBy: []string{"workspace", "repository", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (repositoryPipelineRunnerModel, diag.Diagnostics) {
			if old.StringAt("repository").IsNull() {
				return repositoryPipelineRunnerModel{}, otherRunnerKind(old, repositoryPipelineRunnerType, "a workspace", workspacePipelineRunnerType)
			}

			fields, diags := drfaust92Runner(ctx, old)

			return repositoryPipelineRunnerModel{
				Workspace:    old.WorkspaceAt("workspace"),
				Repository:   old.StringAt("repository"),
				runnerFields: fields,
			}, diags
		},
	}
}
