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

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// branchAddress is the test branch's address in the configuration.
const branchAddress = "bitbucket_branch.test"

func TestBranch_IsCreatedAtTheMainBranchImportedAndDestroyed(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	branch := testBranch(t)
	mainBranch := b.mainBranch(t, p.repository)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.branchGone(t, p.repository, branch),
		Steps: []resource.TestStep{
			{
				Config: b.branchConfig(p, branch),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(branchAddress, "target"),
					resource.TestMatchResourceAttr(branchAddress, "head", regexp.MustCompile(`^[0-9a-f]{40}$`)),
					resource.TestCheckResourceAttrSet(branchAddress, "default_merge_strategy"),
					b.branchIsAtTheHeadOf(t, p.repository, branch, mainBranch),
				),
			},
			{
				ResourceName:                         branchAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateId:                        b.workspace + "/" + p.repository + "/" + branch,
			},
		},
	})
}

func TestBranch_IsMadeAtItsTargetAndNeverComparesIt(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	source := testBranch(t) + "-source"
	branch := "release/" + testBranch(t)
	b.commitOutside(t, p.repository, source, "source.txt", "made on the source branch\n")
	config := b.branchConfig(p, branch, fmt.Sprintf("target = %q", source))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  b.branchIsAtTheHeadOf(t, p.repository, branch, source),
			},
			{
				// A commit moves the branch's head, and the plan stays empty.
				PreConfig: func() {
					b.commitOutside(t, p.repository, branch, "later.txt", "a later commit\n")
				},
				Config:   config,
				PlanOnly: true,
			},
			{
				// A changed target changes nothing in Bitbucket: the branch stays where it is.
				Config: b.branchConfig(p, branch, fmt.Sprintf("target = %q", b.mainBranch(t, p.repository))),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(branchAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.fileHolds(t, p.repository, branch, "later.txt", "a later commit\n"),
			},
			{
				// The main branch lacks the branch's commits, so the destroy keeps the branch.
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Cannot delete branch release/.*lacks\s+2\s+of\s+its\s+commits`),
			},
			{
				// Deleted outside Terraform, it is made again at the main branch, and the destroy deletes it.
				PreConfig: func() {
					b.deleteBranchOutside(t, p.repository, branch)
				},
				Config: b.branchConfig(p, branch, fmt.Sprintf("target = %q", b.mainBranch(t, p.repository))),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(branchAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestBranch_SaysARestrictionMayProtectABranchItCannotDelete(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	branch := testBranch(t)
	config := b.branchConfig(p, branch)
	var restriction int

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					restriction = b.restrictOutside(t, p.repository, models.BranchRestrictionRequest{
						BranchMatchKind: models.BranchMatchKindGlob,
						Kind:            "delete",
						Pattern:         branch,
					})
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Cannot delete branch .*a\s+branch\s+restriction\s+of\s+the\s+kind\s+delete`),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.BranchRestrictions.Delete(t.Context(), b.workspace, p.repository, restriction))
				},
				Config: config,
			},
		},
	})
}

func TestBranch_NamesTheImportIDOfABranchTheRepositoryHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	branch := testBranch(t)
	b.commitOutside(t, p.repository, branch, "taken.txt", "the branch exists\n")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.branchConfig(p, branch),
				ExpectError: regexp.MustCompile(fmt.Sprintf(
					`(?s)Bitbucket already has the branch %s.*terraform import\s+'bitbucket_branch.<name>'\s+'%s'`,
					branch,
					regexp.QuoteMeta(b.workspace+"/"+p.repository+"/"+branch),
				)),
			},
		},
	})
}

func TestBranch_ShowsABranchDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	branch := testBranch(t)
	config := b.branchConfig(p, branch)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					b.deleteBranchOutside(t, p.repository, branch)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(branchAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestBranch_RefusesAtPlanTimeANameBitbucketRefuses(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	cases := []struct {
		name     string
		branch   string
		expected string
	}{
		{
			name:     "a space",
			branch:   "my branch",
			expected: `a space`,
		},
		{
			name:     "a character git refuses",
			branch:   "a:b",
			expected: `a space or any of`,
		},
		{
			name:     "two dots in a row",
			branch:   "a..b",
			expected: `two dots in a row`,
		},
		{
			name:     "a control character",
			branch:   "a\tb",
			expected: `a control character`,
		},
		{
			name:     "@{",
			branch:   "a@{b",
			expected: `holds @\{`,
		},
		{
			name:     "a trailing slash",
			branch:   "feature/",
			expected: `ends in a slash`,
		},
		{
			name:     "two slashes in a row",
			branch:   "feature//x",
			expected: `two\s+slashes\s+in\s+a\s+row`,
		},
		{
			name:     "a leading slash",
			branch:   "/x",
			expected: `starts\s+with\s+one`,
		},
		{
			name:     "a trailing dot",
			branch:   "release.",
			expected: `ends in a dot`,
		},
		{
			name:     "a part starting with a dot",
			branch:   "feature/.hidden",
			expected: `a part that starts with a dot`,
		},
		{
			name:     "a part ending in .lock",
			branch:   "feature.lock/x",
			expected: `a part that ends in \.lock`,
		},
		{
			name:     "a leading dash",
			branch:   "-x",
			expected: `starts with a dash`,
		},
		{
			name:     "HEAD",
			branch:   "HEAD",
			expected: `is HEAD`,
		},
		{
			name:     "a name too long",
			branch:   strings.Repeat("b", 245),
			expected: `has\s+245\s+characters,\s+and\s+Bitbucket\s+makes\s+branches\s+of\s+at\s+most\s+244`,
		},
		{
			name:     "a part too long",
			branch:   strings.Repeat("é", 128) + "/x",
			expected: `part\s+of\s+256\s+bytes`,
		},
		{
			name:     "a last part too long",
			branch:   strings.Repeat("é", 126),
			expected: `ends\s+in\s+a\s+part\s+of\s+252\s+bytes`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.branchConfig(p, testCase.branch),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(testCase.expected),
					},
				},
			})
		})
	}
}

func TestRepositoryObjects_SayWhenTheirRepositoryNeverShows(t *testing.T) {
	t.Parallel()
	missing := parents{repository: "nosuchrepository"}

	cases := []struct {
		name   string
		config func(b *backend) string
		// method and path are the resource's first call, which goes out again while Bitbucket answers 404.
		method string
		path   string
	}{
		{
			name: "a commit file",
			config: func(b *backend) string {
				return b.commitFileConfig(missing, "main", "README.md", "x")
			},
			method: http.MethodPost,
			path:   "/2.0/repositories/acme/nosuchrepository/src",
		},
		{
			name: "a branch",
			config: func(b *backend) string {
				return b.branchConfig(missing, "feature")
			},
			method: http.MethodGet,
			path:   "/2.0/repositories/acme/nosuchrepository",
		},
		{
			name: "a branching model",
			config: func(b *backend) string {
				return b.repositoryResource(missing, "bitbucket_repository_branching_model")
			},
			method: http.MethodPut,
			path:   "/2.0/repositories/acme/nosuchrepository/override-settings",
		},
		{
			name: "a branch restriction",
			config: func(b *backend) string {
				return b.restrictionConfig(missing, `kind = "delete"`, `pattern = "main"`)
			},
			method: http.MethodPost,
			path:   "/2.0/repositories/acme/nosuchrepository/branch-restrictions",
		},
		{
			name: "a pipeline schedule",
			config: func(b *backend) string {
				return b.scheduleConfig(missing, "nightly", "enabled = true", fmt.Sprintf("cron_pattern = %q", hourly))
			},
			method: http.MethodPost,
			path:   "/2.0/repositories/acme/nosuchrepository/pipelines_config/schedules",
		},
		{
			name: "a deploy key",
			config: func(b *backend) string {
				return b.deployKeyConfig(missing, fakebitbucket.NewEd25519Key())
			},
			method: http.MethodPost,
			path:   "/2.0/repositories/acme/nosuchrepository/deploy-keys",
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
						Config: testCase.config(b),
						ExpectError: wrappedMessage("Bitbucket does not find the workspace acme, repository nosuchrepository, which " +
							"does not exist or does not show yet"),
					},
				},
			})

			calls := 0
			for _, request := range b.fake.Requests() {
				if request.Method == testCase.method && request.Path == testCase.path {
					calls++
				}
			}

			assert.Greater(t, calls, 1, "the first call goes out again")
		})
	}
}

// branchConfig is the test branch called name in the parents' repository.
func (b *backend) branchConfig(p parents, name string, arguments ...string) string {
	return b.repositoryResource(p, "bitbucket_branch", slices.Concat([]string{fmt.Sprintf("name = %q", name)}, arguments)...)
}

// branchIsAtTheHeadOf checks that branch is at the head commit of another branch.
func (b *backend) branchIsAtTheHeadOf(t *testing.T, repository, branch, other string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		made, err := b.client.Refs.GetBranch(ctx, b.workspace, repository, branch)
		if err != nil {
			return err
		}

		head, err := b.client.Refs.GetBranch(ctx, b.workspace, repository, other)
		if err != nil {
			return err
		}

		if made.Target.Hash != head.Target.Hash {
			return fmt.Errorf("%s is at %s, not at %s's head %s", branch, made.Target.Hash, other, head.Target.Hash)
		}

		return nil
	})
}

// branchGone checks that Bitbucket no longer has branch, waiting while it still shows it.
func (b *backend) branchGone(t *testing.T, repository, branch string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		return b.branchNotShown(ctx, repository, branch)
	})
}

// branchNotShown returns nil when Bitbucket answers that branch does not exist, and an error otherwise.
func (b *backend) branchNotShown(ctx context.Context, repository, branch string) error {
	_, err := b.client.Refs.GetBranch(ctx, b.workspace, repository, branch)
	if errors.Is(err, client.ErrNotFound) {
		return nil
	}

	return fmt.Errorf("%s still shows: %v", branch, err)
}

// restrictOutside makes a branch restriction without Terraform and returns its id, removing it when
// the test ends if it is still there.
func (b *backend) restrictOutside(t *testing.T, repository string, restriction models.BranchRestrictionRequest) int {
	t.Helper()

	made, err := b.client.BranchRestrictions.Create(t.Context(), b.workspace, repository, restriction)
	require.NoError(t, err)
	t.Cleanup(func() {
		err := b.client.BranchRestrictions.Delete(context.Background(), b.workspace, repository, made.ID)
		if err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing branch restriction %d: %v", made.ID, err)
		}
	})
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.BranchRestrictions.Get(ctx, b.workspace, repository, made.ID)
		return err
	})

	return made.ID
}
