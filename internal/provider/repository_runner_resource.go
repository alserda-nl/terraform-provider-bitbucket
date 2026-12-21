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

// repositoryRunnerType is the resource's type.
const repositoryRunnerType = "bitbucket_repository_runner"

// repositoryRunnerModel is bitbucket_repository_runner's arguments and attributes.
type repositoryRunnerModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the runner is in.
	Repository types.String `tfsdk:"repository"`
	// runnerFields are the runner's own attributes.
	runnerFields
}

func (m *repositoryRunnerModel) runner() *runnerFields {
	return &m.runnerFields
}

func (m *repositoryRunnerModel) parents() []string {
	return []string{m.Workspace.ValueString(), m.Repository.ValueString()}
}

// newRepositoryRunnerResource is bitbucket_repository_runner.
func newRepositoryRunnerResource() resource.Resource {
	return &runnerResource[repositoryRunnerModel, *repositoryRunnerModel]{
		kind: runnerKind{
			typeName: repositoryRunnerType,
			description: runnerDescription(
				"A repository's self-hosted runner",
				" It belongs to its repository alone: the workspace's runners and other repositories' do not include "+
					"it. Deleting the repository deletes its runners, also when Terraform replaces the repository; "+
					"create them in Bitbucket again and import them.",
			),
			parentAttributes: map[string]schema.Attribute{
				"workspace":  runnerParentAttribute("The workspace's slug, as in bitbucket.org/acme, or its UUID in braces.", lowercaseSlug{}),
				"repository": runnerParentAttribute("The repository's slug, as in bitbucket.org/acme/website."),
			},
			importID: importID{
				resourceType: repositoryRunnerType,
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
		conversion: repositoryRunnerConversion(),
	}
}

// repositoryRunnerConversion converts a repository's runner of DrFaust92's bitbucket_pipeline_runner,
// and refuses a workspace's, which has no repository.
func repositoryRunnerConversion() drfaust92Conversion[repositoryRunnerModel] {
	return drfaust92Conversion[repositoryRunnerModel]{
		typeName:     drfaust92RunnerType,
		identifiedBy: []string{"workspace", "repository", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (repositoryRunnerModel, diag.Diagnostics) {
			if old.StringAt("repository").IsNull() {
				return repositoryRunnerModel{}, otherRunnerKind(old, repositoryRunnerType, "a workspace", workspaceRunnerType)
			}

			fields, diags := drfaust92Runner(ctx, old)

			return repositoryRunnerModel{
				Workspace:    old.WorkspaceAt("workspace"),
				Repository:   old.StringAt("repository"),
				runnerFields: fields,
			}, diags
		},
	}
}
