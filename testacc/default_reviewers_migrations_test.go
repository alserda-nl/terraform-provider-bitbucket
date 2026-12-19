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

func TestDefaultReviewers_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			moved := movedReviewersOf(release.version)
			state := b.drfaust92ReviewersState(t, moved)
			reviewer := movedReviewer(t, state)

			var last *terraformRun
			for _, route := range routes() {
				last = newTerraformRun(t)
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), reviewersOurs(b.workspace, moved, reviewer))
			}

			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// movedReviewers names the objects of a release's migration test, which every release's test makes in
// the one workspace.
type movedReviewers struct {
	// release is DrFaust92's release.
	release string
	// projectKey is the key of the project, which holds the repository.
	projectKey string
	// slug is the repository's slug.
	slug string
}

// movedReviewersOf names release's objects.
func movedReviewersOf(release string) movedReviewers {
	return movedReviewers{
		release:    release,
		projectKey: fmt.Sprintf("REVIEWERS%s", strings.ReplaceAll(release, ".", "")),
		slug:       fmt.Sprintf("moved-reviewers-%s", strings.ReplaceAll(release, ".", "-")),
	}
}

// drfaust92ReviewersConfiguration is DrFaust92's configuration of the default reviewers of the moved
// repository and project, reviewer being the one.
func drfaust92ReviewersConfiguration(workspace string, moved movedReviewers, reviewer string) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: moved.release,
	}

	return terraformBlock(drfaust92) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_default_reviewers" "reviewers" {
  owner      = %[1]q
  repository = %[2]q
  reviewers  = [%[4]q]
}

resource "bitbucket_project_default_reviewers" "reviewers" {
  workspace = %[1]q
  project   = %[3]q
  reviewers = [%[4]q]
}
`, workspace, moved.slug, moved.projectKey, reviewer)
}

// reviewersOurs are the moved default reviewers in our arguments.
func reviewersOurs(workspace string, moved movedReviewers, reviewer string) []migrated {
	return []migrated{
		{
			resourceType:  "bitbucket_repository_default_reviewers",
			drfaust92Type: "bitbucket_default_reviewers",
			name:          "reviewers",
			arguments: []string{
				fmt.Sprintf("workspace  = %q", workspace),
				fmt.Sprintf("repository = %q", moved.slug),
				fmt.Sprintf("reviewers  = [%q]", reviewer),
			},
		},
		{
			resourceType: "bitbucket_project_default_reviewers",
			name:         "reviewers",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("project_key = %q", moved.projectKey),
				fmt.Sprintf("reviewers   = [%q]", reviewer),
			},
		},
	}
}

// movedReviewer returns the one reviewer of the repository's default reviewers in DrFaust92's state.
func movedReviewer(t *testing.T, state string) string {
	t.Helper()

	reviewers, _ := stateAttributes(t, state, "bitbucket_default_reviewers")["reviewers"].([]any)
	require.Len(t, reviewers, 1, "DrFaust92's state should hold the one reviewer")
	reviewer, _ := reviewers[0].(string)

	return reviewer
}

// drfaust92ReviewersState returns DrFaust92's state of the moved default reviewers: against the test
// workspace DrFaust92's release from the Registry makes them, the login account the reviewer, in a new
// project and repository, envDrFaust92State keeping a copy; against the fake the one testdata keeps,
// with the fake seeded with what it names.
func (b *backend) drfaust92ReviewersState(t *testing.T, moved movedReviewers) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Reviewers(t, moved)
	}

	t.Cleanup(func() { b.removeMovedReviewers(t, moved) })
	b.makeMovedReviewersParents(t, moved)

	run := newTerraformRun(t)
	run.installDrFaust92(moved.release)
	run.write("main.tf", drfaust92ReviewersConfiguration(b.workspace, moved, b.loginAccount(t)))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)

	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-reviewers-%s.json", moved.release))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// makeMovedReviewersParents makes the moved project and its repository, and waits until both default
// reviewer lists show, as DrFaust92 writes them at once.
func (b *backend) makeMovedReviewersParents(t *testing.T, moved movedReviewers) {
	t.Helper()

	_, err := b.client.Projects.Create(t.Context(), b.workspace, models.ProjectRequest{
		Key:       moved.projectKey,
		Name:      nameOf(moved.projectKey),
		IsPrivate: true,
	})
	require.NoError(t, err)

	// A repository's create is refused in a project Bitbucket does not show yet.
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Repositories.Create(ctx, b.workspace, moved.slug, models.RepositoryRequest{
			SCM:       "git",
			IsPrivate: true,
			Project:   &models.ProjectKey{Key: moved.projectKey},
		})
		return err
	})

	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.PullRequests.ListDefaultReviewers(ctx, b.workspace, moved.slug)
		if err != nil {
			return err
		}

		_, err = b.client.Projects.ListDefaultReviewers(ctx, b.workspace, moved.projectKey)
		return err
	})
}

// removeMovedReviewers deletes what a migration test left in the test workspace: its repository, then
// its project, each delete taking the default reviewers along.
func (b *backend) removeMovedReviewers(t *testing.T, moved movedReviewers) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	if err := b.client.Repositories.Delete(ctx, b.workspace, moved.slug); err != nil && !errors.Is(err, client.ErrNotFound) {
		t.Errorf("removing the repository %s: %v", moved.slug, err)
	}

	// A project refuses its delete while Bitbucket still shows the repository in it.
	err := untilNoError(ctx, func(ctx context.Context) error {
		err := b.client.Projects.Delete(ctx, b.workspace, moved.projectKey)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}

		return err
	})
	if err != nil {
		t.Errorf("removing the project %s: %v", moved.projectKey, err)
	}
}

// seededDrFaust92Reviewers returns the state testdata keeps of release's default reviewers, which
// DrFaust92 made in the test workspace, and seeds the fake with what it names.
func (b *backend) seededDrFaust92Reviewers(t *testing.T, moved movedReviewers) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-reviewers-%s.json", moved.release)))
	require.NoError(t, err)
	state := string(data)

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(moved.projectKey)))
	repository := b.fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(moved.slug),
	))

	reviewer := fakebitbucket.NewAccount()
	reviewer.UUID = movedReviewer(t, state)
	b.fake.SeedWorkspaceMember(b.seeded, reviewer)
	b.fake.GrantRepositoryAccess(repository, reviewer)

	_, err = b.client.PullRequests.AddDefaultReviewer(t.Context(), b.workspace, moved.slug, reviewer.UUID)
	require.NoError(t, err)
	_, err = b.client.Projects.AddDefaultReviewer(t.Context(), b.workspace, moved.projectKey, reviewer.UUID)
	require.NoError(t, err)

	return state
}
