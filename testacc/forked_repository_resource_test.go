package testacc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// forkAddress is the test fork's address in the configuration.
const forkAddress = "bitbucket_forked_repository.test"

func TestForkedRepository_IsForkedImportedRenamedAndKeptForItsParentByUUID(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.delayNewForks()
	p := b.parents(t)
	parentUUID := b.repositoryUUID(t, p.repository)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			b.repositoryGone(t, "tfacc-fork-kept"),
			b.repositoryGone(t, "tfacc-fork-kept-renamed"),
		),
		Steps: []resource.TestStep{
			{
				Config: b.forkConfig(p.repository, "TFACC Fork Kept", `description = "A fork"`, `language = "go"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(forkAddress, "slug", "tfacc-fork-kept"),
					resource.TestCheckResourceAttr(forkAddress, "parent.uuid", parentUUID),
					resource.TestCheckResourceAttr(forkAddress, "project_key", testProjectKey),
					resource.TestCheckResourceAttr(forkAddress, "inherit_branching_model", "false"),
					resource.TestCheckResourceAttr(forkAddress, "inherit_default_merge_strategy", "false"),
					b.repositoryHolds(t, "tfacc-fork-kept", func(held repositoryState) error {
						return errors.Join(
							expect(held.repository.Parent != nil && held.repository.Parent.UUID == parentUUID, "the fork's parent"),
							expect(held.repository.Description == "A fork", "the description A fork"),
							expect(held.repository.Language == "go", "the language go"),
							expect(held.repository.IsPrivate, "a private fork"),
							expect(!held.pipelines, "Pipelines off"),
						)
					}),
				),
			},
			{
				Config:                               b.forkConfig(p.repository, "TFACC Fork Kept", `description = "A fork"`, `language = "go"`),
				ResourceName:                         forkAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return fmt.Sprintf("%s/%s", b.workspace, state.RootModule().Resources[forkAddress].Primary.Attributes["uuid"]), nil
				},
			},
			{
				Config: b.forkConfig(p.repository, "TFACC Fork Kept Renamed", `description = "A fork"`, `language = "go"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(forkAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(forkAddress, "slug", "tfacc-fork-kept-renamed"),
			},
			{
				// The parent by its UUID is the same parent, which keeps the fork.
				Config: b.forkConfig(parentUUID, "TFACC Fork Kept Renamed", `description = "A fork"`, `language = "go"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(forkAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(forkAddress, "parent.repository", parentUUID),
			},
		},
	})
}

func TestForkedRepository_TakesItsParentsForkPolicyUnlessItSetsOne(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.delayNewForks()
	p := b.parents(t)
	b.createRepositoryOutside(t, p, "tfacc-fork-policy", "")
	b.changeRepositoryOutside(t, b.repositoryUUID(t, "tfacc-fork-policy"), models.RepositoryUpdate{
		ForkPolicy: new(models.ForkPolicyNoPublicForks),
		Website:    new("https://example.com"),
	})
	config := func(arguments ...string) string {
		return b.forkConfig("tfacc-fork-policy", "TFACC Fork Policy Taken", append(arguments, `description = "A fork"`)...)
	}
	holds := func(policy string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(forkAddress, "fork_policy", policy),
			b.repositoryHolds(t, "tfacc-fork-policy-taken", func(held repositoryState) error {
				return errors.Join(
					expect(held.repository.ForkPolicy == policy, "the fork policy "+policy),
					expect(held.repository.Description == "A fork", "the description A fork"),
					expect(held.repository.Website == "", "no website"),
				)
			}),
		)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.repositoryGone(t, "tfacc-fork-policy-taken"),
		Steps: []resource.TestStep{
			{
				Config: config(),
				Check:  holds(models.ForkPolicyNoPublicForks),
			},
			{
				// The plan refuses what Bitbucket would refuse only during the apply.
				Config:      config("is_private = false"),
				ExpectError: wrappedMessage("Bitbucket refuses the fork policy no_public_forks for a public repository"),
			},
			{
				Config: config(`fork_policy = "allow_forks"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(forkAddress, plancheck.ResourceActionUpdate)},
				},
				Check: holds(models.ForkPolicyAllowForks),
			},
			{
				// Left out again, the policy stays as Bitbucket has it.
				Config: config(),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(forkAddress, plancheck.ResourceActionNoop)},
				},
				Check: holds(models.ForkPolicyAllowForks),
			},
		},
	})
}

func TestForkedRepository_SetsItsOwnForkPolicyOnANewFork(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.delayNewForks()
	p := b.parents(t)
	b.createRepositoryOutside(t, p, "tfacc-fork-policy-own", "")
	b.changeRepositoryOutside(t, b.repositoryUUID(t, "tfacc-fork-policy-own"), models.RepositoryUpdate{ForkPolicy: new(models.ForkPolicyNoPublicForks)})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.repositoryGone(t, "tfacc-fork-policy-set"),
		Steps: []resource.TestStep{
			{
				Config: b.forkConfig("tfacc-fork-policy-own", "TFACC Fork Policy Set", `fork_policy = "allow_forks"`),
				Check: b.repositoryHolds(t, "tfacc-fork-policy-set", func(held repositoryState) error {
					return expect(held.repository.ForkPolicy == models.ForkPolicyAllowForks, "the fork policy allow_forks")
				}),
			},
		},
	})
}

func TestForkedRepository_IsMadeAgainForAnotherParent(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.delayNewForks()
	p := b.parents(t)
	b.createRepositoryOutside(t, p, "tfacc-fork-other-parent", "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.repositoryGone(t, "tfacc-fork-replaced"),
		Steps: []resource.TestStep{
			{
				Config: b.forkConfig(p.repository, "TFACC Fork Replaced"),
			},
			{
				Config: b.forkConfig("tfacc-fork-other-parent", "TFACC Fork Replaced"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(forkAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: b.repositoryHolds(t, "tfacc-fork-replaced", func(held repositoryState) error {
					parent := held.repository.Parent
					return expect(parent != nil && parent.FullName == b.workspace+"/tfacc-fork-other-parent", "the other parent")
				}),
			},
		},
	})
}

func TestForkedRepository_ShowsAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.delayNewForks()
	p := b.parents(t)
	config := b.forkConfig(p.repository, "TFACC Fork Outside", `description = "As configured"`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.repositoryGone(t, "tfacc-fork-outside"),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					b.changeRepositoryOutside(t, b.repositoryUUID(t, "tfacc-fork-outside"), models.RepositoryUpdate{Description: new("Changed")})
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(forkAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.repositoryHolds(t, "tfacc-fork-outside", func(held repositoryState) error {
					return expect(held.repository.Description == "As configured", "the configured description again")
				}),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Repositories.Delete(t.Context(), b.workspace, "tfacc-fork-outside"))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(forkAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestForkedRepository_RefusesAtPlanTimeAForkThatTakesItsParentsSlug(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.forkConfig(p.repository, p.repository),
				PlanOnly:    true,
				ExpectError: wrappedMessage("which Bitbucket refuses for a fork in its parent's workspace"),
			},
		},
	})
}

func TestForkedRepository_NamesTheImportIDOfAForkTheWorkspaceHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.delayNewForks()
	p := b.parents(t)
	b.forkOutside(t, p.repository, "TFACC Fork Taken")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.forkConfig(p.repository, "TFACC Fork Taken"),
				ExpectError: regexp.MustCompile(fmt.Sprintf(
					`(?s)Bitbucket already has the fork TFACC Fork Taken.*terraform import\s+'bitbucket_forked_repository.<name>'\s+'%s/tfacc-fork-taken'`,
					b.workspace,
				)),
			},
		},
	})
}

func TestForkedRepository_PassesOnBitbucketsRefusals(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	b.createRepositoryOutside(t, p, "tfacc-fork-name-held", "TFACC Fork Name Held")
	b.createRepositoryOutside(t, p, "tfacc-fork-no-forks", "")
	b.changeRepositoryOutside(t, b.repositoryUUID(t, "tfacc-fork-no-forks"), models.RepositoryUpdate{ForkPolicy: new(models.ForkPolicyNoForks)})

	cases := []struct {
		name     string
		config   string
		expected string
	}{
		{
			name:     "a name a repository that is not a fork has",
			config:   b.forkConfig(p.repository, "TFACC Fork Name Held"),
			expected: "already has a repository with this name.",
		},
		{
			name:     "a public fork in a private project",
			config:   b.forkConfig(p.repository, "TFACC Fork Public", "is_private = false"),
			expected: "Private projects cannot contain public repositories.",
		},
		{
			name:     "a parent that forbids forks",
			config:   b.forkConfig("tfacc-fork-no-forks", "TFACC Fork Forbidden"),
			expected: "does not allow forking.",
		},
	}

	steps := make([]resource.TestStep, len(cases))
	for i, testCase := range cases {
		steps[i] = resource.TestStep{
			Config:      testCase.config,
			ExpectError: wrappedMessage(testCase.expected),
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps:                    steps,
	})
}

func TestForkedRepository_IsForkedIntoAnotherWorkspace(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	other := b.fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("elsewhere")))
	b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(other), fakebitbucket.Project.WithKey(testProjectKey)))
	b.delayNewForks()
	config := b.providerBlock(noWaits) + resourceBlock("bitbucket_forked_repository",
		`workspace   = "elsewhere"`,
		`name        = "TFACC Fork Elsewhere"`,
		fmt.Sprintf("parent      = { workspace = %q, repository = %q }", b.workspace, p.repository),
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(forkAddress, "workspace", "elsewhere"),
					resource.TestCheckResourceAttr(forkAddress, "project_key", testProjectKey),
					resource.TestCheckResourceAttr(forkAddress, "parent.workspace", b.workspace),
				),
			},
		},
	})
}

// forkConfig is a provider block that reads again at once against the fake, and the test fork of the
// repository parent of the test workspace, in the tests' project, with arguments after those.
func (b *backend) forkConfig(parent, name string, arguments ...string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) + resourceBlock("bitbucket_forked_repository", slices.Concat([]string{
		fmt.Sprintf("workspace   = %q", b.workspace),
		fmt.Sprintf("name        = %q", name),
		fmt.Sprintf("project_key = %q", testProjectKey),
		fmt.Sprintf("parent      = { workspace = %q, repository = %q }", b.workspace, parent),
	}, arguments)...)
}

// delayNewForks makes the fake's new forks answer their first reads and updates with Bitbucket's 403.
func (b *backend) delayNewForks() {
	if !b.againstTestWorkspace() {
		b.fake.DelayNewForks(2)
	}
}

// repositoryUUID returns the UUID of the test workspace's repository at slug.
func (b *backend) repositoryUUID(t *testing.T, slug string) string {
	t.Helper()

	var uuid string
	untilShown(t, func(ctx context.Context) error {
		repository, err := b.client.Repositories.Get(ctx, b.workspace, slug)
		if err != nil {
			return err
		}

		uuid = repository.UUID
		return nil
	})

	return uuid
}

// forkOutside forks the test workspace's repository parent outside Terraform as name, in the tests'
// project, and deletes the fork after the test.
func (b *backend) forkOutside(t *testing.T, parent, name string) {
	t.Helper()

	fork, err := b.client.Repositories.Fork(t.Context(), b.workspace, parent, models.ForkRequest{
		IsPrivate: true,
		Name:      name,
		Project:   &models.ProjectKey{Key: testProjectKey},
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		if err := b.client.Repositories.Delete(ctx, b.workspace, fork.UUID); err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing the fork %s: %v", fork.Slug, err)
		}
	})

	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Repositories.Get(ctx, b.workspace, fork.UUID)
		return err
	})
}
