package testacc

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestVariables_AreCreatedUpdatedImportedAndDestroyed(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)
			key := testKey(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(b, p, keyArgument(key), `value = "first"`),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(kind.address(), "key", key),
							resource.TestCheckResourceAttr(kind.address(), "value", "first"),
							resource.TestCheckResourceAttr(kind.address(), "secured", "false"),
							resource.TestMatchResourceAttr(kind.address(), "uuid", regexp.MustCompile(`^\{[0-9a-f-]{36}\}$`)),
							kind.holds(t, b, p, key, "first", false),
						),
					},
					{
						Config: kind.config(b, p, keyArgument(key+"_RENAMED"), `value = "second"`),
						Check:  kind.holds(t, b, p, key+"_RENAMED", "second", false),
					},
					{
						ResourceName:                         kind.address(),
						ImportState:                          true,
						ImportStateVerify:                    true,
						ImportStateVerifyIdentifierAttribute: "uuid",
						ImportStateIdFunc:                    importByUUID(kind, b, p),
					},
					{
						ResourceName:                         kind.address(),
						ImportState:                          true,
						ImportStateVerify:                    true,
						ImportStateVerifyIdentifierAttribute: "uuid",
						ImportStateId:                        kind.importPrefix(b, p) + key + "_RENAMED",
					},
					{
						Config: kind.config(b, p, keyArgument(key+"_RENAMED"), `value = "second"`, "secured = true"),
						Check:  kind.holds(t, b, p, key+"_RENAMED", "", true),
					},
					{
						// Bitbucket never answers a secured value, so an import cannot adopt it.
						ResourceName:                         kind.address(),
						ImportState:                          true,
						ImportStateVerify:                    true,
						ImportStateVerifyIdentifierAttribute: "uuid",
						ImportStateVerifyIgnore:              []string{"value"},
						ImportStateIdFunc:                    importByUUID(kind, b, p),
					},
					{
						// Making it plain sends the value along.
						Config: kind.config(b, p, keyArgument(key+"_RENAMED"), `value = "third"`, "secured = false"),
						Check:  kind.holds(t, b, p, key+"_RENAMED", "third", false),
					},
				},
			})
		})
	}
}

func TestVariables_KeepAWriteOnlyValueOutOfTheState(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		for _, secured := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s secured %t", kind.resourceType, secured), func(t *testing.T) {
				t.Parallel()
				b := newBackend(t)
				p := b.parents(t)
				key := testKey(t)
				arguments := func(value ...string) string {
					return kind.config(b, p, append([]string{keyArgument(key), fmt.Sprintf("secured = %t", secured)}, value...)...)
				}
				// Bitbucket never answers a secured value, so only a plain one is compared.
				holds := func(value string) resource.TestCheckFunc {
					if secured {
						value = ""
					}

					return kind.holds(t, b, p, key, value, secured)
				}
				var sent int

				resource.Test(t, resource.TestCase{
					ProtoV6ProviderFactories: factories(t),
					TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
					Steps: []resource.TestStep{
						{
							Config: arguments(`value = "first"`),
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttr(kind.address(), "value", "first"),
								b.sent(http.MethodPost, "first"),
							),
						},
						{
							// A value moves from the state to a write-only argument.
							Config: arguments(`value_wo = "first"`, "value_wo_version = 1"),
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckNoResourceAttr(kind.address(), "value"),
								resource.TestCheckNoResourceAttr(kind.address(), "value_wo"),
								resource.TestCheckResourceAttr(kind.address(), "value_wo_version", "1"),
								holds("first"),
								b.sent(http.MethodPut, "first"),
							),
						},
						{
							// Without a new version a changed value is not sent.
							Config: arguments(`value_wo = "second"`, "value_wo_version = 1"),
							ConfigPlanChecks: resource.ConfigPlanChecks{
								PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
							},
							Check: holds("first"),
						},
						{
							PreConfig: func() { sent = b.sentUpdates() },
							Config:    arguments(`value_wo = "second"`, "value_wo_version = 2"),
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckNoResourceAttr(kind.address(), "value"),
								holds("second"),
								b.sent(http.MethodPut, "second"),
								// The raise sends the value once; the fake can count it.
								func(*terraform.State) error {
									if b.againstTestWorkspace() || b.sentUpdates()-sent == 1 {
										return nil
									}

									return fmt.Errorf("the raise sent %d updates, not 1", b.sentUpdates()-sent)
								},
							),
						},
					},
				})
			})
		}
	}
}

func TestVariables_ShowAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)
			key := testKey(t)
			config := kind.config(b, p, keyArgument(key), `value = "first"`)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: config,
					},
					{
						PreConfig: func() {
							changeOutside(t, kind, b, p, key, models.PipelineVariableRequest{Key: key, Value: "changed"})
						},
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(kind.address(), plancheck.ResourceActionUpdate)},
						},
						Check: kind.holds(t, b, p, key, "first", false),
					},
					{
						PreConfig: func() {
							deleteOutside(t, kind, b, p, key)
						},
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(kind.address(), plancheck.ResourceActionCreate)},
						},
						Check: kind.holds(t, b, p, key, "first", false),
					},
				},
			})
		})
	}
}

func TestVariables_WaitForAListThatLeavesOutANewVariable(t *testing.T) {
	// A deployment variable's reads after its create list, and so does an import by key.
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			b.fake.HideNewVariables(2)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: b.providerBlock(noWaits) + kind.resource(b, p, `key = "LATE"`, `value = "x"`),
					},
					{
						ResourceName:                         kind.address(),
						ImportState:                          true,
						ImportStateVerify:                    true,
						ImportStateVerifyIdentifierAttribute: "uuid",
						ImportStateId:                        kind.importPrefix(b, p) + "LATE",
					},
				},
			})
		})
	}
}

func TestVariables_NameTheImportIDOfAKeyBitbucketHas(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)
			key := testKey(t)
			existing, err := kind.create(t.Context(), b, p, models.PipelineVariableRequest{Key: key, Value: "existing"})
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, kind.remove(context.Background(), b, p, existing.UUID))
			})

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      kind.config(b, p, keyArgument(key), `value = "new"`),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`Bitbucket already has the .* %s(?s:.*)%s`, key, regexp.QuoteMeta(kind.importPrefix(b, p)+key))),
					},
				},
			})
		})
	}
}

func TestVariables_RefuseAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		arguments     []string
		expectedError string
	}{
		{
			name:          "a key with a hyphen",
			arguments:     []string{`key = "A-KEY"`, `value = "x"`},
			expectedError: `Attribute key must hold only ASCII letters, digits and underscores, and\s+not\s+start\s+with\s+a\s+digit,\s+got:\s+A-KEY`,
		},
		{
			name:          "a key that starts with a digit",
			arguments:     []string{`key = "1KEY"`, `value = "x"`},
			expectedError: `Attribute key must hold only ASCII letters(?s:.*)got: 1KEY`,
		},
		{
			name:          "an empty value",
			arguments:     []string{`key = "KEY"`, `value = ""`},
			expectedError: `Attribute value string length must be at least 1`,
		},
		{
			name:          "a value and a write-only value",
			arguments:     []string{`key = "KEY"`, `value = "x"`, `value_wo = "x"`, "value_wo_version = 1"},
			expectedError: `Exactly one of these attributes must be configured: \[value,value_wo\]`,
		},
		{
			name:          "no value",
			arguments:     []string{`key = "KEY"`},
			expectedError: `Missing Attribute Configuration(?s:.*)Exactly one of these attributes must be configured: \[value,value_wo\]`,
		},
		{
			name:          "a write-only value without its version",
			arguments:     []string{`key = "KEY"`, `value_wo = "x"`},
			expectedError: `Attribute "value_wo_version" must be specified when "value_wo" is\s+specified`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
				Steps: []resource.TestStep{
					{
						Config:      kindOf(t, repositoryVariable).config(b, p, testCase.arguments...),
						ExpectError: regexp.MustCompile(testCase.expectedError),
					},
				},
			})
		})
	}
}

func TestVariables_RefuseAWorkspaceInCapitals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		workspace string
	}{
		{
			name:      "a slug",
			workspace: "Acme",
		},
		{
			name:      "a UUID, which an import keeps in lowercase",
			workspace: "{0B9E1B2D-6B4C-4C5F-9F4E-1A2B3C4D5E6F}",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: b.providerBlock() + fmt.Sprintf(`
resource "bitbucket_workspace_variable" "test" {
  workspace = %q
  key       = "KEY"
  value     = "x"
}
`, testCase.workspace),
						ExpectError: wrappedMessage(fmt.Sprintf(
							"workspace is %q; a workspace's slug and UUID are lowercase, such as %q",
							testCase.workspace,
							strings.ToLower(testCase.workspace),
						)),
					},
				},
			})
		})
	}
}

func TestRepositoryVariable_WaitsForARepositoryBitbucketDoesNotShowYet(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	b.fake.HideRepositoryVariables(p.seeded, 2)
	kind := kindOf(t, repositoryVariable)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock(noWaits) + kind.resource(b, p, `key = "WAITED"`, `value = "x"`),
				Check:  kind.holds(t, b, p, "WAITED", "x", false),
			},
		},
	})
}

func TestRepositoryVariable_SaysWhenItsRepositoryNeverShows(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock(`verify = { interval = "0s", max_attempts = 2 }`) +
					kindOf(t, repositoryVariable).resource(b, parents{repository: "nosuchrepository"}, `key = "NEVER"`, `value = "x"`),
				ExpectError: wrappedMessage("Bitbucket does not find the workspace acme, repository nosuchrepository, which does not exist or does not show yet"),
			},
		},
	})
}

func TestDeploymentVariable_KeepsItsStateAfterItsEnvironmentsDelete(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := kindOf(t, deploymentVariable)
	config := kind.config(b, p, `key = "KEPT"`, `value = "x"`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Deployments.DeleteEnvironment(t.Context(), b.workspace, p.repository, p.environment))
				},
				Config: config,
				Check:  kind.holds(t, b, p, "KEPT", "x", false),
			},
		},
	})
}

// importByUUID returns the test variable's import id with the UUID the state holds.
func importByUUID(kind variableKind, b *backend, p parents) resource.ImportStateIdFunc {
	return func(state *terraform.State) (string, error) {
		uuid, err := kind.uuidOf(state)
		return kind.importPrefix(b, p) + uuid, err
	}
}

// changeOutside changes the variable with key outside Terraform, as someone in Bitbucket's settings would.
func changeOutside(t *testing.T, kind variableKind, b *backend, p parents, key string, variable models.PipelineVariableRequest) {
	t.Helper()

	held, err := kind.held(t, b, p, key)
	require.NoError(t, err)
	require.NoError(t, kind.update(t.Context(), b, p, held.UUID, variable))
}

// deleteOutside deletes the variable with key outside Terraform.
func deleteOutside(t *testing.T, kind variableKind, b *backend, p parents, key string) {
	t.Helper()

	held, err := kind.held(t, b, p, key)
	require.NoError(t, err)
	require.NoError(t, kind.remove(t.Context(), b, p, held.UUID))
}

func TestVariables_ShowBitbucketsRefusalOfARead(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			config := kind.config(b, p, `key = "REFUSED"`, `value = "x"`)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: config,
					},
					{
						PreConfig: func() {
							b.fake.FailNext(http.StatusForbidden, 1)
						},
						Config:      config,
						ExpectError: regexp.MustCompile(`Cannot read .* variable REFUSED(?s:.*)403 Forbidden`),
					},
				},
			})
		})
	}
}

func TestVariables_ShowBitbucketsRefusalOfARenameOntoAKeyItHas(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			_, err := kind.create(t.Context(), b, p, models.PipelineVariableRequest{Key: "TAKEN", Value: "x"})
			require.NoError(t, err)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(b, p, `key = "MINE"`, `value = "x"`),
					},
					{
						Config:      kind.config(b, p, `key = "TAKEN"`, `value = "x"`),
						ExpectError: regexp.MustCompile(`Cannot update .* variable TAKEN(?s:.*)409 Conflict`),
					},
				},
			})
		})
	}
}

func TestDeploymentVariable_RefusesAnEnvironmentBitbucketDoesNot(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		environment   string
		expectedError string
	}{
		{
			name:          "a UUID without braces",
			environment:   "4f9c2a71-3d8e-4b6a-9c0d-2e7f1a5b8c3d",
			expectedError: `Attribute environment must be a UUID in braces`,
		},
		{
			name:          "a UUID in capitals, which an import keeps in lowercase",
			environment:   "{4F9C2A71-3D8E-4B6A-9C0D-2E7F1A5B8C3D}",
			expectedError: `Attribute environment must be a UUID in braces, in lowercase`,
		},
		{
			name:          "the all-zero UUID, which Bitbucket refuses",
			environment:   "{00000000-0000-0000-0000-000000000000}",
			expectedError: `is the all-zero UUID, which Bitbucket refuses as an environment`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      kindOf(t, deploymentVariable).config(b, parents{repository: "tfacc", environment: testCase.environment}, `key = "KEY"`, `value = "x"`),
						ExpectError: regexp.MustCompile(testCase.expectedError),
					},
				},
			})
		})
	}
}

func TestVariables_ImportOfAKeyTheParentLacksFindsNothing(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := kindOf(t, repositoryVariable)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:        b.providerBlock(`verify = { interval = "0s", max_attempts = 2 }`) + kind.resource(b, p, `key = "NOSUCH"`, `value = "x"`),
				ResourceName:  kind.address(),
				ImportState:   true,
				ImportStateId: kind.importPrefix(b, p) + "NOSUCH",
				ExpectError:   regexp.MustCompile(`Cannot import non-existent remote object`),
			},
		},
	})
}

func TestDeploymentVariable_ARefreshLooksAgainForAVariableItsListLeftOut(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := kindOf(t, deploymentVariable)
	variable := b.fake.SeedDeploymentVariable(p.seeded, p.environment, fakebitbucket.NewVariable(fakebitbucket.Variable.WithKey("LEFT_OUT")))
	b.fake.HideVariable(variable, 1)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:             b.providerBlock(noWaits) + kind.resource(b, p, `key = "LEFT_OUT"`, fmt.Sprintf("value = %q", variable.Value)),
				ResourceName:       kind.address(),
				ImportState:        true,
				ImportStateId:      kind.importPrefix(b, p) + variable.UUID,
				ImportStatePersist: true,
			},
		},
	})
}

func TestVariables_DeleteAVariableAlreadyGone(t *testing.T) {
	// A delete that finds the variable gone counts it deleted; a destroy without a refresh sends one.
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			run := newTerraformRun(t)
			run.write("main.tf", terraformBlock(ourProvider())+b.providerBlock(noWaits)+kind.resource(b, p, `key = "GONE"`, `value = "x"`))
			run.terraform("init", "-input=false")
			run.terraform("apply", "-auto-approve", "-input=false")

			deleteOutside(t, kind, b, p, "GONE")

			run.terraform("destroy", "-auto-approve", "-input=false", "-refresh=false")
		})
	}
}

func TestRepositoryVariable_CreatesAgainAfterBitbucketRefusesWith429(t *testing.T) {
	// A create that waits for its parent leaves a 429 to the client's own retries.
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := kindOf(t, repositoryVariable)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					b.fake.FailNext(http.StatusTooManyRequests, 1)
				},
				Config: b.providerBlock(noWaits) + kind.resource(b, p, `key = "REFUSED_ONCE"`, `value = "x"`),
				Check:  kind.holds(t, b, p, "REFUSED_ONCE", "x", false),
			},
		},
	})
}

func TestDeploymentVariable_ImportTakesItsUUIDInCapitals(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := kindOf(t, deploymentVariable)
	variable := b.fake.SeedDeploymentVariable(p.seeded, p.environment, fakebitbucket.NewVariable(
		fakebitbucket.Variable.WithUUID("{4f9c2a71-3d8e-4b6a-9c0d-2e7f1a5b8c3d}"),
		fakebitbucket.Variable.WithKey("CAPITALS"),
	))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:        b.providerBlock() + kind.resource(b, p, `key = "CAPITALS"`, fmt.Sprintf("value = %q", variable.Value)),
				ResourceName:  kind.address(),
				ImportState:   true,
				ImportStateId: kind.importPrefix(b, p) + strings.ToUpper(variable.UUID),
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].Attributes["key"] != "CAPITALS" {
						return fmt.Errorf("the import found %d variables, not CAPITALS", len(states))
					}

					return nil
				},
			},
		},
	})
}

func TestVariables_ARefreshRidesOutARateLimit(t *testing.T) {
	// A deployment variable's refresh lists, as does an import by key; the client tries a 429 again either way.
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			config := kind.config(b, p, `key = "LIMITED"`, `value = "x"`)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: config,
					},
					{
						PreConfig: func() { b.fake.FailNext(http.StatusTooManyRequests, 3) },
						Config:    config,
						PlanOnly:  true,
					},
				},
			})
		})
	}
}

// wrappedMessage matches message in Terraform's output, which wraps a long one at any space.
func wrappedMessage(message string) *regexp.Regexp {
	words := strings.Fields(message)
	for i, word := range words {
		words[i] = regexp.QuoteMeta(word)
	}

	return regexp.MustCompile(strings.Join(words, `\s+`))
}

func TestVariables_ReplaceAVariableWhoseParentChanges(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			movedTo, movedParents := kind.elsewhere(b, p)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(b, p, `key = "MOVED"`, `value = "x"`),
					},
					{
						Config: b.providerBlock() + kind.resource(movedTo, movedParents, `key = "MOVED"`, `value = "x"`),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(kind.address(), plancheck.ResourceActionReplace)},
						},
						Check: kind.holds(t, movedTo, movedParents, "MOVED", "x", false),
					},
				},
			})
		})
	}
}

func TestVariables_GiveTheImportIDOfAVariableMadeAgainOutsideTerraform(t *testing.T) {
	// The refresh finds the variable gone, and the create after it is refused with the import id of
	// the one made outside Terraform, where DrFaust92 planned to make it again on every run.
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			config := b.providerBlock(noWaits) + kind.resource(b, p, keyArgument("AGAIN"), `value = "x"`)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: config,
					},
					{
						PreConfig: func() {
							deleteOutside(t, kind, b, p, "AGAIN")
							_, err := kind.create(t.Context(), b, p, models.PipelineVariableRequest{Key: "AGAIN", Value: "y", Secured: true})
							require.NoError(t, err)
						},
						Config:      config,
						ExpectError: regexp.MustCompile(fmt.Sprintf(`Bitbucket already has the .* AGAIN(?s:.*)%s`, regexp.QuoteMeta(kind.importPrefix(b, p)+"AGAIN"))),
					},
				},
			})
		})
	}
}

func TestVariables_KeepTheirOwnSettings(t *testing.T) {
	// The provider block allows three tries and no read again; each resource's own settings win.
	t.Parallel()
	b := newFake(t)
	provider := b.providerBlock(`verify = { interval = "0s", max_attempts = 3 }`)
	elsewhere := parents{repository: "nosuchrepository"}
	kind := kindOf(t, repositoryVariable)

	t.Run("verify on the resource paces the create", func(t *testing.T) {
		t.Parallel()

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(t),
			Steps: []resource.TestStep{
				{
					Config:      provider + kind.resource(b, elsewhere, keyArgument("OWN"), `value = "x"`, `verify = { interval = "0s", max_attempts = 1 }`),
					ExpectError: wrappedMessage("The create went out up to 1 times"),
				},
			},
		})
	})

	t.Run("timeouts.create on the resource ends the create", func(t *testing.T) {
		t.Parallel()

		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(t),
			Steps: []resource.TestStep{
				{
					Config: provider + kind.resource(b, elsewhere, keyArgument("OWN"), `value = "x"`,
						`verify = { interval = "1s", max_attempts = 100 }`, `timeouts = { create = "2s" }`),
					ExpectError: regexp.MustCompile(`timeouts\.create of 2s ran out`),
				},
			},
		})
	})
}

func TestDeploymentVariable_ReadsBackAtItsOwnVerify(t *testing.T) {
	// The provider block allows two lists; the resource's five outlast the three that leave it out.
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := kindOf(t, deploymentVariable)
	b.fake.HideNewVariables(3)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock(`verify = { interval = "0s", max_attempts = 2 }`) +
					kind.resource(b, p, keyArgument("OWN"), `value = "x"`, `verify = { interval = "0s", max_attempts = 5 }`),
				Check: kind.holds(t, b, p, "OWN", "x", false),
			},
		},
	})
}

func TestVariables_SendNothingWhenOnlyTheirSettingsChange(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			var sent int

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(b, p, keyArgument("SETTINGS"), `value = "x"`),
					},
					{
						PreConfig: func() { sent = b.sentUpdates() },
						Config: kind.config(b, p, keyArgument("SETTINGS"), `value = "x"`,
							`verify = { interval = "0s" }`, `timeouts = { create = "10m" }`),
						Check: func(*terraform.State) error {
							if b.sentUpdates() != sent {
								return fmt.Errorf("a change of the settings alone sent %d updates", b.sentUpdates()-sent)
							}

							return nil
						},
					},
				},
			})
		})
	}
}

func TestVariables_ShowBitbucketsRefusalOfAWrite(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			config := b.providerBlock(noWaits) + kind.resource(b, p, keyArgument("REFUSED"), `value = "x"`)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						PreConfig:   func() { b.fake.FailNext(http.StatusForbidden, 1) },
						Config:      config,
						ExpectError: regexp.MustCompile(`Cannot create`),
					},
					{
						PreConfig:     func() { b.fake.FailNext(http.StatusForbidden, 1) },
						Config:        config,
						ResourceName:  kind.address(),
						ImportState:   true,
						ImportStateId: kind.importPrefix(b, p) + "REFUSED",
						ExpectError:   regexp.MustCompile(`Cannot read`),
					},
					{
						Config:        config,
						ResourceName:  kind.address(),
						ImportState:   true,
						ImportStateId: kind.importPrefix(b, p) + "A-KEY",
						ExpectError:   wrappedMessage("its key, A-KEY, must hold only ASCII letters, digits and underscores, and not start with a digit"),
					},
				},
			})
		})
	}
}

func TestRepositoryVariable_StopsAtAServerErrorOnItsCreate(t *testing.T) {
	// A create that waits for its parent sends again after a 404 only: after a 500, Bitbucket may have
	// made the variable.
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := kindOf(t, repositoryVariable)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { b.fake.FailNext(http.StatusInternalServerError, 1) },
				Config:      b.providerBlock(`verify = { interval = "0s", max_attempts = 5 }`) + kind.resource(b, p, keyArgument("ONCE"), `value = "x"`),
				ExpectError: regexp.MustCompile(`Cannot create`),
			},
			{
				PreConfig: func() { require.Equal(t, 1, b.sentCreates(), "the create was sent again after a 500") },
				Config:    b.providerBlock(noWaits) + kind.resource(b, p, keyArgument("ONCE"), `value = "x"`),
			},
		},
	})
}

func TestVariables_ShowBitbucketsRefusalOfADelete(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			run := newTerraformRun(t)
			run.write("main.tf", terraformBlock(ourProvider())+b.providerBlock(noWaits)+kind.resource(b, p, keyArgument("KEPT"), `value = "x"`))
			run.terraform("init", "-input=false")
			run.terraform("apply", "-auto-approve", "-input=false")

			b.fake.FailNext(http.StatusForbidden, 1)
			output := run.terraformFails("destroy", "-auto-approve", "-input=false", "-refresh=false")

			assert.Contains(t, output, "Cannot delete")
			run.terraform("destroy", "-auto-approve", "-input=false", "-refresh=false")
		})
	}
}

func TestVariables_TakeTheirWorkspaceByItsUUID(t *testing.T) {
	t.Parallel()

	for _, kind := range variableKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			byUUID := *b
			byUUID.workspace = b.seeded.UUID

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(&byUUID, p, keyArgument("BY_UUID"), `value = "x"`),
						Check:  kind.holds(t, b, p, "BY_UUID", "x", false),
					},
					{
						ResourceName:                         kind.address(),
						ImportState:                          true,
						ImportStateVerify:                    true,
						ImportStateVerifyIdentifierAttribute: "uuid",
						ImportStateId:                        kind.importPrefix(&byUUID, p) + "BY_UUID",
					},
				},
			})
		})
	}
}
