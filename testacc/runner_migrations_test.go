package testacc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestRunners_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			if !release.runner {
				t.Skipf("DrFaust92 %s has no bitbucket_pipeline_runner", release.version)
			}

			b := newBackend(t)
			slug := fmt.Sprintf("tfacc-runners-%s", strings.ReplaceAll(release.version, ".", "-"))
			state := b.drfaust92RunnersState(t, release, slug)

			var last *terraformRun
			var lastRoute route
			for _, route := range routes() {
				last, lastRoute = newTerraformRun(t), route
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), runnersOurs(b.workspace, slug, "tfacc moved"))
			}

			last.write("main.tf", ourConfiguration(lastRoute, release.version, runnersOurs(b.workspace, slug, "tfacc renamed"))+b.providerBlock())
			require.Len(t, last.plannedChanges(), 2, "a new name should change both runners")

			last.terraform("apply", "-auto-approve", "-input=false")
			require.Empty(t, last.plannedChanges(), "the moved state should take a change")
			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// drfaust92RunnersConfiguration is DrFaust92's configuration of a runner of workspace and one of its
// repository slug.
func drfaust92RunnersConfiguration(release drfaust92Release, workspace, slug string) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: release.version,
	}

	return terraformBlock(drfaust92) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_pipeline_runner" "workspace" {
  workspace = %[1]q
  name      = "tfacc moved"
  labels    = ["self.hosted", "linux", "tfacc.moved"]
}

resource "bitbucket_pipeline_runner" "repository" {
  workspace  = %[1]q
  repository = %[2]q
  name       = "tfacc moved"
  labels     = ["self.hosted", "linux"]
}
`, workspace, slug)
}

// runnersOurs are the moved runners in our arguments, named name.
func runnersOurs(workspace, slug, name string) []migrated {
	return []migrated{
		{
			resourceType:  "bitbucket_workspace_pipeline_runner",
			drfaust92Type: "bitbucket_pipeline_runner",
			name:          "workspace",
			arguments: []string{
				fmt.Sprintf("workspace = %q", workspace),
				fmt.Sprintf("name      = %q", name),
				`labels    = ["self.hosted", "linux", "tfacc.moved"]`,
			},
		},
		{
			resourceType:  "bitbucket_repository_pipeline_runner",
			drfaust92Type: "bitbucket_pipeline_runner",
			name:          "repository",
			arguments: []string{
				fmt.Sprintf("workspace  = %q", workspace),
				fmt.Sprintf("repository = %q", slug),
				fmt.Sprintf("name       = %q", name),
				`labels     = ["self.hosted", "linux"]`,
			},
		},
	}
}

// drfaust92RunnersState returns DrFaust92's state of the moved runners: against the test workspace
// DrFaust92's release from the Registry makes them, envDrFaust92State keeping a copy; against the
// fake the one testdata keeps, with the fake seeded with what it names.
func (b *backend) drfaust92RunnersState(t *testing.T, release drfaust92Release, slug string) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Runners(t, release, slug)
	}

	// Deleting the repository deletes its runner.
	t.Cleanup(func() { b.removeBranchesRepository(t, slug) })
	_, err := b.client.Repositories.Create(t.Context(), b.workspace, slug, models.RepositoryRequest{
		SCM:       "git",
		IsPrivate: true,
		Project:   &models.ProjectKey{Key: testProjectKey},
	})
	require.NoError(t, err)

	// Bitbucket can answer 404 for a new repository for a while, and DrFaust92 writes to it at once.
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Pipelines.ListRepositoryRunners(ctx, b.workspace, slug)
		return err
	})

	run := newTerraformRun(t)
	run.installDrFaust92(release.version)
	run.write("main.tf", drfaust92RunnersConfiguration(release, b.workspace, slug))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	data, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	state := string(data)

	// The workspace's runner outlives the repository, so it gets a cleanup of its own.
	if uuid, _ := stateInstances(t, state, "bitbucket_pipeline_runner")["workspace"]["uuid"].(string); uuid != "" {
		t.Cleanup(func() { b.removeWorkspaceRunner(t, uuid) })
	}

	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-runners-%s.json", release.version))
		require.NoError(t, os.WriteFile(kept, data, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return state
}

// removeWorkspaceRunner deletes the test workspace's runner at uuid, unless the test did.
func (b *backend) removeWorkspaceRunner(t *testing.T, uuid string) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	if err := b.client.Pipelines.DeleteWorkspaceRunner(ctx, b.workspace, uuid); err != nil && !errors.Is(err, client.ErrNotFound) {
		t.Errorf("removing runner %s: %v", uuid, err)
	}
}

// seededDrFaust92Runners returns the state testdata keeps of release's runners, which DrFaust92 made in
// the test workspace, and seeds the fake with what it names.
func (b *backend) seededDrFaust92Runners(t *testing.T, release drfaust92Release, slug string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-runners-%s.json", release.version)))
	require.NoError(t, err)
	state := string(data)

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(testProjectKey)))
	repository := b.fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(slug),
	))

	for _, attributes := range stateInstances(t, state, "bitbucket_pipeline_runner") {
		runner := fakebitbucket.NewRunner()
		runner.UUID, _ = attributes["uuid"].(string)
		runner.Name, _ = attributes["name"].(string)
		runner.OAuthClient.ID, _ = attributes["oauth_client_id"].(string)
		labels, _ := attributes["labels"].([]any)
		runner.Labels = make([]string, len(labels))
		for i, label := range labels {
			runner.Labels[i], _ = label.(string)
		}

		if inRepository, _ := attributes["repository"].(string); inRepository != "" {
			b.fake.SeedRepositoryRunner(repository, runner)
			continue
		}

		b.fake.SeedWorkspaceRunner(b.seeded, runner)
	}

	return state
}
