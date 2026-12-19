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
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// webhookAddress is the test webhook's address in the configuration.
const webhookAddress = "bitbucket_webhook.test"

func TestWebhook_IsCreatedImportedUpdatedAndDeleted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := webhookURL(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.webhooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: b.webhookConfig(p, url, `["repo:updated", "repo:push"]`, `description = "Deploys"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddress, "description", "Deploys"),
					resource.TestCheckResourceAttr(webhookAddress, "active", "true"),
					resource.TestCheckResourceAttr(webhookAddress, "skip_cert_verification", "false"),
					resource.TestCheckResourceAttr(webhookAddress, "history_enabled", "false"),
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "false"),
					resource.TestCheckResourceAttrSet(webhookAddress, "uuid"),
					b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
						return errors.Join(
							expect(held.URL == url, fmt.Sprintf("the URL %s, not %s", url, held.URL)),
							expect(slices.Equal(held.Events, []string{"repo:push", "repo:updated"}), fmt.Sprintf("the events, not %v", held.Events)),
							expect(held.Active && !held.SkipCertVerification && !held.SecretSet, "an active webhook with certificate checks and no secret"),
						)
					}),
				),
			},
			{
				Config:                               b.webhookConfig(p, url, `["repo:updated", "repo:push"]`, `description = "Deploys"`),
				ResourceName:                         webhookAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return fmt.Sprintf("%s/%s/%s", b.workspace, p.repository, state.RootModule().Resources[webhookAddress].Primary.Attributes["uuid"]), nil
				},
			},
			{
				Config: b.webhookConfig(p, url, `["pullrequest:fulfilled"]`, `description = "Merges"`, "active = false", "skip_cert_verification = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
					return errors.Join(
						expect(held.Description == "Merges", "the new description"),
						expect(slices.Equal(held.Events, []string{"pullrequest:fulfilled"}), fmt.Sprintf("the new events, not %v", held.Events)),
						expect(!held.Active && held.SkipCertVerification, "an inactive webhook without certificate checks"),
					)
				}),
			},
			{
				// Left out, the defaults go back to Bitbucket.
				Config: b.webhookConfig(p, url, `["pullrequest:fulfilled"]`),
				Check: b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
					return expect(held.Description == "" && held.Active && !held.SkipCertVerification, "the defaults")
				}),
			},
		},
	})
}

func TestWebhook_SendsAPlainSecretWithEveryWrite(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := webhookURL(t)
	events := `["repo:push"]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.webhooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: b.webhookConfig(p, url, events, `secret = "first"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "true"),
					b.webhookSentSecret(http.MethodPost, ptr("first")),
					b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "a secret")
					}),
				),
			},
			{
				// Bitbucket answers that the secret is gone, so the apply sends it again.
				PreConfig: func() { b.setWebhookSecret(t, p, url, "") },
				Config:    b.webhookConfig(p, url, events, `secret = "first"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					b.webhookSentSecret(http.MethodPut, ptr("first")),
					b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret sent again")
					}),
				),
			},
			{
				// Dropped from the configuration, the secret is removed once.
				Config: b.webhookConfig(p, url, events),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(webhookAddress, "secret"),
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "false"),
					b.webhookSentSecret(http.MethodPut, ptr("")),
					b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(!held.SecretSet, "no secret")
					}),
				),
			},
			{
				Config: b.webhookConfig(p, url, events, `description = "Without a secret"`),
				Check:  b.webhookSentSecret(http.MethodPut, nil),
			},
		},
	})
}

func TestWebhook_SendsAWriteOnlySecretWithTheCreateAndAVersionChange(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := webhookURL(t)
	events := `["repo:push"]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		CheckDestroy:             b.webhooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: b.webhookConfig(p, url, events, `secret_wo = "first"`, "secret_wo_version = 1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(webhookAddress, "secret"),
					resource.TestCheckNoResourceAttr(webhookAddress, "secret_wo"),
					resource.TestCheckResourceAttr(webhookAddress, "secret_wo_version", "1"),
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "true"),
					b.webhookSentSecret(http.MethodPost, ptr("first")),
				),
			},
			{
				// An update without a new version keeps the webhook's secret.
				Config: b.webhookConfig(p, url, events, `description = "Deploys"`, `secret_wo = "second"`, "secret_wo_version = 1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "true"),
					b.webhookSentSecret(http.MethodPut, nil),
					b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret kept")
					}),
				),
			},
			{
				// A secret removed outside Terraform shows only in secret_set.
				PreConfig: func() { b.setWebhookSecret(t, p, url, "") },
				Config:    b.webhookConfig(p, url, events, `description = "Deploys"`, `secret_wo = "second"`, "secret_wo_version = 1"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(webhookAddress, "secret_set", "false"),
			},
			{
				Config: b.webhookConfig(p, url, events, `description = "Deploys"`, `secret_wo = "second"`, "secret_wo_version = 2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "true"),
					b.webhookSentSecret(http.MethodPut, ptr("second")),
					b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret sent again")
					}),
				),
			},
			{
				// Dropped from the configuration, the secret is removed once.
				Config: b.webhookConfig(p, url, events, `description = "Deploys"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(webhookAddress, "secret_wo_version"),
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "false"),
					b.webhookSentSecret(http.MethodPut, ptr("")),
				),
			},
		},
	})
}

func TestWebhook_KeepsASecretSetOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := webhookURL(t)
	events := `["repo:push"]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.webhooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: b.webhookConfig(p, url, events),
				Check:  resource.TestCheckResourceAttr(webhookAddress, "secret_set", "false"),
			},
			{
				PreConfig: func() { b.setWebhookSecret(t, p, url, "outside") },
				Config:    b.webhookConfig(p, url, events),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(webhookAddress, "secret_set", "true"),
			},
			{
				Config: b.webhookConfig(p, url, events, `description = "Deploys"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "true"),
					b.webhookSentSecret(http.MethodPut, nil),
					b.webhookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret set outside Terraform")
					}),
				),
			},
		},
	})
}

func TestWebhook_WarnsWhileBitbucketKeepsNoHistory(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := webhookURL(t)
	warning := "Bitbucket answers the webhook History with other values"
	providers, warned := recordWarnings(t, warning)
	config := b.webhookConfig(p, url, `["repo:push"]`, `description = "History"`, "history_enabled = true")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providers,
		CheckDestroy:             b.webhooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ExpectNonEmptyPlan: true,
				Check: func(*terraform.State) error {
					return expect(warned.has(warning), "a warning that history_enabled stays false")
				},
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddress, plancheck.ResourceActionUpdate)},
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestWebhook_IsCreatedInTheApplyThatMakesItsRepository(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-hook-apply"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.ownRepositoryConfig(p, slug) +
					resourceBlock("bitbucket_webhook",
						fmt.Sprintf("workspace = %q", b.workspace),
						"repository = bitbucket_repository.test.slug",
						fmt.Sprintf("url = %q", webhookURL(t)),
						`events = ["repo:push"]`,
					),
				Check: resource.TestCheckResourceAttrSet(webhookAddress, "uuid"),
			},
		},
	})
}

func TestWebhook_ShowsAWebhookDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := webhookURL(t)
	config := b.webhookConfig(p, url, `["repo:push"]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.webhooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Webhooks.DeleteRepositoryWebhook(t.Context(), b.workspace, p.repository, b.webhookWithURL(t, p, url).UUID))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(webhookAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestWebhook_SaysWhichEventsBitbucketDoesNotKnow(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := webhookURL(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.webhooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config:      b.webhookConfig(p, url, `["repo:push", "repo:pushed"]`),
				ExpectError: wrappedMessage("Bitbucket gives this answer when one of the events is not one it knows: repo:push, repo:pushed."),
			},
			{
				Config: b.webhookConfig(p, url, `["repo:push"]`),
			},
			{
				// An update's refusal says the same.
				Config:      b.webhookConfig(p, url, `["repo:push", "repo:pushed"]`),
				ExpectError: wrappedMessage("Bitbucket gives this answer when one of the events is not one it knows: repo:push, repo:pushed."),
			},
		},
	})
}

func TestWebhook_TakesASecretKnownOnlyAtApply(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := webhookURL(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.webhooksGone(p, url),
		Steps: []resource.TestStep{
			{
				// terraform_data's output is unknown until its create, so secret_set waits for the apply.
				Config: "resource \"terraform_data\" \"secret\" {\n  input = \"first\"\n}\n" +
					b.webhookConfig(p, url, `["repo:push"]`, "secret = terraform_data.secret.output"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectUnknownValue(webhookAddress, tfjsonpath.New("secret_set"))},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(webhookAddress, "secret_set", "true"),
					b.webhookSentSecret(http.MethodPost, ptr("first")),
				),
			},
		},
	})
}

func TestWebhook_PassesOnBitbucketsRefusals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		url           string
		events        string
		expectedError string
	}{
		{
			name:          "a workspace's event",
			url:           "https://example.com/workspace-event",
			events:        `["repo:created"]`,
			expectedError: `"repo:created" is not a valid hook event`,
		},
		{
			name:          "a URL that does not parse",
			url:           "not a url",
			events:        `["repo:push"]`,
			expectedError: "Not an allowed webhook destination: unable to parse URL",
		},
		{
			name:          "a private address",
			url:           "https://[fd00::1]/hook",
			events:        `["repo:push"]`,
			expectedError: "Not an allowed webhook destination: not a publicly routable URL",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.webhookConfig(p, testCase.url, testCase.events),
						ExpectError: wrappedMessage(testCase.expectedError),
					},
				},
			})
		})
	}
}

func TestWebhook_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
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
			arguments:     []string{`events = ["repo:push"]`, "secret = var.secret"},
			expectedError: `Attribute secret string length must be between 1 and 128, got: 130`,
		},
		{
			name:          "a write-only secret over 128 bytes",
			arguments:     []string{`events = ["repo:push"]`, "secret_wo = var.secret", "secret_wo_version = 1"},
			expectedError: `Attribute secret_wo string length must be between 1 and 128, got: 130`,
		},
		{
			name:          "both kinds of secret",
			arguments:     []string{`events = ["repo:push"]`, `secret = "a"`, `secret_wo = "a"`, "secret_wo_version = 1"},
			expectedError: `These attributes cannot be configured together: \[secret,secret_wo\]`,
		},
		{
			name:          "a write-only secret without its version",
			arguments:     []string{`events = ["repo:push"]`, `secret_wo = "a"`},
			expectedError: `Attribute "secret_wo_version" must be specified when "secret_wo" is\s+specified`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
				Steps: []resource.TestStep{
					{
						Config:          fmt.Sprintf("%s%s", secretVariable, b.repositoryResource(p, "bitbucket_webhook", append([]string{fmt.Sprintf("url = %q", webhookURL(t))}, testCase.arguments...)...)),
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

func TestWebhook_SaysAWebhookMayExistWhenTheCreatesAnswerIsLost(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { b.fake.FailNext(http.StatusInternalServerError, 1) },
				Config:    b.webhookConfig(p, webhookURL(t), `["repo:push"]`),
				ExpectError: wrappedMessage(fmt.Sprintf("Bitbucket may have made the webhook all the same: look among the webhooks of "+
					"repository %s/%s, and delete it there or import it before the next apply makes another.", b.workspace, p.repository)),
			},
		},
	})
}

// webhookURL returns a URL no other test of the run sends to.
func webhookURL(t *testing.T) string {
	t.Helper()

	return fmt.Sprintf("https://example.com/%s", testBranch(t))
}

// webhookConfig is the test webhook to url for events, in the parents' repository.
func (b *backend) webhookConfig(p parents, url, events string, arguments ...string) string {
	return b.repositoryResource(p, "bitbucket_webhook", slices.Concat([]string{fmt.Sprintf("url = %q", url), fmt.Sprintf("events = %s", events)}, arguments)...)
}

// webhookHolds checks the webhook Bitbucket holds at the state's UUID.
func (b *backend) webhookHolds(t *testing.T, p parents, check func(*models.WebhookSubscription) error) resource.TestCheckFunc {
	t.Helper()

	return func(state *terraform.State) error {
		uuid := state.RootModule().Resources[webhookAddress].Primary.Attributes["uuid"]

		return eventually(func(ctx context.Context) error {
			held, err := b.client.Webhooks.GetRepositoryWebhook(ctx, b.workspace, p.repository, uuid)
			if err != nil {
				return err
			}

			return check(held)
		})(state)
	}
}

// webhooksGone checks that the repository holds no webhook to url.
func (b *backend) webhooksGone(p parents, url string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		webhooks, err := b.client.Webhooks.ListRepositoryWebhooks(ctx, b.workspace, p.repository)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		if slices.ContainsFunc(webhooks, func(webhook models.WebhookSubscription) bool { return webhook.URL == url }) {
			return fmt.Errorf("the webhook to %s is still there", url)
		}

		return nil
	})
}

// webhookWithURL returns the repository's webhook to url, waiting while its list leaves it out.
func (b *backend) webhookWithURL(t *testing.T, p parents, url string) models.WebhookSubscription {
	t.Helper()

	var found models.WebhookSubscription
	untilShown(t, func(ctx context.Context) error {
		webhooks, err := b.client.Webhooks.ListRepositoryWebhooks(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		index := slices.IndexFunc(webhooks, func(webhook models.WebhookSubscription) bool { return webhook.URL == url })
		if index < 0 {
			return fmt.Errorf("%w: no webhook to %s is listed yet", client.ErrNotFound, url)
		}

		found = webhooks[index]
		return nil
	})

	return found
}

// setWebhookSecret gives the webhook to url the secret outside Terraform, or removes it when secret is
// empty, and waits until Bitbucket answers so.
func (b *backend) setWebhookSecret(t *testing.T, p parents, url, secret string) {
	t.Helper()

	webhook := b.webhookWithURL(t, p, url)
	_, err := b.client.Webhooks.UpdateRepositoryWebhook(t.Context(), b.workspace, p.repository, webhook.UUID, models.WebhookSubscriptionRequest{
		Active:               webhook.Active,
		Description:          webhook.Description,
		Events:               webhook.Events,
		HistoryEnabled:       webhook.HistoryEnabled,
		Secret:               &secret,
		SkipCertVerification: webhook.SkipCertVerification,
		URL:                  webhook.URL,
	})
	require.NoError(t, err)

	untilShown(t, func(ctx context.Context) error {
		held, err := b.client.Webhooks.GetRepositoryWebhook(ctx, b.workspace, p.repository, webhook.UUID)
		if err != nil {
			return err
		}
		if held.SecretSet != (secret != "") {
			return fmt.Errorf("%w: the webhook's secret_set is not %t yet", client.ErrNotFound, secret != "")
		}

		return nil
	})
}

// webhookSentSecret checks the secret the last write of method sent to a webhook, nil for none, as the
// fake recorded it; against the test workspace, which records nothing, it checks nothing.
func (b *backend) webhookSentSecret(method string, secret *string) resource.TestCheckFunc {
	return lastSent(b, method, func(body map[string]any) error {
		sent, ok := body["secret"].(string)
		switch {
		case secret == nil && ok:
			return fmt.Errorf("the last %s sent a secret", method)
		case secret != nil && (!ok || sent != *secret):
			return fmt.Errorf("the last %s sent another secret than the expected one", method)
		default:
			return nil
		}
	})
}

// ptr returns a pointer to value.
func ptr[T any](value T) *T {
	return &value
}
