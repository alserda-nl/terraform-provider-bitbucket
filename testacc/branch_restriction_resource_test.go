package testacc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// restrictionAddress is the test branch restriction's address in the configuration.
const restrictionAddress = "bitbucket_branch_restriction.test"

func TestBranchRestriction_IsCreatedUpdatedImportedAndDestroyed(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	pattern := testBranch(t) + "/*"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.restrictionsGone(p, pattern),
		Steps: []resource.TestStep{
			{
				Config: b.restrictionConfig(p, `kind = "require_approvals_to_merge"`, fmt.Sprintf("pattern = %q", pattern), "value = 1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(restrictionAddress, "branch_match_kind", "glob"),
					resource.TestCheckNoResourceAttr(restrictionAddress, "users"),
					resource.TestCheckNoResourceAttr(restrictionAddress, "pipelines_source_branches"),
					b.restrictionHolds(t, p, func(restriction *models.BranchRestriction) error {
						return expect(restriction.Pattern == pattern && restriction.Value != nil && *restriction.Value == 1, "the restriction with value 1")
					}),
				),
			},
			{
				// The value changes in place: the restriction keeps its id.
				Config: b.restrictionConfig(p, `kind = "require_approvals_to_merge"`, fmt.Sprintf("pattern = %q", pattern), "value = 2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(restrictionAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.restrictionHolds(t, p, func(restriction *models.BranchRestriction) error {
					return expect(restriction.Value != nil && *restriction.Value == 2, "value 2")
				}),
			},
			{
				Config:            b.restrictionConfig(p, `kind = "require_approvals_to_merge"`, fmt.Sprintf("pattern = %q", pattern), "value = 2"),
				ResourceName:      restrictionAddress,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return b.workspace + "/" + p.repository + "/" + state.RootModule().Resources[restrictionAddress].Primary.Attributes["id"], nil
				},
			},
			{
				// Another kind is another restriction.
				Config: b.restrictionConfig(p, `kind = "require_passing_builds_to_merge"`, fmt.Sprintf("pattern = %q", pattern), "value = 2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(restrictionAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
	})
}

func TestBranchRestriction_ExceptsTheUsersAndPipelinesItNames(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	pattern := testBranch(t)
	user := b.testAccount(t, p)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.restrictionConfig(p, `kind = "push"`, fmt.Sprintf("pattern = %q", pattern),
					fmt.Sprintf("users = [%q]", user), `pipelines_source_branches = ["release/1.0", "main"]`),
				Check: b.restrictionHolds(t, p, func(restriction *models.BranchRestriction) error {
					branches := slices.Sorted(slices.Values(restriction.PipelinesSourceBranches))
					return errors.Join(
						expect(len(restriction.Users) == 1 && restriction.Users[0].UUID == user, "the test account excepted"),
						expect(slices.Equal(branches, []string{"main", "release/1.0"}), fmt.Sprintf("the pipelines' branches, not %v", branches)),
					)
				}),
			},
			{
				// Left out, they are emptied: every write sends the whole restriction.
				Config: b.restrictionConfig(p, `kind = "push"`, fmt.Sprintf("pattern = %q", pattern)),
				Check: b.restrictionHolds(t, p, func(restriction *models.BranchRestriction) error {
					return expect(len(restriction.Users) == 0 && len(restriction.PipelinesSourceBranches) == 0, "nobody excepted")
				}),
			},
		},
	})
}

func TestBranchRestriction_ExceptsTheUsersARestrictionOfMergesNames(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	pattern := testBranch(t)
	user := b.testAccount(t, p)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.restrictionConfig(p, `kind = "restrict_merges"`, fmt.Sprintf("pattern = %q", pattern), fmt.Sprintf("users = [%q]", user)),
				Check: b.restrictionHolds(t, p, func(restriction *models.BranchRestriction) error {
					return expect(len(restriction.Users) == 1 && restriction.Users[0].UUID == user, "the test account excepted")
				}),
			},
		},
	})
}

func TestBranchRestriction_MatchesABranchTypeAndWarnsOfOneTheModelSwitchedOff(t *testing.T) {
	// Not parallel: the cases share the repository's branching model.
	b := newBackend(t)
	p := b.parents(t)
	switchedOff := resourceBlock("bitbucket_repository_branching_model",
		fmt.Sprintf("workspace = %q", b.workspace),
		fmt.Sprintf("repository = %q", p.repository),
		`branch_type = [{ kind = "feature", enabled = false }]`,
	)

	cases := []struct {
		name       string
		branchType string
		model      string
		warns      bool
	}{
		{
			name:       "production, which a new repository's model has switched off",
			branchType: "production",
			warns:      true,
		},
		{
			name:       "feature, which a new repository's model has switched on",
			branchType: "feature",
		},
		{
			name:       "feature, which the configuration's model switches off",
			branchType: "feature",
			model:      switchedOff,
			warns:      true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			providers, warnings := recordWarnings(t, "Branch type switched off")
			arguments := []string{`kind = "force"`, `branch_match_kind = "branching_model"`, fmt.Sprintf("branch_type = %q", testCase.branchType)}
			if testCase.model != "" {
				arguments = append(arguments, "depends_on = [bitbucket_repository_branching_model.test]")
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: providers,
				Steps: []resource.TestStep{
					{
						Config: b.restrictionConfig(p, arguments...) + testCase.model,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckNoResourceAttr(restrictionAddress, "pattern"),
							b.restrictionHolds(t, p, func(restriction *models.BranchRestriction) error {
								return expect(restriction.BranchType == testCase.branchType && restriction.Pattern == "", "a restriction on "+testCase.branchType)
							}),
							func(*terraform.State) error {
								return expect(warnings.has("Branch type switched off") == testCase.warns, fmt.Sprintf("a warning: %t", testCase.warns))
							},
						),
					},
				},
			})
		})
	}
}

func TestBranchRestriction_ExceptsAGroupThatMayWriteAndLosesItWithThePermission(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	group := b.testGroup(t)
	own := p
	own.repository = "tfacc-restriction-groups"
	// Taken from the permission, the slug makes Terraform grant it before Bitbucket checks it.
	excepted := "groups = [bitbucket_repository_group_permission.test.group_slug]"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.groupRestrictionConfig(own, group, true, excepted),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemAttr(restrictionAddress, "groups.*", group),
					b.restrictionHolds(t, own, exceptsGroups(group)),
				),
			},
			{
				// Bitbucket takes the group out with its permission, which the next plan shows.
				Config:             b.groupRestrictionConfig(own, group, false, fmt.Sprintf("groups = [%q]", group)),
				ExpectNonEmptyPlan: true,
				Check:              b.restrictionHolds(t, own, exceptsGroups()),
			},
			{
				Config: b.groupRestrictionConfig(own, group, true, excepted),
				Check:  b.restrictionHolds(t, own, exceptsGroups(group)),
			},
			{
				// Left out, the groups are emptied: every write sends the whole restriction.
				Config: b.groupRestrictionConfig(own, group, true),
				Check:  b.restrictionHolds(t, own, exceptsGroups()),
			},
		},
	})
}

func TestBranchRestriction_PassesOnBitbucketsRefusalOfAGroupThatMayNotWrite(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	group := b.testGroup(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.restrictionConfig(p, `kind = "push"`, fmt.Sprintf("pattern = %q", testBranch(t)), fmt.Sprintf("groups = [%q]", group)),
				ExpectError: regexp.MustCompile(`needs\s+to\s+have\s+write\s+or\s+admin\s+access\s+to\s+the\s+repository`),
			},
		},
	})
}

func TestBranchRestriction_FailsAtOnceForAnAccountBitbucketDoesNotKnow(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	unknown := "{00000000-0000-4000-8000-000000000999}"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.restrictionConfig(p, `kind = "push"`, `pattern = "main"`, fmt.Sprintf("users = [%q]", unknown)),
				ExpectError: regexp.MustCompile(`user\s+not\s+found`),
			},
		},
	})

	// A 404 for the repository is sent again; one for an account is not.
	creates := 0
	for _, request := range b.fake.Requests() {
		if request.Method == http.MethodPost && strings.HasSuffix(request.Path, "/branch-restrictions") {
			creates++
		}
	}

	assert.Equal(t, 1, creates, "the creates sent")
}

func TestBranchRestriction_ShowsAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	pattern := testBranch(t)
	config := b.restrictionConfig(p, `kind = "require_commits_behind"`, fmt.Sprintf("pattern = %q", pattern), "value = 0")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					id := b.restrictionID(t, p, "require_commits_behind", pattern)
					_, err := b.client.BranchRestrictions.Update(t.Context(), b.workspace, p.repository, id, models.BranchRestrictionRequest{
						BranchMatchKind: models.BranchMatchKindGlob,
						Kind:            "require_commits_behind",
						Pattern:         pattern,
						Value:           new(250),
					})
					require.NoError(t, err)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(restrictionAddress, plancheck.ResourceActionUpdate)},
				},
			},
			{
				PreConfig: func() {
					id := b.restrictionID(t, p, "require_commits_behind", pattern)
					require.NoError(t, b.client.BranchRestrictions.Delete(t.Context(), b.workspace, p.repository, id))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(restrictionAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestBranchRestriction_NamesTheImportIDOfARestrictionBitbucketHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	pattern := testBranch(t)
	id := b.restrictOutside(t, p.repository, models.BranchRestrictionRequest{
		BranchMatchKind: models.BranchMatchKindGlob,
		Kind:            "delete",
		Pattern:         pattern,
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.restrictionConfig(p, `kind = "delete"`, fmt.Sprintf("pattern = %q", pattern)),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)already has the branch restriction.*terraform\s+import\s+'bitbucket_branch_restriction.<name>'\s+'%s/%s/%d'`, b.workspace, p.repository, id)),
			},
		},
	})
}

func TestBranchRestriction_PassesOnBitbucketsRefusalOfAPremiumKind(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.restrictionConfig(p, `kind = "enforce_merge_checks"`, fmt.Sprintf("pattern = %q", testBranch(t))),
				ExpectError: regexp.MustCompile(`premium\s+merge\s+checks\s+cannot\s+be\s+enabled\s+without\s+a\s+premium\s+plan`),
			},
		},
	})
}

func TestBranchRestriction_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	cases := []struct {
		name      string
		arguments []string
		expected  string
	}{
		{
			name:      "a valued kind without a value",
			arguments: []string{`kind = "require_approvals_to_merge"`, `pattern = "main"`},
			expected:  `require_approvals_to_merge\s+takes\s+a\s+value`,
		},
		{
			name:      "an approval count of 0",
			arguments: []string{`kind = "require_approvals_to_merge"`, `pattern = "main"`, "value = 0"},
			expected:  `from\s+1\s+to\s+1000`,
		},
		{
			name:      "more commits behind than Bitbucket takes",
			arguments: []string{`kind = "require_commits_behind"`, `pattern = "main"`, "value = 251"},
			expected:  `from\s+0\s+to\s+250`,
		},
		{
			name:      "a value on a kind that takes none",
			arguments: []string{`kind = "delete"`, `pattern = "main"`, "value = 1"},
			expected:  `delete\s+takes\s+no\s+value`,
		},
		{
			name:      "users on a kind that excepts nobody",
			arguments: []string{`kind = "delete"`, `pattern = "main"`, `users = ["{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"]`},
			expected:  `only\s+on\s+push\s+and\s+restrict_merges`,
		},
		{
			name:      "groups on a kind that excepts nobody",
			arguments: []string{`kind = "delete"`, `pattern = "main"`, `groups = ["developers"]`},
			expected:  `groups\s+only\s+on\s+push\s+and\s+restrict_merges`,
		},
		{
			name:      "pipelines on a kind other than push",
			arguments: []string{`kind = "restrict_merges"`, `pattern = "main"`, `pipelines_source_branches = ["main"]`},
			expected:  `only\s+on\s+push,`,
		},
		{
			name:      "a user by another identifier than its UUID",
			arguments: []string{`kind = "push"`, `pattern = "main"`, `users = ["557058:0b9e1b2d"]`},
			expected:  `UUID\s+in\s+braces`,
		},
		{
			name:      "an empty pipelines branch",
			arguments: []string{`kind = "push"`, `pattern = "main"`, `pipelines_source_branches = [""]`},
			expected:  `it\s+is\s+empty`,
		},
		{
			name:      "a pattern as a pipelines branch",
			arguments: []string{`kind = "push"`, `pattern = "main"`, `pipelines_source_branches = ["release/*"]`},
			expected:  `which\s+git\s+refuses`,
		},
		{
			name:      "a glob without a pattern",
			arguments: []string{`kind = "delete"`},
			expected:  `pattern`,
		},
		{
			name:      "a branch type with a glob",
			arguments: []string{`kind = "delete"`, `pattern = "main"`, `branch_type = "feature"`},
			expected:  `branch_type\s+only\s+with`,
		},
		{
			name:      "a pattern with a branch type",
			arguments: []string{`kind = "delete"`, `branch_match_kind = "branching_model"`, `branch_type = "feature"`, `pattern = "main"`},
			expected:  `by\s+branch_type:\s+leave\s+pattern\s+out`,
		},
		{
			name:      "a branching model match without a branch type",
			arguments: []string{`kind = "delete"`, `branch_match_kind = "branching_model"`},
			expected:  `branch_type`,
		},
		{
			name:      "a pattern with spaces around it",
			arguments: []string{`kind = "delete"`, `pattern = " main"`},
			expected:  `spaces\s+around`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.restrictionConfig(p, testCase.arguments...),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(testCase.expected),
					},
				},
			})
		})
	}
}

// groupRestrictionConfig is the parents' repository as a repository of the test's own, the test group's
// write permission on it when granted, and a restrict_merges restriction on main with arguments.
func (b *backend) groupRestrictionConfig(p parents, group string, granted bool, arguments ...string) string {
	config := b.ownRepositoryConfig(p, p.repository)
	if granted {
		config += resourceBlock("bitbucket_repository_group_permission",
			fmt.Sprintf("workspace = %q", b.workspace),
			"repository = bitbucket_repository.test.slug",
			fmt.Sprintf("group_slug = %q", group),
			`permission = "write"`,
		)
	}

	return config + resourceBlock("bitbucket_branch_restriction", slices.Concat([]string{
		fmt.Sprintf("workspace = %q", b.workspace),
		"repository = bitbucket_repository.test.slug",
		`kind = "restrict_merges"`,
		`pattern = "main"`,
	}, arguments)...)
}

// exceptsGroups checks that a restriction excepts the groups with slugs, and no other.
func exceptsGroups(slugs ...string) func(*models.BranchRestriction) error {
	return func(restriction *models.BranchRestriction) error {
		held := make([]string, 0, len(restriction.Groups))
		for _, group := range restriction.Groups {
			held = append(held, group.Slug)
		}
		slices.Sort(held)

		return expect(slices.Equal(held, slices.Sorted(slices.Values(slugs))), fmt.Sprintf("the groups %v, not %v", slugs, held))
	}
}

// restrictionConfig is the test branch restriction in the parents' repository, with arguments.
func (b *backend) restrictionConfig(p parents, arguments ...string) string {
	return b.repositoryResource(p, "bitbucket_branch_restriction", arguments...)
}

// restrictionHolds checks the test restriction Bitbucket holds, by the id in the state, waiting while
// it shows an older one.
func (b *backend) restrictionHolds(t *testing.T, p parents, check func(*models.BranchRestriction) error) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		id, err := strconv.Atoi(state.RootModule().Resources[restrictionAddress].Primary.Attributes["id"])
		if err != nil {
			return err
		}

		return eventually(func(ctx context.Context) error {
			restriction, err := b.client.BranchRestrictions.Get(ctx, b.workspace, p.repository, id)
			if err != nil {
				return err
			}

			return check(restriction)
		})(state)
	}
}

// restrictionsGone checks that the parents' repository holds no restriction on pattern.
func (b *backend) restrictionsGone(p parents, pattern string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		restrictions, err := b.client.BranchRestrictions.List(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		if slices.ContainsFunc(restrictions, func(r models.BranchRestriction) bool { return r.Pattern == pattern }) {
			return fmt.Errorf("a restriction on %s is still there", pattern)
		}

		return nil
	})
}

// restrictionID returns the id of the parents' restriction of kind on pattern.
func (b *backend) restrictionID(t *testing.T, p parents, kind, pattern string) int {
	t.Helper()

	restrictions, err := b.client.BranchRestrictions.List(t.Context(), b.workspace, p.repository)
	require.NoError(t, err)

	i := slices.IndexFunc(restrictions, func(r models.BranchRestriction) bool { return r.Kind == kind && r.Pattern == pattern })
	require.GreaterOrEqual(t, i, 0, "no %s restriction on %s", kind, pattern)

	return restrictions[i].ID
}

// testAccount returns the UUID of the account the tests run as: the author of the parents' first commit.
func (b *backend) testAccount(t *testing.T, p parents) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return fakebitbucket.User().UUID
	}

	commits, err := b.client.Commits.List(t.Context(), b.workspace, p.repository, b.mainBranch(t, p.repository), nil)
	require.NoError(t, err)
	require.NotEmpty(t, commits)
	require.NotNil(t, commits[len(commits)-1].Author.User, "the first commit names no account")

	return commits[len(commits)-1].Author.User.UUID
}
