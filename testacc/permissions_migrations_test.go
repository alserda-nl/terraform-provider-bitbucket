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

func TestPermissions_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			moved := movedPermissionsOf(release.version)
			state := b.drfaust92PermissionsState(t, moved)
			user, group := movedSubjects(t, state)

			var last *terraformRun
			for _, route := range routes() {
				last = newTerraformRun(t)
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), permissionsOurs(b.workspace, moved, user, group))
			}

			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// movedPermissions names the objects of a release's migration test, which every release's test makes
// in the one workspace.
type movedPermissions struct {
	// release is DrFaust92's release.
	release string
	// projectKey is the key of the project, which holds the repository.
	projectKey string
	// slug is the repository's slug.
	slug string
}

// movedPermissionsOf names release's objects.
func movedPermissionsOf(release string) movedPermissions {
	return movedPermissions{
		release:    release,
		projectKey: fmt.Sprintf("PERMISSIONS%s", strings.ReplaceAll(release, ".", "")),
		slug:       fmt.Sprintf("moved-permissions-%s", strings.ReplaceAll(release, ".", "-")),
	}
}

// The permissions the migration tests grant, one a type.
const (
	movedRepositoryUserPermission  = models.PermissionWrite
	movedRepositoryGroupPermission = models.PermissionRead
	movedProjectUserPermission     = models.PermissionCreateRepo
	movedProjectGroupPermission    = models.PermissionWrite
)

// drfaust92PermissionsConfiguration is DrFaust92's configuration of the four permissions of user and
// group on the moved repository and project.
func drfaust92PermissionsConfiguration(workspace string, moved movedPermissions, user, group string) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: moved.release,
	}

	return terraformBlock(drfaust92) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_repository_user_permission" "permission" {
  workspace  = %[1]q
  repo_slug  = %[2]q
  user_id    = %[4]q
  permission = %[6]q
}

resource "bitbucket_repository_group_permission" "permission" {
  workspace  = %[1]q
  repo_slug  = %[2]q
  group_slug = %[5]q
  permission = %[7]q
}

resource "bitbucket_project_user_permission" "permission" {
  workspace   = %[1]q
  project_key = %[3]q
  user_id     = %[4]q
  permission  = %[8]q
}

resource "bitbucket_project_group_permission" "permission" {
  workspace   = %[1]q
  project_key = %[3]q
  group_slug  = %[5]q
  permission  = %[9]q
}
`,
		workspace,
		moved.slug,
		moved.projectKey,
		user,
		group,
		movedRepositoryUserPermission,
		movedRepositoryGroupPermission,
		movedProjectUserPermission,
		movedProjectGroupPermission,
	)
}

// permissionsOurs are the moved permissions in our arguments.
func permissionsOurs(workspace string, moved movedPermissions, user, group string) []migrated {
	return []migrated{
		{
			resourceType: repositoryUserPermission,
			name:         "permission",
			arguments: []string{
				fmt.Sprintf("workspace  = %q", workspace),
				fmt.Sprintf("repository = %q", moved.slug),
				fmt.Sprintf("user_id    = %q", user),
				fmt.Sprintf("permission = %q", movedRepositoryUserPermission),
			},
		},
		{
			resourceType: repositoryGroupPermission,
			name:         "permission",
			arguments: []string{
				fmt.Sprintf("workspace  = %q", workspace),
				fmt.Sprintf("repository = %q", moved.slug),
				fmt.Sprintf("group_slug = %q", group),
				fmt.Sprintf("permission = %q", movedRepositoryGroupPermission),
			},
		},
		{
			resourceType: projectUserPermission,
			name:         "permission",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("project_key = %q", moved.projectKey),
				fmt.Sprintf("user_id     = %q", user),
				fmt.Sprintf("permission  = %q", movedProjectUserPermission),
			},
		},
		{
			resourceType: projectGroupPermission,
			name:         "permission",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("project_key = %q", moved.projectKey),
				fmt.Sprintf("group_slug  = %q", group),
				fmt.Sprintf("permission  = %q", movedProjectGroupPermission),
			},
		},
	}
}

// movedSubjects returns the user and the group of the permissions in DrFaust92's state.
func movedSubjects(t *testing.T, state string) (string, string) {
	t.Helper()

	user, _ := stateAttributes(t, state, repositoryUserPermission)["user_id"].(string)
	group, _ := stateAttributes(t, state, repositoryGroupPermission)["group_slug"].(string)
	require.NotEmpty(t, user, "DrFaust92's state should hold the user")
	require.NotEmpty(t, group, "DrFaust92's state should hold the group")

	return user, group
}

// drfaust92PermissionsState returns DrFaust92's state of the moved permissions: against the test
// workspace DrFaust92's release from the Registry grants them, to the login account and the test group,
// on a new project and repository, envDrFaust92State keeping a copy; against the fake the one testdata
// keeps, with the fake seeded with what it names.
func (b *backend) drfaust92PermissionsState(t *testing.T, moved movedPermissions) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Permissions(t, moved)
	}

	me := b.loginAccount(t)
	group := b.testGroup(t)
	t.Cleanup(func() { b.removeMovedPermissions(t, moved) })
	b.makeMovedPermissionsParents(t, moved, me)

	run := newTerraformRun(t)
	run.installDrFaust92(moved.release)
	run.write("main.tf", drfaust92PermissionsConfiguration(b.workspace, moved, me, group))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)

	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-permissions-%s.json", moved.release))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// makeMovedPermissionsParents makes the moved project and its repository, and waits until both answer
// the permission of me, as DrFaust92 writes the permissions at once.
func (b *backend) makeMovedPermissionsParents(t *testing.T, moved movedPermissions, me string) {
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
		_, err := b.client.Repositories.GetUserPermission(ctx, b.workspace, moved.slug, me)
		if err != nil {
			return err
		}

		_, err = b.client.Projects.GetUserPermission(ctx, b.workspace, moved.projectKey, me)
		return err
	})
}

// removeMovedPermissions deletes what a migration test left in the test workspace: its repository, then
// its project, each delete taking its permissions along.
func (b *backend) removeMovedPermissions(t *testing.T, moved movedPermissions) {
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

// seededDrFaust92Permissions returns the state testdata keeps of release's permissions, which DrFaust92
// granted in the test workspace, and seeds the fake with what it names.
func (b *backend) seededDrFaust92Permissions(t *testing.T, moved movedPermissions) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-permissions-%s.json", moved.release)))
	require.NoError(t, err)
	state := string(data)
	user, group := movedSubjects(t, state)

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(moved.projectKey)))
	b.fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(moved.slug),
	))
	member := fakebitbucket.NewAccount()
	member.UUID = user
	b.fake.SeedWorkspaceMember(b.seeded, member)
	b.fake.SeedGroup(fakebitbucket.NewGroup(fakebitbucket.Group.WithWorkspace(b.seeded), fakebitbucket.Group.WithSlug(group)))

	ctx := t.Context()
	_, err = b.client.Repositories.UpdateUserPermission(ctx, b.workspace, moved.slug, user, movedRepositoryUserPermission)
	require.NoError(t, err)
	_, err = b.client.Repositories.UpdateGroupPermission(ctx, b.workspace, moved.slug, group, movedRepositoryGroupPermission)
	require.NoError(t, err)
	_, err = b.client.Projects.UpdateUserPermission(ctx, b.workspace, moved.projectKey, user, movedProjectUserPermission)
	require.NoError(t, err)
	_, err = b.client.Projects.UpdateGroupPermission(ctx, b.workspace, moved.projectKey, group, movedProjectGroupPermission)
	require.NoError(t, err)

	return state
}
