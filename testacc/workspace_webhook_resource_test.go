package testacc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// workspaceWebhookAddress is the test workspace webhook's address in the configuration.
const workspaceWebhookAddress = "bitbucket_workspace_webhook.test"

func TestWorkspaceWebhook_IsCreatedImportedUpdatedAndDeleted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	hooks := b.workspaceHooks()
	url := webhookURL(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             hooks.gone(url),
		Steps: []resource.TestStep{
			{
				Config: b.workspaceWebhookConfig(url, `["repo:push", "repo:created"]`, `description = "Repositories"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(workspaceWebhookAddress, "description", "Repositories"),
					resource.TestCheckResourceAttr(workspaceWebhookAddress, "active", "true"),
					resource.TestCheckResourceAttr(workspaceWebhookAddress, "skip_cert_verification", "false"),
					resource.TestCheckResourceAttr(workspaceWebhookAddress, "history_enabled", "false"),
					resource.TestCheckResourceAttr(workspaceWebhookAddress, "secret_set", "false"),
					resource.TestCheckResourceAttrSet(workspaceWebhookAddress, "uuid"),
					hooks.holds(func(held *models.WebhookSubscription) error {
						return errors.Join(
							expect(held.URL == url, fmt.Sprintf("the URL %s, not %s", url, held.URL)),
							expect(slices.Equal(held.Events, []string{"repo:created", "repo:push"}), fmt.Sprintf("the events, not %v", held.Events)),
							expect(held.Active && !held.SkipCertVerification && !held.SecretSet, "an active webhook with certificate checks and no secret"),
						)
					}),
				),
			},
			{
				Config:                               b.workspaceWebhookConfig(url, `["repo:push", "repo:created"]`, `description = "Repositories"`),
				ResourceName:                         workspaceWebhookAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return fmt.Sprintf("%s/%s", b.workspace, state.RootModule().Resources[workspaceWebhookAddress].Primary.Attributes["uuid"]), nil
				},
			},
			{
				// The events only a workspace's webhooks take.
				Config: b.workspaceWebhookConfig(
					url,
					`["project:updated", "repo:deleted", "repo:imported", "repo:transfer"]`,
					`description = "Projects"`,
					"active = false",
					"skip_cert_verification = true",
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(workspaceWebhookAddress, plancheck.ResourceActionUpdate)},
				},
				Check: hooks.holds(func(held *models.WebhookSubscription) error {
					return errors.Join(
						expect(held.Description == "Projects", "the new description"),
						expect(
							slices.Equal(held.Events, []string{"project:updated", "repo:deleted", "repo:imported", "repo:transfer"}),
							fmt.Sprintf("the new events, not %v", held.Events),
						),
						expect(!held.Active && held.SkipCertVerification, "an inactive webhook without certificate checks"),
					)
				}),
			},
			{
				// Left out, the defaults go back to Bitbucket.
				Config: b.workspaceWebhookConfig(url, `["project:updated"]`),
				Check: hooks.holds(func(held *models.WebhookSubscription) error {
					return expect(held.Description == "" && held.Active && !held.SkipCertVerification, "the defaults")
				}),
			},
		},
	})
}

func TestWorkspaceWebhook_SendsEachKindOfSecret(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	hooks := b.workspaceHooks()
	url := webhookURL(t)
	events := `["repo:created"]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		CheckDestroy:             hooks.gone(url),
		Steps: []resource.TestStep{
			{
				Config: b.workspaceWebhookConfig(url, events, `secret = "first"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(workspaceWebhookAddress, "secret_set", "true"),
					b.webhookSentSecret(http.MethodPost, ptr("first")),
					hooks.holds(func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "a secret")
					}),
				),
			},
			{
				// A write-only secret in its place goes with the update that brings it.
				Config: b.workspaceWebhookConfig(url, events, `secret_wo = "second"`, "secret_wo_version = 1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(workspaceWebhookAddress, "secret"),
					resource.TestCheckResourceAttr(workspaceWebhookAddress, "secret_set", "true"),
					b.webhookSentSecret(http.MethodPut, ptr("second")),
				),
			},
			{
				// An update without a new version keeps the webhook's secret.
				Config: b.workspaceWebhookConfig(url, events, `description = "Kept"`, `secret_wo = "third"`, "secret_wo_version = 1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					b.webhookSentSecret(http.MethodPut, nil),
					hooks.holds(func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret kept")
					}),
				),
			},
			{
				// Dropped from the configuration, the secret is removed once.
				Config: b.workspaceWebhookConfig(url, events, `description = "Kept"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(workspaceWebhookAddress, "secret_wo_version"),
					resource.TestCheckResourceAttr(workspaceWebhookAddress, "secret_set", "false"),
					b.webhookSentSecret(http.MethodPut, ptr("")),
					hooks.holds(func(held *models.WebhookSubscription) error {
						return expect(!held.SecretSet, "no secret")
					}),
				),
			},
		},
	})
}

func TestWorkspaceWebhook_ShowsAWebhookDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	hooks := b.workspaceHooks()
	url := webhookURL(t)
	config := b.workspaceWebhookConfig(url, `["repo:created"]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             hooks.gone(url),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() { require.NoError(t, hooks.remove(t.Context(), hooks.withURL(t, url).UUID)) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(workspaceWebhookAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestWorkspaceWebhook_PassesOnBitbucketsRefusals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		url           string
		events        string
		expectedError string
	}{
		{
			name:          "an event Bitbucket does not know",
			url:           "https://example.com/unknown-event",
			events:        `["repo:pushed", "repo:created"]`,
			expectedError: "Bitbucket gives this answer when one of the events is not one it knows: repo:created, repo:pushed.",
		},
		{
			name:          "a private address",
			url:           "https://[fd00::1]/hook",
			events:        `["repo:created"]`,
			expectedError: "Not an allowed webhook destination: not a publicly routable URL",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.workspaceWebhookConfig(testCase.url, testCase.events),
						ExpectError: wrappedMessage(testCase.expectedError),
					},
				},
			})
		})
	}
}

func TestWorkspaceWebhook_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()

	// The secret is a character no error holds otherwise, so each match shows the error does not hold it.
	const secretVariable = `variable "secret" {
  type      = string
  sensitive = true
}
`
	// 65 characters of two bytes each: Bitbucket counts the secret's bytes.
	secret := strings.Repeat("§", 65)

	cases := []struct {
		name          string
		arguments     []string
		expectedError string
	}{
		{
			name:          "no events",
			arguments:     []string{"events = []"},
			expectedError: `Attribute events set must contain at least 1 elements`,
		},
		{
			name:          "a secret over 128 bytes",
			arguments:     []string{`events = ["repo:created"]`, "secret = var.secret"},
			expectedError: `Attribute secret string length must be between 1 and 128, got: 130`,
		},
		{
			name:          "a write-only secret over 128 bytes",
			arguments:     []string{`events = ["repo:created"]`, "secret_wo = var.secret", "secret_wo_version = 1"},
			expectedError: `Attribute secret_wo string length must be between 1 and 128, got: 130`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			arguments := slices.Concat([]string{fmt.Sprintf("workspace = %q", b.workspace), fmt.Sprintf("url = %q", webhookURL(t))}, testCase.arguments)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
				Steps: []resource.TestStep{
					{
						Config:          fmt.Sprintf("%s%s%s", secretVariable, b.providerBlock(), resourceBlock("bitbucket_workspace_webhook", arguments...)),
						ConfigVariables: config.Variables{"secret": config.StringVariable(secret)},
						PlanOnly:        true,
						ExpectError: regexp.MustCompile(fmt.Sprintf(
							`(?s)\A[^§]*%s[^§]*\z`,
							strings.ReplaceAll(testCase.expectedError, " ", `\s+`),
						)),
					},
				},
			})
		})
	}
}

func TestWorkspaceWebhook_SaysAWebhookMayExistWhenTheCreatesAnswerIsLost(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { b.fake.FailNext(http.StatusInternalServerError, 1) },
				Config:    b.workspaceWebhookConfig(webhookURL(t), `["repo:created"]`),
				ExpectError: wrappedMessage(fmt.Sprintf("Bitbucket may have made the webhook all the same: look among the webhooks of "+
					"workspace %s, and delete it there or import it before the next apply makes another.", b.workspace)),
			},
		},
	})
}

// workspaceWebhookConfig is the test workspace webhook to url for events.
func (b *backend) workspaceWebhookConfig(url, events string, arguments ...string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) + resourceBlock("bitbucket_workspace_webhook", slices.Concat([]string{
		fmt.Sprintf("workspace = %q", b.workspace),
		fmt.Sprintf("url = %q", url),
		fmt.Sprintf("events = %s", events),
	}, arguments)...)
}

// workspaceHooks are the calls for the webhooks of the test workspace.
func (b *backend) workspaceHooks() hooks {
	return hooks{
		address: workspaceWebhookAddress,
		list: func(ctx context.Context) ([]models.WebhookSubscription, error) {
			return b.client.Webhooks.ListWorkspaceWebhooks(ctx, b.workspace)
		},
		get: func(ctx context.Context, uuid string) (*models.WebhookSubscription, error) {
			return b.client.Webhooks.GetWorkspaceWebhook(ctx, b.workspace, uuid)
		},
		update: func(ctx context.Context, uuid string, webhook models.WebhookSubscriptionRequest) (*models.WebhookSubscription, error) {
			return b.client.Webhooks.UpdateWorkspaceWebhook(ctx, b.workspace, uuid, webhook)
		},
		remove: func(ctx context.Context, uuid string) error {
			return b.client.Webhooks.DeleteWorkspaceWebhook(ctx, b.workspace, uuid)
		},
	}
}
