package testacc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestWebhookKeyPair_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			moved := movedWebhooksOf(release)
			state := b.drfaust92WebhooksState(t, release, moved)
			pairs := movedPairsOf(t, state)

			var last *terraformRun
			var lastRoute route
			for _, route := range routes() {
				last, lastRoute = newTerraformRun(t), route
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), webhooksOurs(b.workspace, moved, pairs, true))
			}

			// DrFaust92 made the unchecked webhook with certificate checks off, which our default turns on.
			last.write("main.tf", ourConfiguration(lastRoute, release.version, webhooksOurs(b.workspace, moved, pairs, false))+b.providerBlock())
			changes := last.plannedChanges()
			require.Len(t, changes, 1, "leaving skip_cert_verification out should change the unchecked webhook")
			require.Contains(t, changes[0].address, "unchecked")

			last.terraform("apply", "-auto-approve", "-input=false")
			require.Empty(t, last.plannedChanges(), "the moved state should take a change")
			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// The moved webhooks' secret and the URL they send to.
const (
	movedSecret     = "moved-secret"
	movedWebhookURL = "https://example.com/moved"
)

// movedWebhooks names the repositories of a release's migration test: the webhooks and the plain pair in
// one, the write-only pair in another, as a repository holds one pair.
type movedWebhooks struct {
	// release is DrFaust92's release.
	release drfaust92Release
	// slug is the repository of the webhooks and the plain pair.
	slug string
	// writeOnlySlug is the write-only pair's repository, empty for a release without write-only arguments.
	writeOnlySlug string
}

// movedWebhooksOf names release's repositories.
func movedWebhooksOf(release drfaust92Release) movedWebhooks {
	slug := fmt.Sprintf("tfacc-hooks-%s", strings.ReplaceAll(release.version, ".", "-"))
	moved := movedWebhooks{
		release: release,
		slug:    slug,
	}
	if release.writeOnly {
		moved.writeOnlySlug = fmt.Sprintf("%s-wo", slug)
	}

	return moved
}

// movedPair is a pair of DrFaust92's state, as our configuration repeats it.
type movedPair struct {
	// privateKey is the private key the state holds, empty for a write-only one.
	privateKey string
	// publicKey is the public key the state holds.
	publicKey string
}

// movedPairsOf returns the pairs of DrFaust92's state by their names.
func movedPairsOf(t *testing.T, state string) map[string]movedPair {
	t.Helper()

	pairs := map[string]movedPair{}
	for name, attributes := range stateInstances(t, state, "bitbucket_pipeline_ssh_key") {
		privateKey, _ := attributes["private_key"].(string)
		publicKey, _ := attributes["public_key"].(string)
		pairs[name] = movedPair{
			privateKey: privateKey,
			publicKey:  publicKey,
		}
	}

	return pairs
}

// drfaust92WebhooksConfiguration is DrFaust92's configuration of the moved webhooks and pairs in workspace,
// with the pairs' keys.
func drfaust92WebhooksConfiguration(workspace string, moved movedWebhooks, plain, writeOnly models.PipelineSSHKeyPairRequest) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: moved.release.version,
	}

	configuration := terraformBlock(drfaust92) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_hook" "hook" {
  owner                  = %[1]q
  repository             = %[2]q
  url                    = %[3]q
  description            = "Moved"
  events                 = ["repo:push", "pullrequest:fulfilled"]
  secret                 = %[4]q
  skip_cert_verification = false
}

resource "bitbucket_hook" "unchecked" {
  owner       = %[1]q
  repository  = %[2]q
  url         = "%[3]s/unchecked"
  description = "Unchecked"
  events      = ["repo:push"]
}

resource "bitbucket_pipeline_ssh_key" "pair" {
  workspace   = %[1]q
  repository  = %[2]q
  private_key = %[5]q
  public_key  = %[6]q
}
`, workspace, moved.slug, movedWebhookURL, movedSecret, plain.PrivateKey, plain.PublicKey)
	if moved.writeOnlySlug == "" {
		return configuration
	}

	return configuration + fmt.Sprintf(`
resource "bitbucket_hook" "write_only" {
  owner                  = %[1]q
  repository             = %[2]q
  url                    = "%[3]s/write-only"
  description            = "Write-only"
  events                 = ["repo:push"]
  secret_wo              = %[4]q
  secret_wo_version      = "1"
  skip_cert_verification = false
}

resource "bitbucket_pipeline_ssh_key" "write_only" {
  workspace              = %[1]q
  repository             = %[5]q
  private_key_wo         = %[6]q
  private_key_wo_version = "1"
  public_key             = %[7]q
}
`, workspace, moved.slug, movedWebhookURL, movedSecret, moved.writeOnlySlug, writeOnly.PrivateKey, writeOnly.PublicKey)
}

// webhooksOurs are the moved webhooks and pairs in our arguments; unchecked says whether the unchecked webhook
// keeps its certificate checks off, as DrFaust92 made it.
func webhooksOurs(workspace string, moved movedWebhooks, pairs map[string]movedPair, unchecked bool) []migrated {
	uncheckedArguments := []string{
		fmt.Sprintf("workspace   = %q", workspace),
		fmt.Sprintf("repository  = %q", moved.slug),
		fmt.Sprintf("url         = \"%s/unchecked\"", movedWebhookURL),
		`description = "Unchecked"`,
		`events      = ["repo:push"]`,
	}
	if unchecked {
		uncheckedArguments = append(uncheckedArguments, "skip_cert_verification = true")
	}

	ours := []migrated{
		{
			resourceType:  "bitbucket_webhook",
			drfaust92Type: "bitbucket_hook",
			name:          "hook",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("repository  = %q", moved.slug),
				fmt.Sprintf("url         = %q", movedWebhookURL),
				`description = "Moved"`,
				`events      = ["repo:push", "pullrequest:fulfilled"]`,
				fmt.Sprintf("secret      = %q", movedSecret),
			},
		},
		{
			resourceType:  "bitbucket_webhook",
			drfaust92Type: "bitbucket_hook",
			name:          "unchecked",
			arguments:     uncheckedArguments,
		},
		{
			resourceType:  "bitbucket_pipeline_ssh_key_pair",
			drfaust92Type: "bitbucket_pipeline_ssh_key",
			name:          "pair",
			arguments: []string{
				fmt.Sprintf("workspace   = %q", workspace),
				fmt.Sprintf("repository  = %q", moved.slug),
				fmt.Sprintf("private_key = %q", pairs["pair"].privateKey),
				fmt.Sprintf("public_key  = %q", pairs["pair"].publicKey),
			},
		},
	}

	if moved.writeOnlySlug == "" {
		return ours
	}

	return slices.Concat(ours, []migrated{
		{
			resourceType:  "bitbucket_webhook",
			drfaust92Type: "bitbucket_hook",
			name:          "write_only",
			arguments: []string{
				fmt.Sprintf("workspace         = %q", workspace),
				fmt.Sprintf("repository        = %q", moved.slug),
				fmt.Sprintf("url               = \"%s/write-only\"", movedWebhookURL),
				`description       = "Write-only"`,
				`events            = ["repo:push"]`,
				fmt.Sprintf("secret_wo         = %q", movedSecret),
				"secret_wo_version = 1",
			},
		},
		// The key the version sent stays in Bitbucket: a plan that keeps the version sends none.
		{
			resourceType:  "bitbucket_pipeline_ssh_key_pair",
			drfaust92Type: "bitbucket_pipeline_ssh_key",
			name:          "write_only",
			arguments: []string{
				fmt.Sprintf("workspace              = %q", workspace),
				fmt.Sprintf("repository             = %q", moved.writeOnlySlug),
				fmt.Sprintf("private_key_wo         = %q", fakebitbucket.NewSSHKeyPair().PrivateKey),
				"private_key_wo_version = 1",
			},
		},
	})
}

// drfaust92WebhooksState returns DrFaust92's state of the moved webhooks and pairs: against the test
// workspace DrFaust92's release from the Registry makes them, envDrFaust92State keeping a copy;
// against the fake the one testdata keeps, with the fake seeded with what it names.
func (b *backend) drfaust92WebhooksState(t *testing.T, release drfaust92Release, moved movedWebhooks) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Webhooks(t, moved)
	}

	for _, slug := range moved.slugs() {
		t.Cleanup(func() { b.removeBranchesRepository(t, slug) })
		_, err := b.client.Repositories.Create(t.Context(), b.workspace, slug, models.RepositoryRequest{
			SCM:       "git",
			IsPrivate: true,
			Project:   &models.ProjectKey{Key: testProjectKey},
		})
		require.NoError(t, err)

		// Bitbucket can answer 404 for a new repository for a while, and DrFaust92 writes to it at once.
		untilShown(t, func(ctx context.Context) error {
			_, err := b.client.Webhooks.ListRepositoryWebhooks(ctx, b.workspace, slug)
			return err
		})
	}

	run := newTerraformRun(t)
	run.installDrFaust92(release.version)
	run.write("main.tf", drfaust92WebhooksConfiguration(b.workspace, moved, fakebitbucket.NewSSHKeyPair(), fakebitbucket.NewSSHKeyPair()))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-hooks-%s.json", release.version))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// slugs are the repositories the moved webhooks and pairs are in.
func (m movedWebhooks) slugs() []string {
	if m.writeOnlySlug == "" {
		return []string{m.slug}
	}

	return []string{m.slug, m.writeOnlySlug}
}

// seededDrFaust92Webhooks returns the state testdata keeps of the moved webhooks and pairs, which DrFaust92
// made in the test workspace, and seeds the fake with what it names.
func (b *backend) seededDrFaust92Webhooks(t *testing.T, moved movedWebhooks) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-hooks-%s.json", moved.release.version)))
	require.NoError(t, err)
	state := string(data)

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(testProjectKey)))
	repositories := map[string]models.Repository{}
	for _, slug := range moved.slugs() {
		repositories[slug] = b.fake.SeedRepository(fakebitbucket.NewRepository(
			fakebitbucket.Repository.WithWorkspace(b.seeded),
			fakebitbucket.Repository.WithProject(project),
			fakebitbucket.Repository.WithSlug(slug),
		))
	}

	for _, attributes := range stateInstances(t, state, "bitbucket_hook") {
		repository, _ := attributes["repository"].(string)
		b.seedMovedWebhook(t, repositories[repository], attributes)
	}

	for _, attributes := range stateInstances(t, state, "bitbucket_pipeline_ssh_key") {
		repository, _ := attributes["repository"].(string)
		privateKey, _ := attributes["private_key"].(string)
		publicKey, _ := attributes["public_key"].(string)
		_, err := b.client.Pipelines.PutSSHKeyPair(t.Context(), b.workspace, repository, models.PipelineSSHKeyPairRequest{
			// The write-only pair's private key is in no state; the fake stores whatever it is sent.
			PrivateKey: cmp.Or(privateKey, "write-only"),
			PublicKey:  publicKey,
		})
		require.NoError(t, err)
	}

	return state
}

// seedMovedWebhook seeds the fake's repository with a webhook of DrFaust92's state, its secret set when the
// state says so.
func (b *backend) seedMovedWebhook(t *testing.T, repository models.Repository, attributes map[string]any) {
	t.Helper()

	var webhook models.WebhookSubscription
	data, err := json.Marshal(attributes)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &webhook))
	b.fake.SeedRepositoryWebhook(repository, webhook)

	if set, _ := attributes["secret_set"].(bool); set {
		secret := movedSecret
		_, err := b.client.Webhooks.UpdateRepositoryWebhook(t.Context(), b.workspace, repository.Slug, webhook.UUID, models.WebhookSubscriptionRequest{
			Active:               webhook.Active,
			Description:          webhook.Description,
			Events:               webhook.Events,
			HistoryEnabled:       webhook.HistoryEnabled,
			Secret:               &secret,
			SkipCertVerification: webhook.SkipCertVerification,
			URL:                  webhook.URL,
		})
		require.NoError(t, err)
	}
}

// stateInstances returns the attributes of each resource of resourceType in a state, by its name.
func stateInstances(t *testing.T, state, resourceType string) map[string]map[string]any {
	t.Helper()

	var entries drfaust92Entries
	require.NoError(t, json.Unmarshal([]byte(state), &entries))

	instances := map[string]map[string]any{}
	for _, resource := range entries.Resources {
		if resource.Type != resourceType {
			continue
		}

		require.Len(t, resource.Instances, 1)
		instances[resource.Name] = resource.Instances[0].Attributes
	}

	return instances
}
