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

func TestProjectModelWorkspaceWebhook_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			moved := movedProjectHooksOf(release)
			state := b.drfaust92ProjectHooksState(t, moved)

			var last *terraformRun
			var lastRoute route
			for _, route := range routes() {
				last, lastRoute = newTerraformRun(t), route
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), projectHooksOurs(b.workspace, moved, true))
			}

			// DrFaust92 made the unchecked hook with certificate checks off, which our default turns on.
			last.write("main.tf", ourConfiguration(lastRoute, release.version, projectHooksOurs(b.workspace, moved, false))+b.providerBlock())
			changes := last.plannedChanges()
			require.Len(t, changes, 1, "leaving skip_cert_verification out should change the unchecked hook")
			require.Contains(t, changes[0].address, "unchecked")

			last.terraform("apply", "-auto-approve", "-input=false")
			require.Empty(t, last.plannedChanges(), "the moved state should take a change")
			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// movedProjectHooks names the objects of a release's migration test: the project of the model, and the
// start of the URLs of the workspace's hooks, which every release's test makes in the one workspace.
type movedProjectHooks struct {
	// release is DrFaust92's release.
	release drfaust92Release
	// projectKey is the key of the model's project.
	projectKey string
	// url is the start of the hooks' URLs.
	url string
}

// movedProjectHooksOf names release's objects.
func movedProjectHooksOf(release drfaust92Release) movedProjectHooks {
	return movedProjectHooks{
		release:    release,
		projectKey: fmt.Sprintf("MOVED%s", strings.ReplaceAll(release.version, ".", "")),
		url:        fmt.Sprintf("%s-%s", movedWebhookURL, strings.ReplaceAll(release.version, ".", "-")),
	}
}

// drfaust92ProjectHooksConfiguration is DrFaust92's configuration of the moved model and hooks in
// workspace, the model's branch types each at Bitbucket's default but feature's prefix.
func drfaust92ProjectHooksConfiguration(workspace string, moved movedProjectHooks) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: moved.release.version,
	}

	configuration := terraformBlock(drfaust92) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_project_branching_model" "model" {
  workspace = %[1]q
  project   = %[2]q

  development {
    name = %[3]q
  }
  production {
    enabled        = true
    use_mainbranch = true
  }
  branch_type {
    kind    = "feature"
    enabled = true
    prefix  = %[4]q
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

resource "bitbucket_workspace_hook" "hook" {
  workspace              = %[1]q
  url                    = %[5]q
  description            = "Moved"
  events                 = ["repo:created", "repo:push"]
  secret                 = %[6]q
  skip_cert_verification = false
}

resource "bitbucket_workspace_hook" "unchecked" {
  workspace   = %[1]q
  url         = "%[5]s/unchecked"
  description = "Unchecked"
  events      = ["repo:created"]
}
`, workspace, moved.projectKey, movedDevelopment, movedFeaturePrefix, moved.url, movedSecret)

	if !moved.release.writeOnly {
		return configuration
	}

	return configuration + fmt.Sprintf(`
resource "bitbucket_workspace_hook" "write_only" {
  workspace              = %[1]q
  url                    = "%[2]s/write-only"
  description            = "Write-only"
  events                 = ["repo:created"]
  secret_wo              = %[3]q
  secret_wo_version      = "1"
  skip_cert_verification = false
}
`, workspace, moved.url, movedSecret)
}

// projectHooksOurs are the moved model and hooks in our arguments; unchecked says whether the unchecked
// hook keeps its certificate checks off, as DrFaust92 made it.
func projectHooksOurs(workspace string, moved movedProjectHooks, unchecked bool) []migrated {
	uncheckedArguments := []string{
		fmt.Sprintf("workspace   = %q", workspace),
		fmt.Sprintf("url         = \"%s/unchecked\"", moved.url),
		`description = "Unchecked"`,
		`events      = ["repo:created"]`,
	}
	if unchecked {
		uncheckedArguments = append(uncheckedArguments, "skip_cert_verification = true")
	}

	ours := []migrated{
		{
			resourceType: "bitbucket_project_branching_model",
			name:         "model",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("project_key = %q", moved.projectKey),
				fmt.Sprintf("development = { name = %q }", movedDevelopment),
				"production  = { enabled = true, use_mainbranch = true }",
				fmt.Sprintf("branch_type = [{ kind = \"feature\", prefix = %q }]", movedFeaturePrefix),
			},
		},
		{
			resourceType:  "bitbucket_workspace_webhook",
			drfaust92Type: "bitbucket_workspace_hook",
			name:          "hook",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("url         = %q", moved.url),
				`description = "Moved"`,
				`events      = ["repo:created", "repo:push"]`,
				fmt.Sprintf("secret      = %q", movedSecret),
			},
		},
		{
			resourceType:  "bitbucket_workspace_webhook",
			drfaust92Type: "bitbucket_workspace_hook",
			name:          "unchecked",
			arguments:     uncheckedArguments,
		},
	}

	if !moved.release.writeOnly {
		return ours
	}

	return slices.Concat(ours, []migrated{
		{
			resourceType:  "bitbucket_workspace_webhook",
			drfaust92Type: "bitbucket_workspace_hook",
			name:          "write_only",
			arguments: []string{
				fmt.Sprintf("workspace         = %q", workspace),
				fmt.Sprintf("url               = \"%s/write-only\"", moved.url),
				`description       = "Write-only"`,
				`events            = ["repo:created"]`,
				fmt.Sprintf("secret_wo         = %q", movedSecret),
				"secret_wo_version = 1",
			},
		},
	})
}

// drfaust92ProjectHooksState returns DrFaust92's state of the moved model and hooks: against the test
// workspace DrFaust92's release from the Registry makes them in a new project, envDrFaust92State keeping
// a copy; against the fake the one testdata keeps, with the fake seeded with what it names.
func (b *backend) drfaust92ProjectHooksState(t *testing.T, moved movedProjectHooks) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92ProjectHooks(t, moved)
	}

	t.Cleanup(func() { b.removeMovedProjectHooks(t, moved) })
	_, err := b.client.Projects.Create(t.Context(), b.workspace, models.ProjectRequest{
		Key:       moved.projectKey,
		Name:      nameOf(moved.projectKey),
		IsPrivate: true,
	})
	require.NoError(t, err)

	// Bitbucket can answer 404 for a new project's model for a while, and DrFaust92 writes it at once.
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.BranchingModel.GetProjectSettings(ctx, b.workspace, moved.projectKey)
		return err
	})

	run := newTerraformRun(t)
	run.installDrFaust92(moved.release.version)
	run.write("main.tf", drfaust92ProjectHooksConfiguration(b.workspace, moved))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)

	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-projecthooks-%s.json", moved.release.version))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// removeMovedProjectHooks deletes what a migration test left in the test workspace: the hooks to its
// URLs and its project, whose delete takes the model along.
func (b *backend) removeMovedProjectHooks(t *testing.T, moved movedProjectHooks) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	webhooks, err := b.client.Webhooks.ListWorkspaceWebhooks(ctx, b.workspace)
	if err != nil {
		t.Errorf("listing the workspace's webhooks: %v", err)
	}

	for _, webhook := range webhooks {
		if !strings.HasPrefix(webhook.URL, moved.url) {
			continue
		}

		if err := b.client.Webhooks.DeleteWorkspaceWebhook(ctx, b.workspace, webhook.UUID); err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing the webhook to %s: %v", webhook.URL, err)
		}
	}

	if err := b.client.Projects.Delete(ctx, b.workspace, moved.projectKey); err != nil && !errors.Is(err, client.ErrNotFound) {
		t.Errorf("removing the project %s: %v", moved.projectKey, err)
	}
}

// seededDrFaust92ProjectHooks returns the state testdata keeps of release's model and hooks, which
// DrFaust92 made in the test workspace, and seeds the fake with what it names.
func (b *backend) seededDrFaust92ProjectHooks(t *testing.T, moved movedProjectHooks) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-projecthooks-%s.json", moved.release.version)))
	require.NoError(t, err)
	state := string(data)

	b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(moved.projectKey)))
	_, err = b.client.BranchingModel.UpdateProjectSettings(
		t.Context(),
		b.workspace,
		moved.projectKey,
		drfaust92ModelUpdate(t, stateAttributes(t, state, "bitbucket_project_branching_model")),
	)
	require.NoError(t, err)

	for _, attributes := range stateInstances(t, state, "bitbucket_workspace_hook") {
		b.seedMovedWorkspaceWebhook(t, attributes)
	}

	return state
}

// seedMovedWorkspaceWebhook seeds the fake's workspace with a hook of DrFaust92's state, its secret set
// when the state says so.
func (b *backend) seedMovedWorkspaceWebhook(t *testing.T, attributes map[string]any) {
	t.Helper()

	var webhook models.WebhookSubscription
	data, err := json.Marshal(attributes)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &webhook))
	b.fake.SeedWorkspaceWebhook(b.seeded, webhook)

	if set, _ := attributes["secret_set"].(bool); set {
		b.workspaceHooks().setSecret(t, webhook.URL, movedSecret)
	}
}
