package testacc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestCommitFileModelRestriction_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			slug := "tfacc-branches-" + strings.ReplaceAll(release.version, ".", "-")
			state := b.drfaust92BranchesState(t, release.version, slug)
			branch, _ := stateAttributes(t, state, "bitbucket_commit_file")["branch"].(string)
			group := movedGroup(t, state)
			ours := branchesOurs(b.workspace, slug, branch, group, movedValues{
				content:       movedFileContent,
				featurePrefix: movedFeaturePrefix,
				pattern:       movedPattern,
			})

			var last *terraformRun
			var lastRoute route
			for _, route := range routes() {
				last, lastRoute = newTerraformRun(t), route
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), ours)
			}

			// The moved state takes a change of each object. Our destroy then deletes the restriction, puts
			// back Bitbucket's default model and leaves the file.
			changed := branchesOurs(b.workspace, slug, branch, group, movedValues{
				content:       movedFileContent + "Changed after the move.\n",
				featurePrefix: "features/",
				pattern:       "hotfix/*",
			})
			last.write("main.tf", ourConfiguration(lastRoute, release.version, changed)+b.providerBlock())
			last.terraform("apply", "-auto-approve", "-input=false")
			require.Empty(t, last.plannedChanges(), "the moved state should take a change")
			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// The objects of the migration test: a file and a model DrFaust92 makes, and a restriction it imports,
// which excepts the test group.
const (
	movedFile          = "MOVED.md"
	movedFileContent   = "# Moved from DrFaust92's provider\n"
	movedCommitMessage = "Add MOVED.md"
	movedCommitAuthor  = "Terraform <terraform@example.com>"
	movedDevelopment   = "develop"
	movedFeaturePrefix = "feat/"
	movedKind          = "restrict_merges"
	movedPattern       = "release/*"
)

// drfaust92BranchesConfiguration is DrFaust92's configuration of the objects in workspace's repository
// slug, importing the restriction by its id, as DrFaust92's creates do not wait for Bitbucket to show a
// new object; the commit file has no import that keeps its attributes.
func drfaust92BranchesConfiguration(workspace, release, slug, branch, group string, restrictionID int) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: release,
	}

	return terraformBlock(drfaust92) + fmt.Sprintf(`
import {
  to = bitbucket_branch_restriction.restriction
  id = "%[1]s/%[2]s/%[3]d"
}

provider "bitbucket" {}

resource "bitbucket_commit_file" "file" {
  workspace      = %[1]q
  repo_slug      = %[2]q
  branch         = %[4]q
  filename       = %[5]q
  content        = %[6]q
  commit_message = %[7]q
  commit_author  = %[8]q
}

resource "bitbucket_branching_model" "model" {
  owner      = %[1]q
  repository = %[2]q

  development {
    name = %[9]q
  }
  production {
    enabled        = true
    use_mainbranch = true
  }
  branch_type {
    kind    = "feature"
    enabled = true
    prefix  = %[10]q
  }
  branch_type {
    kind    = "bugfix"
    enabled = true
    prefix  = "bugfix/"
  }
  branch_type {
    kind    = "release"
    enabled = true
    prefix  = "release/"
  }
  branch_type {
    kind    = "hotfix"
    enabled = true
    prefix  = "hotfix/"
  }
}

resource "bitbucket_branch_restriction" "restriction" {
  owner      = %[1]q
  repository = %[2]q
  kind       = %[11]q
  pattern    = %[12]q

  groups {
    owner = %[1]q
    slug  = %[13]q
  }
}
`, workspace, slug, restrictionID, branch, movedFile, movedFileContent, movedCommitMessage, movedCommitAuthor,
		movedDevelopment, movedFeaturePrefix, movedKind, movedPattern, group)
}

// movedValues are the arguments of the moved objects that the test changes after the move.
type movedValues struct {
	content       string
	featurePrefix string
	pattern       string
}

// branchesOurs are the objects in our arguments, at the names DrFaust92's configuration gave them, the
// model leaving out the branch types at Bitbucket's defaults.
func branchesOurs(workspace, slug, branch, group string, values movedValues) []migrated {
	return []migrated{
		{
			resourceType: "bitbucket_commit_file",
			name:         "file",
			arguments: []string{
				fmt.Sprintf("workspace      = %q", workspace),
				fmt.Sprintf("repository     = %q", slug),
				fmt.Sprintf("branch         = %q", branch),
				fmt.Sprintf("path           = %q", movedFile),
				fmt.Sprintf("content        = %q", values.content),
				fmt.Sprintf("commit_message = %q", movedCommitMessage),
				fmt.Sprintf("commit_author  = %q", movedCommitAuthor),
			},
		},
		{
			resourceType:  "bitbucket_repository_branching_model",
			drfaust92Type: "bitbucket_branching_model",
			name:          "model",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("repository  = %q", slug),
				fmt.Sprintf("development = { name = %q }", movedDevelopment),
				"production  = { enabled = true, use_mainbranch = true }",
				fmt.Sprintf("branch_type = [{ kind = \"feature\", prefix = %q }]", values.featurePrefix),
			},
		},
		{
			resourceType: "bitbucket_branch_restriction",
			name:         "restriction",
			arguments: []string{
				fmt.Sprintf("workspace  = %q", workspace),
				fmt.Sprintf("repository = %q", slug),
				fmt.Sprintf("kind       = %q", movedKind),
				fmt.Sprintf("pattern    = %q", values.pattern),
				fmt.Sprintf("groups     = [%q]", group),
			},
		},
	}
}

// drfaust92BranchesState returns the state DrFaust92 makes of the objects in repository slug: against
// the test workspace DrFaust92's release from the Registry commits the file, makes the model and imports
// the restriction, envDrFaust92State keeping a copy; against the fake the one testdata keeps, with the
// fake seeded with what it names.
func (b *backend) drfaust92BranchesState(t *testing.T, release, slug string) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Branches(t, release, slug)
	}

	group := b.testGroup(t)
	t.Cleanup(func() { b.removeBranchesRepository(t, slug) })
	branch, restrictionID := b.makeBranchesRepository(t, slug, group)

	run := newTerraformRun(t)
	run.installDrFaust92(release)
	run.write("main.tf", drfaust92BranchesConfiguration(b.workspace, release, slug, branch, group, restrictionID))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-branches-%s.json", release))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// makeBranchesRepository makes repository slug in the tests' project, with a first commit, the
// development branch, group's write permission and the restriction, waiting until each shows, and
// returns the main branch and the restriction's id.
func (b *backend) makeBranchesRepository(t *testing.T, slug, group string) (string, int) {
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
	mainBranch := b.mainBranch(t, slug)

	_, err = b.client.Refs.CreateBranch(t.Context(), b.workspace, slug, models.BranchRequest{
		Name:   movedDevelopment,
		Target: models.BranchTarget{Hash: mainBranch},
	})
	require.NoError(t, err)
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Refs.GetBranch(ctx, b.workspace, slug, movedDevelopment)
		return err
	})

	// Bitbucket refuses to except a group that may not write to the repository.
	_, err = b.client.Repositories.UpdateGroupPermission(t.Context(), b.workspace, slug, group, models.PermissionWrite)
	require.NoError(t, err)

	return mainBranch, b.restrictOutside(t, slug, models.BranchRestrictionRequest{
		BranchMatchKind: models.BranchMatchKindGlob,
		Groups:          []models.GroupSlug{{Slug: group}},
		Kind:            movedKind,
		Pattern:         movedPattern,
	})
}

// removeBranchesRepository deletes the repository of a migration test, which takes its model and
// restriction along.
func (b *backend) removeBranchesRepository(t *testing.T, slug string) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	if err := b.client.Repositories.Delete(ctx, b.workspace, slug); err != nil && !errors.Is(err, client.ErrNotFound) {
		t.Errorf("removing the repository %s: %v", slug, err)
	}
}

// seededDrFaust92Branches returns the state testdata keeps of release's objects, which DrFaust92 made in
// the test workspace, and seeds the fake with what it names.
func (b *backend) seededDrFaust92Branches(t *testing.T, release, slug string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-branches-%s.json", release)))
	require.NoError(t, err)
	state := string(data)

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(testProjectKey)))
	repository := b.fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(slug),
	))
	b.fake.SeedCommit(repository, models.CommitFiles{Files: map[string]string{testReadme: testReadmeContent}})

	file := stateAttributes(t, state, "bitbucket_commit_file")
	branch, _ := file["branch"].(string)
	content, _ := file["content"].(string)
	b.fake.SeedCommit(repository, models.CommitFiles{
		Branch: branch,
		Files:  map[string]string{movedFile: content},
	})

	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	_, err = b.client.Refs.CreateBranch(ctx, b.workspace, slug, models.BranchRequest{
		Name:   movedDevelopment,
		Target: models.BranchTarget{Hash: branch},
	})
	require.NoError(t, err)

	// The model goes through the fake's API, which switches the repository off its project's model.
	_, err = b.client.BranchingModel.UpdateSettings(ctx, b.workspace, slug, drfaust92ModelUpdate(t, stateAttributes(t, state, "bitbucket_branching_model")))
	require.NoError(t, err)

	// The fake refuses to except a group that may not write to the repository.
	group := b.fake.SeedGroup(fakebitbucket.NewGroup(
		fakebitbucket.Group.WithWorkspace(b.seeded),
		fakebitbucket.Group.WithSlug(movedGroup(t, state)),
	))
	_, err = b.client.Repositories.UpdateGroupPermission(ctx, b.workspace, slug, group.Slug, models.PermissionWrite)
	require.NoError(t, err)

	stated := stateAttributes(t, state, "bitbucket_branch_restriction")
	restriction := fakebitbucket.NewBranchRestriction(
		fakebitbucket.BranchRestriction.WithKind(stated["kind"].(string)),
		fakebitbucket.BranchRestriction.WithGroups(group),
	)
	restriction.Pattern, _ = stated["pattern"].(string)
	restriction.ID, err = strconv.Atoi(stated["id"].(string))
	require.NoError(t, err)
	b.fake.SeedBranchRestriction(repository, restriction)

	return state
}

// movedGroup returns the slug of the group the moved restriction excepts in DrFaust92's state.
func movedGroup(t *testing.T, state string) string {
	t.Helper()

	groups, _ := stateAttributes(t, state, "bitbucket_branch_restriction")["groups"].([]any)
	require.Len(t, groups, 1, "the moved restriction's groups")
	group, _ := groups[0].(map[string]any)
	slug, _ := group["slug"].(string)

	return slug
}

// drfaust92ModelUpdate is the update that makes the model DrFaust92's state holds.
func drfaust92ModelUpdate(t *testing.T, stated map[string]any) models.BranchingModelSettingsUpdate {
	t.Helper()

	branch := func(held map[string]any) *models.BranchingModelBranchUpdate {
		useMainBranch, _ := held["use_mainbranch"].(bool)
		update := &models.BranchingModelBranchUpdate{UseMainBranch: &useMainBranch}
		if name, _ := held["name"].(string); name != "" {
			update.Name = &name
		}
		if enabled, found := held["enabled"].(bool); found {
			update.Enabled = &enabled
		}

		return update
	}

	update := models.BranchingModelSettingsUpdate{
		Development: branch(stateBlock(t, stated, "development")),
		Production:  branch(stateBlock(t, stated, "production")),
	}

	types, _ := stated["branch_type"].([]any)
	for _, listed := range types {
		held, _ := listed.(map[string]any)
		kind, _ := held["kind"].(string)
		enabled, _ := held["enabled"].(bool)
		prefix, _ := held["prefix"].(string)
		update.BranchTypes = append(update.BranchTypes, models.BranchType{
			Kind:    kind,
			Enabled: enabled,
			Prefix:  prefix,
		})
	}

	return update
}

// stateBlock returns the one entry of a block a DrFaust92 state keeps as a list of one.
func stateBlock(t *testing.T, attributes map[string]any, name string) map[string]any {
	t.Helper()

	blocks, _ := attributes[name].([]any)
	require.Len(t, blocks, 1, "the %s block", name)
	block, _ := blocks[0].(map[string]any)

	return block
}

// stateAttributes returns the attributes of the one instance of resourceType in a state DrFaust92 wrote.
func stateAttributes(t *testing.T, state, resourceType string) map[string]any {
	t.Helper()

	var entries drfaust92Entries
	require.NoError(t, json.Unmarshal([]byte(state), &entries))

	i := slices.IndexFunc(entries.Resources, func(resource drfaust92Resource) bool { return resource.Type == resourceType })
	require.GreaterOrEqual(t, i, 0, "the state holds no %s", resourceType)
	require.Len(t, entries.Resources[i].Instances, 1)

	return entries.Resources[i].Instances[0].Attributes
}
