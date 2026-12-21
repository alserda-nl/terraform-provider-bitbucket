package testacc

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// repositoryPipelineRunnerAddress is the test repository runner's address in the configuration.
const repositoryPipelineRunnerAddress = "bitbucket_repository_pipeline_runner.test"

func TestRepositoryPipelineRunner_IsImportedUpdatedAndDeleted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	runners := b.repositoryRunners(p.repository)
	runner := runners.addOutside(t, "tfacc build", "self.hosted", "linux", "tfacc.one")
	updated := b.repositoryPipelineRunnerConfig(p.repository, "tfacc deploy", `["linux", "self.hosted", "tfacc.two", "tfacc.three"]`)
	heldAsUpdated := runners.holds(runner.UUID, func(held *models.PipelineRunner) error {
		return errors.Join(
			expect(held.Name == "tfacc deploy", fmt.Sprintf("the new name, not %s", held.Name)),
			expect(sameLabels(held.Labels, "self.hosted", "linux", "tfacc.two", "tfacc.three"), fmt.Sprintf("the new labels, not %v", held.Labels)),
		)
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             runners.gone(runner.UUID),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryPipelineRunnerConfig(p.repository, "tfacc build", `["self.hosted", "linux", "tfacc.one"]`) + runners.importBlock(runner.UUID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryPipelineRunnerAddress, plancheck.ResourceActionNoop)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryPipelineRunnerAddress, "uuid", runner.UUID),
					resource.TestCheckResourceAttr(repositoryPipelineRunnerAddress, "oauth_client_id", runner.OAuthClient.ID),
					resource.TestCheckResourceAttr(repositoryPipelineRunnerAddress, "labels.#", "3"),
				),
			},
			{
				Config: updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryPipelineRunnerAddress, plancheck.ResourceActionUpdate)},
				},
				Check: heldAsUpdated,
			},
			{
				// Changed outside Terraform, the runner gets the configuration's name and labels back.
				PreConfig: func() { runners.changeOutside(t, runner.UUID) },
				Config:    updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryPipelineRunnerAddress, plancheck.ResourceActionUpdate)},
				},
				Check: heldAsUpdated,
			},
		},
	})
}

func TestRepositoryPipelineRunner_RefusesToCreateARunnerAndSaysWhy(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.repositoryPipelineRunnerConfig(p.repository, "tfacc refused", `["self.hosted", "linux"]`),
				ExpectError: wrappedMessage("Create the runner in Bitbucket and import it by its workspace, repository and UUID"),
			},
		},
	})
}

func TestRepositoryPipelineRunner_AsksForAnImportOfANewRunnerOnceItsRepositoryIsDeleted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	const repository = "tfacc-runner-repository"
	b.createRepositoryOutside(t, p, repository, "")
	runners := b.repositoryRunners(repository)
	runner := runners.addOutside(t, "tfacc deleted", "self.hosted", "linux")
	config := b.repositoryPipelineRunnerConfig(repository, "tfacc deleted", `["self.hosted", "linux"]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config + runners.importBlock(runner.UUID),
			},
			{
				// Deleting the repository deletes its runners.
				PreConfig: func() {
					require.NoError(t, b.client.Repositories.Delete(t.Context(), b.workspace, repository))
					require.NoError(t, runners.gone(runner.UUID)(nil))
				},
				Config:      config,
				ExpectError: wrappedMessage("Cannot create a runner"),
			},
		},
	})
}

func TestRepositoryPipelineRunner_RefusesToMoveARunnerToAnotherRepository(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	other := b.fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithSlug("other"),
	))
	runners := b.repositoryRunners(p.repository)
	runner := runners.addOutside(t, "tfacc moved", "self.hosted", "linux")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             runners.gone(runner.UUID),
		Steps: []resource.TestStep{
			{
				Config:             b.repositoryPipelineRunnerConfig(p.repository, "tfacc moved", `["self.hosted", "linux"]`),
				ResourceName:       repositoryPipelineRunnerAddress,
				ImportState:        true,
				ImportStateId:      runners.importID(runner.UUID),
				ImportStatePersist: true,
			},
			{
				Config:      b.repositoryPipelineRunnerConfig(other.Slug, "tfacc moved", `["self.hosted", "linux"]`),
				ExpectError: wrappedMessage("Cannot change a runner's repository"),
			},
		},
	})
}

// repositoryPipelineRunnerConfig is the test runner in repository, with name and labels in HCL.
func (b *backend) repositoryPipelineRunnerConfig(repository, name, labels string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) + resourceBlock(
		"bitbucket_repository_pipeline_runner",
		fmt.Sprintf("workspace = %q", b.workspace),
		fmt.Sprintf("repository = %q", repository),
		fmt.Sprintf("name = %q", name),
		fmt.Sprintf("labels = %s", labels),
	)
}

// repositoryRunners are the calls for the runners of repository, in the test workspace.
func (b *backend) repositoryRunners(repository string) runners {
	return runners{
		address: repositoryPipelineRunnerAddress,
		parents: []string{b.workspace, repository},
		create: func(ctx context.Context, runner models.PipelineRunnerRequest) (*models.PipelineRunner, error) {
			return b.client.Pipelines.CreateRepositoryRunner(ctx, b.workspace, repository, runner)
		},
		get: func(ctx context.Context, uuid string) (*models.PipelineRunner, error) {
			return b.client.Pipelines.GetRepositoryRunner(ctx, b.workspace, repository, uuid)
		},
		update: func(ctx context.Context, uuid string, runner models.PipelineRunnerRequest) (*models.PipelineRunner, error) {
			return b.client.Pipelines.UpdateRepositoryRunner(ctx, b.workspace, repository, uuid, runner)
		},
		remove: func(ctx context.Context, uuid string) error {
			return b.client.Pipelines.DeleteRepositoryRunner(ctx, b.workspace, repository, uuid)
		},
	}
}
