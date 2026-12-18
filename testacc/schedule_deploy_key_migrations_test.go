package testacc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestScheduleDeployKey_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			slug := "tfacc-keys-" + strings.ReplaceAll(release.version, ".", "-")
			state := b.drfaust92KeysState(t, release.version, slug)
			key, _ := stateAttributes(t, state, "bitbucket_deploy_key")["key"].(string)

			var last *terraformRun
			var lastRoute route
			for _, route := range routes() {
				last, lastRoute = newTerraformRun(t), route
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), keysOurs(b.workspace, slug, key, true, movedLabel))
			}

			// The moved state takes a change of each object: the schedule turns off in place, and a new label
			// makes a new key. Our destroy then deletes both.
			changed := keysOurs(b.workspace, slug, key, false, movedLabel+"-new")
			last.write("main.tf", ourConfiguration(lastRoute, release.version, changed)+b.providerBlock())
			last.terraform("apply", "-auto-approve", "-input=false")
			require.Empty(t, last.plannedChanges(), "the moved state should take a change")
			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// The schedule's custom pipeline and the key's label and comment in the migration test.
const (
	movedPipeline = "moved"
	movedLabel    = "moved"
	movedComment  = "moved@example.com"
)

// drfaust92KeysConfiguration is DrFaust92's configuration of a schedule and a deploy key in workspace's
// repository slug.
func drfaust92KeysConfiguration(workspace, release, slug, key string) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: release,
	}

	return terraformBlock(drfaust92) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_pipeline_schedule" "schedule" {
  workspace    = %[1]q
  repository   = %[2]q
  cron_pattern = %[3]q
  enabled      = true

  target {
    ref_name = "main"
    ref_type = "branch"

    selector {
      type    = "custom"
      pattern = %[4]q
    }
  }
}

resource "bitbucket_deploy_key" "key" {
  workspace  = %[1]q
  repository = %[2]q
  key        = %[5]q
  label      = %[6]q
}
`, workspace, slug, hourly, movedPipeline, key, movedLabel)
}

// keysOurs are the schedule and the key in our arguments, at the names DrFaust92's configuration gave them.
func keysOurs(workspace, slug, key string, enabled bool, label string) []migrated {
	return []migrated{
		{
			resourceType: "bitbucket_pipeline_schedule",
			name:         "schedule",
			arguments: []string{
				fmt.Sprintf("workspace    = %q", workspace),
				fmt.Sprintf("repository   = %q", slug),
				fmt.Sprintf("cron_pattern = %q", hourly),
				fmt.Sprintf("enabled      = %t", enabled),
				fmt.Sprintf(`target       = { ref_name = "main", ref_type = "branch", selector = { type = "custom", pattern = %q } }`, movedPipeline),
			},
		},
		{
			resourceType: "bitbucket_deploy_key",
			name:         "key",
			arguments: []string{
				fmt.Sprintf("workspace  = %q", workspace),
				fmt.Sprintf("repository = %q", slug),
				fmt.Sprintf("key        = %q", key),
				fmt.Sprintf("label      = %q", label),
			},
		},
	}
}

// drfaust92KeysState returns the state DrFaust92 makes of a schedule and a deploy key in repository slug:
// against the test workspace DrFaust92's release from the Registry makes them, envDrFaust92State keeping
// a copy; against the fake the one testdata keeps, with the fake seeded with what it names.
func (b *backend) drfaust92KeysState(t *testing.T, release, slug string) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Keys(t, release, slug)
	}

	t.Cleanup(func() { b.removeBranchesRepository(t, slug) })
	b.makeKeysRepository(t, slug)

	run := newTerraformRun(t)
	run.installDrFaust92(release)
	run.write("main.tf", drfaust92KeysConfiguration(b.workspace, release, slug, fmt.Sprintf("%s %s", fakebitbucket.NewEd25519Key(), movedComment)))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-keys-%s.json", release))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// makeKeysRepository makes repository slug in the tests' project with a first commit, which gives it
// its main branch, and waits until the commit shows.
func (b *backend) makeKeysRepository(t *testing.T, slug string) {
	t.Helper()

	_, err := b.client.Repositories.Create(t.Context(), b.workspace, slug, models.RepositoryRequest{
		SCM:       "git",
		IsPrivate: true,
		Project:   &models.ProjectKey{Key: testProjectKey},
	})
	require.NoError(t, err)

	// The repository's first write can answer 404 as its reads can.
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Source.CommitFiles(ctx, b.workspace, slug, models.CommitFiles{
			Files: map[string]string{testReadme: testReadmeContent},
		})
		return err
	})
	b.mainBranch(t, slug)
}

// seededDrFaust92Keys returns the state testdata keeps of release's schedule and deploy key, which
// DrFaust92 made in the test workspace, and seeds the fake with what it names.
func (b *backend) seededDrFaust92Keys(t *testing.T, release, slug string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-keys-%s.json", release)))
	require.NoError(t, err)
	state := string(data)

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(testProjectKey)))
	repository := b.fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(slug),
	))
	b.fake.SeedCommit(repository, models.CommitFiles{Files: map[string]string{testReadme: testReadmeContent}})

	stated := stateAttributes(t, state, "bitbucket_pipeline_schedule")
	target := stateBlock(t, stated, "target")
	selector := stateBlock(t, target, "selector")
	schedule := fakebitbucket.NewSchedule()
	schedule.UUID, _ = stated["uuid"].(string)
	schedule.CronPattern, _ = stated["cron_pattern"].(string)
	schedule.Enabled, _ = stated["enabled"].(bool)
	schedule.Target.RefName, _ = target["ref_name"].(string)
	schedule.Target.RefType, _ = target["ref_type"].(string)
	schedule.Target.Selector.Type, _ = selector["type"].(string)
	schedule.Target.Selector.Pattern, _ = selector["pattern"].(string)
	b.fake.SeedSchedule(repository, schedule)

	stated = stateAttributes(t, state, "bitbucket_deploy_key")
	key := fakebitbucket.NewDeployKey()
	key.ID, err = strconv.Atoi(stated["key_id"].(string))
	require.NoError(t, err)
	text, _ := stated["key"].(string)
	words := strings.Fields(text)
	require.Len(t, words, 3, "the moved key is its type, its base64 and a comment")
	key.Key, key.Comment = words[0]+" "+words[1], words[2]
	key.Label, _ = stated["label"].(string)
	b.fake.SeedDeployKey(repository, key)

	return state
}
