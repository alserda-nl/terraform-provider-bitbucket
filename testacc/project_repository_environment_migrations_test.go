package testacc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestProjectRepositoryEnvironment_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			objects := movedObjectsOf(release.version)
			state := b.drfaust92ObjectsState(t, release, objects)
			ours := objects.ours(b.workspace)

			var last *terraformRun
			for _, route := range routes() {
				last = newTerraformRun(t)
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), ours)
			}

			// The last route's state is ours, with which the objects are destroyed. The configuration
			// holds no references, so the project, which must be empty, goes last.
			if b.againstTestWorkspace() {
				last.terraform("destroy", "-auto-approve", "-input=false",
					"-target=bitbucket_deployment_environment.environment",
					"-target=bitbucket_repository.repository",
				)
				last.terraform("destroy", "-auto-approve", "-input=false")
			}
		})
	}
}

// movedObjects are the project, repository and environment a migration test makes with DrFaust92's
// provider.
type movedObjects struct {
	// key is the project's key, which no other test of the run uses.
	key string
	// slug is the repository's name and slug, which no other test of the run uses.
	slug string
}

// The arguments the objects of every release share. Not website: DrFaust92's provider never sends it, so
// a configured one plans an update after the move.
const (
	movedDescription     = "Moved from DrFaust92's provider"
	movedLanguage        = "go"
	movedForkPolicy      = models.ForkPolicyNoPublicForks
	movedEnvironment     = "TFACC Review"
	movedEnvironmentType = models.DeploymentEnvironmentTypeTest
)

// movedObjectsOf returns the objects release's migration test makes.
func movedObjectsOf(release string) movedObjects {
	return movedObjects{
		key:  "TFACC_MOVED_" + strings.ReplaceAll(release, ".", "_"),
		slug: "tfacc-moved-" + strings.ReplaceAll(release, ".", "-"),
	}
}

// drfaust92Configuration is DrFaust92's configuration of the objects in workspace, in its own arguments,
// importing them with the environment's UUID: DrFaust92's creates do not wait for Bitbucket to show a new
// object, and fail when it does not yet.
func (o movedObjects) drfaust92Configuration(workspace, release, environmentUUID string) string {
	return terraformBlock(requiredProvider{name: "bitbucket", source: drfaust92Source, version: release}) + fmt.Sprintf(`
import {
  to = bitbucket_project.project
  id = "%[1]s/%[2]s"
}

import {
  to = bitbucket_repository.repository
  id = "%[1]s/%[5]s"
}

import {
  to = bitbucket_deployment.environment
  id = "%[1]s/%[5]s:%[10]s"
}

provider "bitbucket" {}

resource "bitbucket_project" "project" {
  owner       = %[1]q
  key         = %[2]q
  name        = %[3]q
  description = %[4]q
  is_private  = true
}

resource "bitbucket_repository" "repository" {
  owner             = %[1]q
  name              = %[5]q
  project_key       = bitbucket_project.project.key
  description       = %[4]q
  language          = %[6]q
  fork_policy       = %[7]q
  is_private        = true
  pipelines_enabled = true
}

resource "bitbucket_deployment" "environment" {
  repository = bitbucket_repository.repository.id
  name       = %[8]q
  stage      = %[9]q

  restrictions {
    admin_only = true
  }
}
`, workspace, o.key, nameOf(o.key), movedDescription, o.slug, movedLanguage, movedForkPolicy, movedEnvironment, movedEnvironmentType, environmentUUID)
}

// ours are the objects in our arguments, at the names DrFaust92's configuration gave them.
func (o movedObjects) ours(workspace string) []migrated {
	return []migrated{
		{
			resourceType: "bitbucket_project",
			name:         "project",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("key         = %q", o.key),
				fmt.Sprintf("name        = %q", nameOf(o.key)),
				fmt.Sprintf("description = %q", movedDescription),
				"is_private  = true",
			},
		},
		{
			resourceType: "bitbucket_repository",
			name:         "repository",
			arguments: []string{
				fmt.Sprintf("workspace         = %q", workspace),
				fmt.Sprintf("name              = %q", o.slug),
				fmt.Sprintf("project_key       = %q", o.key),
				fmt.Sprintf("description       = %q", movedDescription),
				fmt.Sprintf("language          = %q", movedLanguage),
				fmt.Sprintf("fork_policy       = %q", movedForkPolicy),
				"is_private        = true",
				"pipelines_enabled = true",
			},
		},
		{
			resourceType:  "bitbucket_deployment_environment",
			drfaust92Type: "bitbucket_deployment",
			name:          "environment",
			arguments: []string{
				fmt.Sprintf("workspace        = %q", workspace),
				fmt.Sprintf("repository       = %q", o.slug),
				fmt.Sprintf("name             = %q", movedEnvironment),
				fmt.Sprintf("environment_type = %q", movedEnvironmentType),
				"restrictions     = { admin_only = true }",
			},
		},
	}
}

// drfaust92ObjectsState returns the state DrFaust92 makes of the objects: against the test workspace
// DrFaust92's release from the Registry imports them, envDrFaust92State keeping a copy; against the fake
// the one testdata keeps, every ID since made up, with the fake seeded with what it names.
func (b *backend) drfaust92ObjectsState(t *testing.T, release drfaust92Release, objects movedObjects) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Objects(t, release.version)
	}

	run := newTerraformRun(t)
	t.Cleanup(func() { b.removeMovedObjects(t, objects) })
	environmentUUID := b.makeMovedObjects(t, objects)

	run.installDrFaust92(release.version)
	run.write("main.tf", objects.drfaust92Configuration(b.workspace, release.version, environmentUUID))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-objects-%s.json", release.version))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// makeMovedObjects makes the objects as DrFaust92's configuration has them, waiting until each shows,
// and returns the environment's UUID.
func (b *backend) makeMovedObjects(t *testing.T, objects movedObjects) string {
	t.Helper()

	_, err := b.client.Projects.Create(t.Context(), b.workspace, models.ProjectRequest{
		Key:         objects.key,
		Name:        nameOf(objects.key),
		Description: movedDescription,
		IsPrivate:   true,
	})
	require.NoError(t, err)

	// A repository's create is refused in a project Bitbucket does not show yet.
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Projects.Get(ctx, b.workspace, objects.key)
		return err
	})

	_, err = b.client.Repositories.Create(t.Context(), b.workspace, objects.slug, models.RepositoryRequest{
		SCM:         "git",
		IsPrivate:   true,
		Project:     &models.ProjectKey{Key: objects.key},
		Name:        objects.slug,
		Description: movedDescription,
		Language:    movedLanguage,
		ForkPolicy:  movedForkPolicy,
	})
	require.NoError(t, err)

	// The repository's first write can answer 404 as its reads can.
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Pipelines.UpdateConfig(ctx, b.workspace, objects.slug, models.PipelinesConfigRequest{Enabled: true})
		return err
	})

	environment, err := b.client.Deployments.CreateEnvironment(t.Context(), b.workspace, objects.slug, models.DeploymentEnvironmentRequest{
		Name:            movedEnvironment,
		EnvironmentType: models.DeploymentEnvironmentTypeName{Name: movedEnvironmentType},
		Restrictions:    &models.DeploymentEnvironmentRestrictionsRequest{AdminOnly: true},
	})
	require.NoError(t, err)

	untilShown(t, func(ctx context.Context) error {
		environments, err := b.client.Deployments.ListEnvironments(ctx, b.workspace, objects.slug)
		if err != nil {
			return err
		}

		if _, found := environmentNamed(environments, movedEnvironment); !found {
			return fmt.Errorf("repository %s lists no environment %s yet", objects.slug, movedEnvironment)
		}

		_, err = b.client.Deployments.GetEnvironment(ctx, b.workspace, objects.slug, environment.UUID)
		return err
	})

	return environment.UUID
}

// removeMovedObjects deletes what a failed migration left of the objects in the test workspace: the
// repository's delete takes its environments along.
func (b *backend) removeMovedObjects(t *testing.T, objects movedObjects) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	if err := b.client.Repositories.Delete(ctx, b.workspace, objects.slug); err != nil && !errors.Is(err, client.ErrNotFound) {
		t.Errorf("removing the repository %s: %v", objects.slug, err)
	}

	// Bitbucket can refuse a project's delete as non-empty for a moment after its last repository's.
	err := untilNoError(ctx, func(ctx context.Context) error {
		err := b.client.Projects.Delete(ctx, b.workspace, objects.key)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}

		return err
	})
	if err != nil {
		t.Errorf("removing the project %s: %v", objects.key, err)
	}
}

// seededDrFaust92Objects returns the state testdata keeps of release's objects, which DrFaust92 made in
// the test workspace, and seeds the fake with what it names.
func (b *backend) seededDrFaust92Objects(t *testing.T, release string) string {
	t.Helper()

	state, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-objects-%s.json", release)))
	require.NoError(t, err)

	var entries drfaust92Entries
	require.NoError(t, json.Unmarshal(state, &entries))

	attributes := func(resourceType string) map[string]any {
		i := slices.IndexFunc(entries.Resources, func(resource drfaust92Resource) bool { return resource.Type == resourceType })
		require.GreaterOrEqual(t, i, 0, "testdata holds no %s", resourceType)
		require.Len(t, entries.Resources[i].Instances, 1)

		return entries.Resources[i].Instances[0].Attributes
	}

	stated := attributes("bitbucket_project")
	project := fakebitbucket.NewProject(
		fakebitbucket.Project.WithWorkspace(b.seeded),
		fakebitbucket.Project.WithKey(stated["key"].(string)),
		fakebitbucket.Project.WithPrivate(stated["is_private"].(bool)),
	)
	project.UUID = stated["uuid"].(string)
	project.Name = stated["name"].(string)
	project.Description = stated["description"].(string)
	project = b.fake.SeedProject(project)

	stated = attributes("bitbucket_repository")
	repository := fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(stated["slug"].(string)),
	)
	repository.UUID = stated["uuid"].(string)
	repository.Name = stated["name"].(string)
	repository.Description = stated["description"].(string)
	repository.Language = stated["language"].(string)
	repository.ForkPolicy = stated["fork_policy"].(string)
	repository.IsPrivate = stated["is_private"].(bool)
	repository = b.fake.SeedRepository(repository)

	// Switched on through the fake's API, which makes the hidden default environments as Bitbucket does.
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	_, err = b.client.Pipelines.UpdateConfig(ctx, b.workspace, repository.Slug, models.PipelinesConfigRequest{Enabled: stated["pipelines_enabled"].(bool)})
	require.NoError(t, err)

	stated = attributes("bitbucket_deployment")
	environment := fakebitbucket.NewEnvironment(
		fakebitbucket.Environment.WithName(stated["name"].(string)),
		fakebitbucket.Environment.WithType(stated["stage"].(string)),
	)
	environment.UUID = stated["uuid"].(string)
	if restrictions, _ := stated["restrictions"].([]any); len(restrictions) == 1 {
		environment.Restrictions.AdminOnly, _ = restrictions[0].(map[string]any)["admin_only"].(bool)
	}
	b.fake.SeedEnvironment(repository, environment)

	return string(state)
}
