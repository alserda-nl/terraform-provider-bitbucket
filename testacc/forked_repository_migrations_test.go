package testacc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestForkedRepository_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			if !release.fork {
				t.Skipf("DrFaust92 %s cannot make a fork", release.version)
			}

			b := newBackend(t)
			moved := movedForkOf(release.version)
			state := b.drfaust92ForkState(t, release.version, moved)

			var last *terraformRun
			var lastRoute route
			for _, route := range routes() {
				last, lastRoute = newTerraformRun(t), route
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), moved.ours(b.workspace, ""))
			}

			// The moved state takes a change in place, a description, and our destroy then deletes the fork.
			last.write("main.tf", ourConfiguration(lastRoute, release.version, moved.ours(b.workspace, movedDescription))+b.providerBlock())
			last.terraform("apply", "-auto-approve", "-input=false")
			require.Empty(t, last.plannedChanges(), "the moved state should take a change")
			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// movedFork is the fork a release's migration test makes with DrFaust92's provider, and its parent.
type movedFork struct {
	// parent is the parent's name and slug, which no other test of the run uses.
	parent string
	// name is the fork's name and slug, which no other test of the run uses.
	name string
}

// movedForkOf returns the fork and parent of release's migration test.
func movedForkOf(release string) movedFork {
	suffix := strings.ReplaceAll(release, ".", "-")

	return movedFork{
		parent: "tfacc-forkparent-" + suffix,
		name:   "tfacc-forked-" + suffix,
	}
}

// drfaust92Configuration is DrFaust92's configuration of the fork in workspace.
func (m movedFork) drfaust92Configuration(workspace, release string) string {
	return terraformBlock(requiredProvider{name: "bitbucket", source: drfaust92Source, version: release}) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_forked_repository" "fork" {
  owner       = %[1]q
  name        = %[2]q
  project_key = %[3]q

  parent = {
    owner = %[1]q
    slug  = %[4]q
  }
}
`, workspace, m.name, testProjectKey, m.parent)
}

// ours is the fork in our arguments, named as DrFaust92's configuration names it.
func (m movedFork) ours(workspace, description string) []migrated {
	return []migrated{
		{
			resourceType: "bitbucket_forked_repository",
			name:         "fork",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("name        = %q", m.name),
				fmt.Sprintf("project_key = %q", testProjectKey),
				fmt.Sprintf("parent      = { workspace = %q, repository = %q }", workspace, m.parent),
				fmt.Sprintf("description = %q", description),
			},
		},
	}
}

// drfaust92ForkState returns DrFaust92's state of the fork: against the test workspace DrFaust92's
// release from the Registry makes it of a parent made for the test, envDrFaust92State keeping a copy;
// against the fake the one testdata keeps, with the fake seeded with the fork and its parent.
func (b *backend) drfaust92ForkState(t *testing.T, release string, moved movedFork) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Fork(t, release, moved)
	}

	t.Cleanup(func() {
		b.removeBranchesRepository(t, moved.name)
		b.removeBranchesRepository(t, moved.parent)
	})
	b.makeKeysRepository(t, moved.parent)

	run := newTerraformRun(t)
	run.installDrFaust92(release)
	run.write("main.tf", moved.drfaust92Configuration(b.workspace, release))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-fork-%s.json", release))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// seededDrFaust92Fork returns the state testdata keeps of release's fork, which DrFaust92 made in the
// test workspace, seeding the fake with its parent and forking it there: the state then names the fake's
// fork.
func (b *backend) seededDrFaust92Fork(t *testing.T, release string, moved movedFork) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-fork-%s.json", release)))
	require.NoError(t, err)
	stated := stateAttributes(t, string(data), "bitbucket_forked_repository")

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(testProjectKey)))
	parent := fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(moved.parent),
	)
	parent.Description, _ = stated["description"].(string)
	parent.Website, _ = stated["website"].(string)
	parent.Language, _ = stated["language"].(string)
	parent.ForkPolicy, _ = stated["fork_policy"].(string)
	b.fake.SeedRepository(parent)

	isPrivate, _ := stated["is_private"].(bool)
	fork, err := b.client.Repositories.Fork(t.Context(), b.workspace, moved.parent, models.ForkRequest{
		IsPrivate: isPrivate,
		Name:      moved.name,
		Project:   &models.ProjectKey{Key: testProjectKey},
	})
	require.NoError(t, err)

	uuid, _ := stated["uuid"].(string)

	return strings.ReplaceAll(string(data), uuid, fork.UUID)
}
