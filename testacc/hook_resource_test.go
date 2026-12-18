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

// hookAddress is the test webhook's address in the configuration.
const hookAddress = "bitbucket_hook.test"

func TestHook_IsCreatedImportedUpdatedAndDeleted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := hookURL(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.hooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: b.hookConfig(p, url, `["repo:updated", "repo:push"]`, `description = "Deploys"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(hookAddress, "description", "Deploys"),
					resource.TestCheckResourceAttr(hookAddress, "active", "true"),
					resource.TestCheckResourceAttr(hookAddress, "skip_cert_verification", "false"),
					resource.TestCheckResourceAttr(hookAddress, "history_enabled", "false"),
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "false"),
					resource.TestCheckResourceAttrSet(hookAddress, "uuid"),
					b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
						return errors.Join(
							expect(held.URL == url, fmt.Sprintf("the URL %s, not %s", url, held.URL)),
							expect(slices.Equal(held.Events, []string{"repo:push", "repo:updated"}), fmt.Sprintf("the events, not %v", held.Events)),
							expect(held.Active && !held.SkipCertVerification && !held.SecretSet, "an active webhook with certificate checks and no secret"),
						)
					}),
				),
			},
			{
				Config:                               b.hookConfig(p, url, `["repo:updated", "repo:push"]`, `description = "Deploys"`),
				ResourceName:                         hookAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return fmt.Sprintf("%s/%s/%s", b.workspace, p.repository, state.RootModule().Resources[hookAddress].Primary.Attributes["uuid"]), nil
				},
			},
			{
				Config: b.hookConfig(p, url, `["pullrequest:fulfilled"]`, `description = "Merges"`, "active = false", "skip_cert_verification = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(hookAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
					return errors.Join(
						expect(held.Description == "Merges", "the new description"),
						expect(slices.Equal(held.Events, []string{"pullrequest:fulfilled"}), fmt.Sprintf("the new events, not %v", held.Events)),
						expect(!held.Active && held.SkipCertVerification, "an inactive webhook without certificate checks"),
					)
				}),
			},
			{
				// Left out, the defaults go back to Bitbucket.
				Config: b.hookConfig(p, url, `["pullrequest:fulfilled"]`),
				Check: b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
					return expect(held.Description == "" && held.Active && !held.SkipCertVerification, "the defaults")
				}),
			},
		},
	})
}

func TestHook_SendsAPlainSecretWithEveryWrite(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := hookURL(t)
	events := `["repo:push"]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.hooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: b.hookConfig(p, url, events, `secret = "first"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "true"),
					b.hookSentSecret(http.MethodPost, ptr("first")),
					b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "a secret")
					}),
				),
			},
			{
				// Bitbucket answers that the secret is gone, so the apply sends it again.
				PreConfig: func() { b.setHookSecret(t, p, url, "") },
				Config:    b.hookConfig(p, url, events, `secret = "first"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(hookAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					b.hookSentSecret(http.MethodPut, ptr("first")),
					b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret sent again")
					}),
				),
			},
			{
				// Dropped from the configuration, the secret is removed once.
				Config: b.hookConfig(p, url, events),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(hookAddress, "secret"),
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "false"),
					b.hookSentSecret(http.MethodPut, ptr("")),
					b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(!held.SecretSet, "no secret")
					}),
				),
			},
			{
				Config: b.hookConfig(p, url, events, `description = "Without a secret"`),
				Check:  b.hookSentSecret(http.MethodPut, nil),
			},
		},
	})
}

func TestHook_SendsAWriteOnlySecretWithTheCreateAndAVersionChange(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := hookURL(t)
	events := `["repo:push"]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		CheckDestroy:             b.hooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: b.hookConfig(p, url, events, `secret_wo = "first"`, "secret_wo_version = 1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(hookAddress, "secret"),
					resource.TestCheckNoResourceAttr(hookAddress, "secret_wo"),
					resource.TestCheckResourceAttr(hookAddress, "secret_wo_version", "1"),
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "true"),
					b.hookSentSecret(http.MethodPost, ptr("first")),
				),
			},
			{
				// An update without a new version keeps the webhook's secret.
				Config: b.hookConfig(p, url, events, `description = "Deploys"`, `secret_wo = "second"`, "secret_wo_version = 1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "true"),
					b.hookSentSecret(http.MethodPut, nil),
					b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret kept")
					}),
				),
			},
			{
				// A secret removed outside Terraform shows only in secret_set.
				PreConfig: func() { b.setHookSecret(t, p, url, "") },
				Config:    b.hookConfig(p, url, events, `description = "Deploys"`, `secret_wo = "second"`, "secret_wo_version = 1"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(hookAddress, "secret_set", "false"),
			},
			{
				Config: b.hookConfig(p, url, events, `description = "Deploys"`, `secret_wo = "second"`, "secret_wo_version = 2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "true"),
					b.hookSentSecret(http.MethodPut, ptr("second")),
					b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret sent again")
					}),
				),
			},
			{
				// Dropped from the configuration, the secret is removed once.
				Config: b.hookConfig(p, url, events, `description = "Deploys"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(hookAddress, "secret_wo_version"),
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "false"),
					b.hookSentSecret(http.MethodPut, ptr("")),
				),
			},
		},
	})
}

func TestHook_KeepsASecretSetOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := hookURL(t)
	events := `["repo:push"]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.hooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: b.hookConfig(p, url, events),
				Check:  resource.TestCheckResourceAttr(hookAddress, "secret_set", "false"),
			},
			{
				PreConfig: func() { b.setHookSecret(t, p, url, "outside") },
				Config:    b.hookConfig(p, url, events),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(hookAddress, "secret_set", "true"),
			},
			{
				Config: b.hookConfig(p, url, events, `description = "Deploys"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "true"),
					b.hookSentSecret(http.MethodPut, nil),
					b.hookHolds(t, p, func(held *models.WebhookSubscription) error {
						return expect(held.SecretSet, "the secret set outside Terraform")
					}),
				),
			},
		},
	})
}

func TestHook_WarnsWhileBitbucketKeepsNoHistory(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := hookURL(t)
	warning := "Bitbucket answers the webhook History with other values"
	providers, warned := recordWarnings(t, warning)
	config := b.hookConfig(p, url, `["repo:push"]`, `description = "History"`, "history_enabled = true")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providers,
		CheckDestroy:             b.hooksGone(p, url),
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
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(hookAddress, plancheck.ResourceActionUpdate)},
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestHook_IsCreatedInTheApplyThatMakesItsRepository(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-hook-apply"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock(noWaitsAgainstTheFake(b)...) +
					resourceBlock("bitbucket_repository",
						fmt.Sprintf("workspace = %q", b.workspace),
						fmt.Sprintf("project_key = %q", p.projectKey),
						fmt.Sprintf("name = %q", slug),
					) +
					resourceBlock("bitbucket_hook",
						fmt.Sprintf("workspace = %q", b.workspace),
						"repository = bitbucket_repository.test.slug",
						fmt.Sprintf("url = %q", hookURL(t)),
						`events = ["repo:push"]`,
					),
				Check: resource.TestCheckResourceAttrSet(hookAddress, "uuid"),
			},
		},
	})
}

func TestHook_ShowsAHookDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := hookURL(t)
	config := b.hookConfig(p, url, `["repo:push"]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.hooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Webhooks.DeleteRepositoryHook(t.Context(), b.workspace, p.repository, b.hookWithURL(t, p, url).UUID))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(hookAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestHook_SaysWhichEventsBitbucketDoesNotKnow(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := hookURL(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.hooksGone(p, url),
		Steps: []resource.TestStep{
			{
				Config:      b.hookConfig(p, url, `["repo:push", "repo:pushed"]`),
				ExpectError: wrappedMessage("Bitbucket gives this answer when one of the events is not one it knows: repo:push, repo:pushed."),
			},
			{
				Config: b.hookConfig(p, url, `["repo:push"]`),
			},
			{
				// An update's refusal says the same.
				Config:      b.hookConfig(p, url, `["repo:push", "repo:pushed"]`),
				ExpectError: wrappedMessage("Bitbucket gives this answer when one of the events is not one it knows: repo:push, repo:pushed."),
			},
		},
	})
}

func TestHook_TakesASecretKnownOnlyAtApply(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	url := hookURL(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.hooksGone(p, url),
		Steps: []resource.TestStep{
			{
				// terraform_data's output is unknown until its create, so secret_set waits for the apply.
				Config: "resource \"terraform_data\" \"secret\" {\n  input = \"first\"\n}\n" +
					b.hookConfig(p, url, `["repo:push"]`, "secret = terraform_data.secret.output"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectUnknownValue(hookAddress, tfjsonpath.New("secret_set"))},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(hookAddress, "secret_set", "true"),
					b.hookSentSecret(http.MethodPost, ptr("first")),
				),
			},
		},
	})
}

func TestHook_PassesOnBitbucketsRefusals(t *testing.T) {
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
						Config:      b.hookConfig(p, testCase.url, testCase.events),
						ExpectError: wrappedMessage(testCase.expectedError),
					},
				},
			})
		})
	}
}

func TestHook_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()

	// The secret is a character no error holds otherwise, so each match shows the error does not hold it.
	const secretVariable = `variable "secret" {
  type      = string
  sensitive = true
}
`
	secret := strings.Repeat("§", 129)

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
			name:          "a secret over 128 characters",
			arguments:     []string{`events = ["repo:push"]`, "secret = var.secret"},
			expectedError: `Attribute secret UTF-8 character count must be between 1 and 128, got: 129`,
		},
		{
			name:          "a write-only secret over 128 characters",
			arguments:     []string{`events = ["repo:push"]`, "secret_wo = var.secret", "secret_wo_version = 1"},
			expectedError: `Attribute secret_wo UTF-8 character count must be between 1 and 128, got: 129`,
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
						Config:          fmt.Sprintf("%s%s", secretVariable, b.repositoryResource(p, "bitbucket_hook", append([]string{fmt.Sprintf("url = %q", hookURL(t))}, testCase.arguments...)...)),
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

func TestHook_SaysAWebhookMayExistWhenTheCreatesAnswerIsLost(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { b.fake.FailNext(http.StatusInternalServerError, 1) },
				Config:    b.hookConfig(p, hookURL(t), `["repo:push"]`),
				ExpectError: wrappedMessage(fmt.Sprintf("Bitbucket may have made the webhook all the same: look among the webhooks of "+
					"repository %s/%s, and delete it there or import it before the next apply makes another.", b.workspace, p.repository)),
			},
		},
	})
}

// hookURL returns a URL no other test of the run sends to.
func hookURL(t *testing.T) string {
	t.Helper()

	return fmt.Sprintf("https://example.com/%s", testBranch(t))
}

// hookConfig is the test webhook to url for events, in the parents' repository.
func (b *backend) hookConfig(p parents, url, events string, arguments ...string) string {
	return b.repositoryResource(p, "bitbucket_hook", slices.Concat([]string{fmt.Sprintf("url = %q", url), fmt.Sprintf("events = %s", events)}, arguments)...)
}

// hookHolds checks the webhook Bitbucket holds at the state's UUID.
func (b *backend) hookHolds(t *testing.T, p parents, check func(*models.WebhookSubscription) error) resource.TestCheckFunc {
	t.Helper()

	return func(state *terraform.State) error {
		uuid := state.RootModule().Resources[hookAddress].Primary.Attributes["uuid"]

		return eventually(func(ctx context.Context) error {
			held, err := b.client.Webhooks.GetRepositoryHook(ctx, b.workspace, p.repository, uuid)
			if err != nil {
				return err
			}

			return check(held)
		})(state)
	}
}

// hooksGone checks that the repository holds no webhook to url.
func (b *backend) hooksGone(p parents, url string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		hooks, err := b.client.Webhooks.ListRepositoryHooks(ctx, b.workspace, p.repository)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		if slices.ContainsFunc(hooks, func(hook models.WebhookSubscription) bool { return hook.URL == url }) {
			return fmt.Errorf("the webhook to %s is still there", url)
		}

		return nil
	})
}

// hookWithURL returns the repository's webhook to url, waiting while its list leaves it out.
func (b *backend) hookWithURL(t *testing.T, p parents, url string) models.WebhookSubscription {
	t.Helper()

	var found models.WebhookSubscription
	untilShown(t, func(ctx context.Context) error {
		hooks, err := b.client.Webhooks.ListRepositoryHooks(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		index := slices.IndexFunc(hooks, func(hook models.WebhookSubscription) bool { return hook.URL == url })
		if index < 0 {
			return fmt.Errorf("%w: no webhook to %s is listed yet", client.ErrNotFound, url)
		}

		found = hooks[index]
		return nil
	})

	return found
}

// setHookSecret gives the webhook to url the secret outside Terraform, or removes it when secret is
// empty, and waits until Bitbucket answers so.
func (b *backend) setHookSecret(t *testing.T, p parents, url, secret string) {
	t.Helper()

	hook := b.hookWithURL(t, p, url)
	_, err := b.client.Webhooks.UpdateRepositoryHook(t.Context(), b.workspace, p.repository, hook.UUID, models.WebhookSubscriptionRequest{
		Active:               hook.Active,
		Description:          hook.Description,
		Events:               hook.Events,
		HistoryEnabled:       hook.HistoryEnabled,
		Secret:               &secret,
		SkipCertVerification: hook.SkipCertVerification,
		URL:                  hook.URL,
	})
	require.NoError(t, err)
	untilShown(t, func(ctx context.Context) error {
		held, err := b.client.Webhooks.GetRepositoryHook(ctx, b.workspace, p.repository, hook.UUID)
		if err != nil {
			return err
		}
		if held.SecretSet != (secret != "") {
			return fmt.Errorf("%w: the webhook's secret_set is not %t yet", client.ErrNotFound, secret != "")
		}

		return nil
	})
}

// hookSentSecret checks the secret the last write of method sent to a webhook, nil for none, as the
// fake recorded it; against the test workspace, which records nothing, it checks nothing.
func (b *backend) hookSentSecret(method string, secret *string) resource.TestCheckFunc {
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
