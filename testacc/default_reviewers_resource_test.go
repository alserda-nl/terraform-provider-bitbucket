package testacc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// The test default reviewers' addresses in the configuration.
const (
	repositoryReviewersAddress = "bitbucket_repository_default_reviewers.test"
	projectReviewersAddress    = "bitbucket_project_default_reviewers.test"
)

// hiddenReviewersWarning is the summary of the warning about reviewers who cannot read the repository.
const hiddenReviewersWarning = "Default reviewers who cannot read the repository"

func TestRepositoryDefaultReviewers_AreAddedInTheApplyThatMakesTheRepositoryImportedAndRemoved(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-reviewers-apply"
	me := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryReviewersConfig(p, slug, me),
				Check:  b.repositoryReviewersAre(slug, me),
			},
			{
				Config:                               b.repositoryReviewersConfig(p, slug, me),
				ResourceName:                         repositoryReviewersAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "repository",
				ImportStateId:                        fmt.Sprintf("%s/%s", b.workspace, slug),
			},
			{
				Config: b.repositoryReviewersConfig(p, slug),
				Check:  b.repositoryReviewersAre(slug),
			},
		},
	})
}

func TestRepositoryDefaultReviewers_AddsAgainAReviewerRemovedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-reviewers-outside"
	me := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryReviewersConfig(p, slug, me),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.PullRequests.RemoveDefaultReviewer(t.Context(), b.workspace, slug, me))
				},
				Config: b.repositoryReviewersConfig(p, slug, me),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryReviewersAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.repositoryReviewersAre(slug, me),
			},
		},
	})
}

func TestRepositoryDefaultReviewers_RefuseToTakeOverReviewersAddedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-reviewers-taken"
	me := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryReviewersConfig(p, slug),
			},
			{
				PreConfig: func() {
					untilShown(t, func(ctx context.Context) error {
						_, err := b.client.PullRequests.AddDefaultReviewer(ctx, b.workspace, slug, me)
						return err
					})
				},
				Config:      b.repositoryReviewersConfig(p, slug, me),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Bitbucket already has the default reviewers of repository.*%s/%s`, b.workspace, slug)),
			},
		},
	})
}

func TestRepositoryDefaultReviewers_SwapAReviewer(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	jane, john := b.reader(p), b.reader(p)
	me := fakebitbucket.User().UUID

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.ownRepositoryReviewersConfig(p, me, jane.UUID),
				Check:  b.repositoryReviewersAre(p.repository, me, jane.UUID),
			},
			{
				Config: b.ownRepositoryReviewersConfig(p, me, john.UUID),
				Check:  b.repositoryReviewersAre(p.repository, me, john.UUID),
			},
		},
	})
}

func TestRepositoryDefaultReviewers_KeepWhatACreateAddedBeforeAReviewerWhoCannotReadTheRepository(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	me := fakebitbucket.User().UUID

	// Sorted after the login account, so the create adds the login account first.
	jane := fakebitbucket.NewAccount()
	jane.UUID = "{ffffffff-ffff-4fff-bfff-ffffffffffff}"
	b.fake.SeedWorkspaceMember(b.seeded, jane)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.ownRepositoryReviewersConfig(p, me, jane.UUID),
				ExpectError: regexp.MustCompile(`cannot\s+be\s+added\s+as\s+a\s+default\s+reviewer\s+because\s+they\s+do\s+not\s+have\s+access`),
			},
			{
				// The state keeps the login account, as tainted, so the apply removes it before it adds both.
				PreConfig: func() {
					require.NoError(t, b.repositoryReviewersAre(p.repository, me)(nil))
					b.fake.GrantRepositoryAccess(p.seeded, jane)
				},
				Config: b.ownRepositoryReviewersConfig(p, me, jane.UUID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryReviewersAddress, plancheck.ResourceActionReplace)},
				},
				Check: b.repositoryReviewersAre(p.repository, me, jane.UUID),
			},
		},
	})
}

func TestRepositoryDefaultReviewers_KeepWhatAnUpdateChangedBeforeAReviewerWhoCannotReadTheRepository(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	jane := b.reader(p)
	john := b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())
	me := fakebitbucket.User().UUID

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.ownRepositoryReviewersConfig(p, me, jane.UUID),
			},
			{
				// The update adds before it removes, so the refused add leaves jane in place.
				Config:      b.ownRepositoryReviewersConfig(p, me, john.UUID),
				ExpectError: regexp.MustCompile(`cannot\s+be\s+added\s+as\s+a\s+default\s+reviewer`),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.repositoryReviewersAre(p.repository, me, jane.UUID)(nil))
					b.fake.GrantRepositoryAccess(p.seeded, john)
				},
				Config: b.ownRepositoryReviewersConfig(p, me, john.UUID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryReviewersAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.repositoryReviewersAre(p.repository, me, john.UUID),
			},
		},
	})
}

func TestRepositoryDefaultReviewers_SayTheirRepositoryIsNotFound(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock(noWaits) + resourceBlock("bitbucket_repository_default_reviewers",
					fmt.Sprintf("workspace = %q", b.workspace),
					`repository = "nope"`,
					reviewersArgument([]string{fakebitbucket.User().UUID}),
					`verify = { max_attempts = 2 }`,
				),
				ExpectError: regexp.MustCompile(`(?s)Bitbucket does not find the repository acme/nope.*up to 2 times`),
			},
		},
	})
}

func TestRepositoryDefaultReviewers_KeepAReviewerWhoLosesReadAccessWithAWarningUntilTheyAreRemoved(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	jane := b.reader(p)
	me := fakebitbucket.User().UUID
	providers, warnings := recordWarnings(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providers,
		Steps: []resource.TestStep{
			{
				Config: b.ownRepositoryReviewersConfig(p, me, jane.UUID),
			},
			{
				PreConfig: func() {
					b.fake.RevokeRepositoryAccess(p.seeded, jane)
				},
				Config: b.ownRepositoryReviewersConfig(p, me, jane.UUID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: func(*terraform.State) error {
					return expect(warnings.has(hiddenReviewersWarning), "a warning about the reviewer who cannot read the repository")
				},
			},
			{
				// An import reads the list, which leaves the reviewer out.
				Config:        b.ownRepositoryReviewersConfig(p, me, jane.UUID),
				ResourceName:  repositoryReviewersAddress,
				ImportState:   true,
				ImportStateId: fmt.Sprintf("%s/%s", b.workspace, p.repository),
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					return reviewersOfImport(states, me)
				},
			},
			{
				Config: b.ownRepositoryReviewersConfig(p, me),
				Check: func(*terraform.State) error {
					b.fake.GrantRepositoryAccess(p.seeded, jane)
					_, err := b.client.PullRequests.GetDefaultReviewer(t.Context(), b.workspace, p.repository, jane.UUID)

					return expect(errors.Is(err, client.ErrNotFound), "no longer the reviewer who could not read the repository")
				},
			},
		},
	})
}

func TestRepositoryDefaultReviewers_LeaveTheStateWithTheirRepository(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	me := fakebitbucket.User().UUID

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.ownRepositoryReviewersConfig(p, me),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Repositories.Delete(t.Context(), b.workspace, p.repository))
				},
				Config:             b.ownRepositoryReviewersConfig(p, me),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestProjectDefaultReviewers_AreAddedInTheApplyThatMakesTheProjectImportedAndRemoved(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	me := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.projectReviewersConfig(key, me),
				Check:  b.projectReviewersAre(key, me),
			},
			{
				Config:                               b.projectReviewersConfig(key, me),
				ResourceName:                         projectReviewersAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "project_key",
				ImportStateId:                        fmt.Sprintf("%s/%s", b.workspace, key),
			},
			{
				Config: b.projectReviewersConfig(key),
				Check:  b.projectReviewersAre(key),
			},
		},
	})
}

func TestProjectDefaultReviewers_AddAgainAReviewerRemovedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	me := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.projectReviewersConfig(key, me),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Projects.RemoveDefaultReviewer(t.Context(), b.workspace, key, me))
				},
				Config: b.projectReviewersConfig(key, me),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(projectReviewersAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.projectReviewersAre(key, me),
			},
		},
	})
}

func TestProjectDefaultReviewers_AreDestroyedAfterAReviewerWasRemovedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	me := b.loginAccount(t)

	t.Cleanup(func() { b.removeProject(t, key) })
	run := newTerraformRun(t)
	run.write("main.tf", terraformBlock(ourProvider())+b.projectReviewersConfig(key, me))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")
	require.NoError(t, b.client.Projects.RemoveDefaultReviewer(t.Context(), b.workspace, key, me))

	// Without a refresh the destroy removes the reviewer the state holds, which Bitbucket refuses with 400.
	run.terraform("destroy", "-auto-approve", "-input=false", "-refresh=false")
}

func TestProjectDefaultReviewers_SwapAReviewerWhoNeedsNoAccess(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	key := testKey(t)
	jane := b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())
	john := b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())
	me := fakebitbucket.User().UUID

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.projectReviewersConfig(key, me, jane.UUID),
				Check:  b.projectReviewersAre(key, me, jane.UUID),
			},
			{
				Config: b.projectReviewersConfig(key, me, john.UUID),
				Check:  b.projectReviewersAre(key, me, john.UUID),
			},
		},
	})
}

func TestProjectDefaultReviewers_PassOnTheRefusalOfAUserWhoIsNotAMember(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	key := testKey(t)
	other := b.fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("other")))
	outsider := b.fake.SeedWorkspaceMember(other, fakebitbucket.NewAccount())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.projectReviewersConfig(key, outsider.UUID),
				ExpectError: regexp.MustCompile(`User is not a member of the workspace`),
			},
		},
	})
}

func TestProjectDefaultReviewers_RefuseToTakeOverReviewersAddedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	key := testKey(t)
	me := fakebitbucket.User().UUID

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.projectReviewersConfig(key),
			},
			{
				PreConfig: func() {
					_, err := b.client.Projects.AddDefaultReviewer(t.Context(), b.workspace, key, me)
					require.NoError(t, err)
				},
				Config:      b.projectReviewersConfig(key, me),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Bitbucket already has the default reviewers of project.*%s/%s`, b.workspace, key)),
			},
		},
	})
}

func TestDefaultReviewers_RefuseAtPlanTimeWhatBitbucketWouldReadBackOtherwise(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	cases := []struct {
		name      string
		reviewers string
		expected  string
	}{
		{
			name:      "an account ID",
			reviewers: `["557058:0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f"]`,
			expected:  `not\s+its\s+account\s+ID\s+or\s+username`,
		},
		{
			name:      "a UUID in capitals",
			reviewers: `["{0B9E1B2D-6B4C-4C5F-9F4E-1A2B3C4D5E6F}"]`,
			expected:  `in\s+lowercase`,
		},
		{
			name:      "no reviewer",
			reviewers: `[]`,
			expected:  `at\s+least\s+1`,
		},
	}

	for _, testCase := range cases {
		for _, parent := range []string{`repository = "website"`, `project_key = "WEB"`} {
			resourceType := "bitbucket_repository_default_reviewers"
			if strings.HasPrefix(parent, "project_key") {
				resourceType = "bitbucket_project_default_reviewers"
			}

			t.Run(fmt.Sprintf("%s, %s", resourceType, testCase.name), func(t *testing.T) {
				t.Parallel()

				resource.Test(t, resource.TestCase{
					ProtoV6ProviderFactories: factories(t),
					Steps: []resource.TestStep{
						{
							Config: b.providerBlock() + resourceBlock(resourceType,
								fmt.Sprintf("workspace = %q", b.workspace),
								parent,
								fmt.Sprintf("reviewers = %s", testCase.reviewers),
							),
							PlanOnly:    true,
							ExpectError: regexp.MustCompile(testCase.expected),
						},
					},
				})
			})
		}
	}
}

// loginAccount returns the UUID of the account the test's credential logs in with.
func (b *backend) loginAccount(t *testing.T) string {
	t.Helper()

	members, err := b.client.Workspaces.ListMembersByEmail(t.Context(), b.workspace, []string{b.loginEmail(t)})
	require.NoError(t, err)
	require.Len(t, members, 1, "the login account should be a member of the workspace")

	return members[0].User.UUID
}

// reader seeds a member of the fake's workspace who can read the parents' repository.
func (b *backend) reader(p parents) models.Account {
	member := b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())
	b.fake.GrantRepositoryAccess(p.seeded, member)

	return member
}

// repositoryReviewersConfig is a repository of the test's own at slug with the test default reviewers;
// no reviewer leaves the default reviewers out.
func (b *backend) repositoryReviewersConfig(p parents, slug string, reviewers ...string) string {
	config := b.ownRepositoryConfig(p, slug)
	if len(reviewers) == 0 {
		return config
	}

	return config + resourceBlock("bitbucket_repository_default_reviewers",
		fmt.Sprintf("workspace = %q", b.workspace),
		"repository = bitbucket_repository.test.slug",
		reviewersArgument(reviewers),
	)
}

// ownRepositoryReviewersConfig is the test default reviewers of the parents' repository, which the fake
// seeded for the test.
func (b *backend) ownRepositoryReviewersConfig(p parents, reviewers ...string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) + resourceBlock("bitbucket_repository_default_reviewers",
		fmt.Sprintf("workspace = %q", b.workspace),
		fmt.Sprintf("repository = %q", p.repository),
		reviewersArgument(reviewers),
	)
}

// projectReviewersConfig is a project with key and the test default reviewers; no reviewer leaves the
// default reviewers out.
func (b *backend) projectReviewersConfig(key string, reviewers ...string) string {
	config := b.projectConfig(keyArgument(key), nameArgument(key))
	if len(reviewers) == 0 {
		return config
	}

	return config + resourceBlock("bitbucket_project_default_reviewers",
		fmt.Sprintf("workspace = %q", b.workspace),
		"project_key = bitbucket_project.test.key",
		reviewersArgument(reviewers),
	)
}

// reviewersArgument is the reviewers argument holding the UUIDs.
func reviewersArgument(uuids []string) string {
	quoted := make([]string, 0, len(uuids))
	for _, uuid := range uuids {
		quoted = append(quoted, fmt.Sprintf("%q", uuid))
	}

	return fmt.Sprintf("reviewers = [%s]", strings.Join(quoted, ", "))
}

// repositoryReviewersAre checks that the repository at slug lists exactly the reviewers, waiting while
// it lists others.
func (b *backend) repositoryReviewersAre(slug string, reviewers ...string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		listed, err := b.client.PullRequests.ListDefaultReviewers(ctx, b.workspace, slug)
		if err != nil {
			return err
		}

		uuids := make([]string, 0, len(listed))
		for _, reviewer := range listed {
			uuids = append(uuids, reviewer.UUID)
		}

		return sameReviewers(uuids, reviewers)
	})
}

// projectReviewersAre checks that the project with key lists exactly the reviewers, waiting while it
// lists others.
func (b *backend) projectReviewersAre(key string, reviewers ...string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		listed, err := b.client.Projects.ListDefaultReviewers(ctx, b.workspace, key)
		if err != nil {
			return err
		}

		uuids := make([]string, 0, len(listed))
		for _, reviewer := range listed {
			uuids = append(uuids, reviewer.User.UUID)
		}

		return sameReviewers(uuids, reviewers)
	})
}

// sameReviewers says how listed differs from expected, in any order.
func sameReviewers(listed, expected []string) error {
	return expect(
		slices.Equal(slices.Sorted(slices.Values(listed)), slices.Sorted(slices.Values(expected))),
		fmt.Sprintf("the default reviewers %v, but %v", expected, listed),
	)
}

// reviewersOfImport checks that the one imported state holds exactly the reviewers.
func reviewersOfImport(states []*terraform.InstanceState, reviewers ...string) error {
	if len(states) != 1 {
		return fmt.Errorf("the import made %d states", len(states))
	}

	var imported []string
	for name, value := range states[0].Attributes {
		if strings.HasPrefix(name, "reviewers.") && name != "reviewers.#" {
			imported = append(imported, value)
		}
	}

	return sameReviewers(imported, reviewers)
}
