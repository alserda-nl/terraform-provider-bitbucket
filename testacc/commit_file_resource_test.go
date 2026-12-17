package testacc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// commitFileAddress is the test file's address in the configuration.
const commitFileAddress = "bitbucket_commit_file.test"

func TestCommitFile_IsCommittedChangedImportedAndLeftOnDestroy(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	branch := testBranch(t)
	var sha string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.fileHolds(t, p.repository, branch, "docs/notes.md", "second\n"),
		Steps: []resource.TestStep{
			{
				Config: b.commitFileConfig(p, branch, "docs/notes.md", "first\n", `commit_message = "add the notes"`, `commit_author = "Terraform <terraform@example.org>"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(commitFileAddress, "commit_sha", regexp.MustCompile(`^[0-9a-f]{40}$`)),
					keptIn(commitFileAddress, "commit_sha", &sha),
					b.fileHolds(t, p.repository, branch, "docs/notes.md", "first\n"),
					b.branchHeadIs(t, p.repository, branch, &sha),
					b.headCommitIs(p.repository, branch, func(head *models.Commit) error {
						return errors.Join(
							expect(head.Message == "add the notes\n", fmt.Sprintf("the message, not %q", head.Message)),
							expect(head.Author.Raw == "Terraform <terraform@example.org>", "the configured author"),
						)
					}),
				),
			},
			{
				// A new content is a new commit.
				Config: b.commitFileConfig(p, branch, "docs/notes.md", "second\n", `commit_message = "change the notes"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(commitFileAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					shaChanged(commitFileAddress, &sha),
					b.fileHolds(t, p.repository, branch, "docs/notes.md", "second\n"),
					b.branchHeadIs(t, p.repository, branch, &sha),
					b.headCommitIs(p.repository, branch, func(head *models.Commit) error {
						return expect(head.Message == "change the notes\n", fmt.Sprintf("the message, not %q", head.Message))
					}),
				),
			},
			{
				// A new message alone commits nothing.
				Config: b.commitFileConfig(p, branch, "docs/notes.md", "second\n", `commit_message = "another message"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(commitFileAddress, "commit_sha", &sha),
					b.branchHeadIs(t, p.repository, branch, &sha),
				),
			},
			{
				ResourceName:                         commitFileAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "path",
				ImportStateVerifyIgnore:              []string{"commit_message", "commit_sha"},
				ImportStateId:                        b.workspace + "/" + p.repository + "/" + branch + "/docs/notes.md",
			},
		},
	})
}

func TestCommitFile_ShowsAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	branch := testBranch(t)
	config := b.commitFileConfig(p, branch, "outside.txt", "as configured\n")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					b.commitOutside(t, p.repository, branch, "outside.txt", "changed outside\n")
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(commitFileAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.fileHolds(t, p.repository, branch, "outside.txt", "as configured\n"),
			},
			{
				// A branch deleted outside Terraform takes the file with it.
				PreConfig: func() {
					b.deleteBranchOutside(t, p.repository, branch)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(commitFileAddress, plancheck.ResourceActionCreate)},
				},
				Check: b.fileHolds(t, p.repository, branch, "outside.txt", "as configured\n"),
			},
		},
	})
}

func TestCommitFile_ShowsAFileReplacedOutsideTerraformByOneThatIsNotUTF8(t *testing.T) {
	t.Parallel()
	// Only the fake: a commit through Bitbucket's API replaces each byte that is not UTF-8.
	b := newFake(t)
	p := b.parents(t)
	branch := testBranch(t)
	config := b.commitFileConfig(p, branch, "binary.txt", "as configured\n")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					b.fake.SeedCommit(p.seeded, models.CommitFiles{
						Branch: branch,
						Files:  map[string]string{"binary.txt": "\xff\xfe not text\n"},
					})
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(commitFileAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.fileHolds(t, p.repository, branch, "binary.txt", "as configured\n"),
			},
		},
	})
}

func TestCommitFile_IsRefusedByAPushRestrictionUntilItExceptsTheAccount(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	branch := testBranch(t)
	b.commitOutside(t, p.repository, branch, testReadme, testReadmeContent)
	restricted := func(arguments ...string) string {
		return b.providerBlock(noWaitsAgainstTheFake(b)...) +
			resourceBlock("bitbucket_branch_restriction", slices.Concat([]string{
				fmt.Sprintf("workspace = %q", b.workspace),
				fmt.Sprintf("repository = %q", p.repository),
				`kind = "push"`,
				fmt.Sprintf("pattern = %q", branch),
			}, arguments)...) +
			resourceBlock("bitbucket_commit_file",
				fmt.Sprintf("workspace = %q", b.workspace),
				fmt.Sprintf("repository = %q", p.repository),
				fmt.Sprintf("branch = %q", branch),
				`path = "restricted.txt"`,
				`content = "pushed\n"`,
				"depends_on = [bitbucket_branch_restriction.test]",
			)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      restricted(),
				ExpectError: wrappedMessage("Push access has been disabled for branch"),
			},
			{
				// The depends_on has the apply except the account before it commits.
				Config: restricted(fmt.Sprintf("users = [%q]", b.testAccount(t, p))),
				Check:  b.fileHolds(t, p.repository, branch, "restricted.txt", "pushed\n"),
			},
		},
	})
}

func TestCommitFile_ReadsAFileOnABranchWhoseNameHoldsASlash(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	branch := "feature/" + testBranch(t)
	config := b.commitFileConfig(p, branch, "deploy/values.yaml", "replicas: 1\n")
	var sha string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  b.fileHolds(t, p.repository, branch, "deploy/values.yaml", "replicas: 1\n"),
			},
			{
				PreConfig: func() {
					b.commitOutside(t, p.repository, branch, "deploy/values.yaml", "replicas: 3\n")
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(commitFileAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					b.fileHolds(t, p.repository, branch, "deploy/values.yaml", "replicas: 1\n"),
					keptIn(commitFileAddress, "commit_sha", &sha),
				),
			},
			{
				// A new message alone commits nothing here too, where the read cannot ask whether the file changed.
				Config: b.commitFileConfig(p, branch, "deploy/values.yaml", "replicas: 1\n", `commit_message = "another message"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(commitFileAddress, "commit_sha", &sha),
					b.branchHeadIs(t, p.repository, branch, &sha),
				),
			},
			{
				// The import finds where the branch's name ends and the path starts.
				ResourceName:                         commitFileAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "path",
				ImportStateVerifyIgnore:              []string{"commit_message", "commit_sha"},
				ImportStateId:                        b.workspace + "/" + p.repository + "/" + branch + "/deploy/values.yaml",
			},
		},
	})
}

func TestCommitFile_NamesTheImportIDOfAFileTheBranchHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	mainBranch := b.mainBranch(t, p.repository)
	importID := regexp.QuoteMeta(fmt.Sprintf("'%s/%s/%s/%s'", b.workspace, p.repository, mainBranch, testReadme))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.commitFileConfig(p, mainBranch, testReadme, "# Taken over\n"),
				ExpectError: regexp.MustCompile(`(?s)Bitbucket already has the file README\.md.*terraform import\s+'bitbucket_commit_file.<name>'\s+` + importID),
			},
		},
	})
}

func TestCommitFile_SaysWhatAnImportIDNamesThatBitbucketDoesNotHave(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	mainBranch := b.mainBranch(t, p.repository)
	config := b.commitFileConfig(p, mainBranch, "docs/imported.md", "# Imported\n")

	cases := []struct {
		name     string
		importID string
		expected string
	}{
		{
			name:     "a branch the repository does not have",
			importID: b.workspace + "/" + p.repository + "/no-such-branch/docs/imported.md",
			expected: `has\s+no\s+branch\s+that\s+the\s+start\s+of\s+no-such-branch/docs/imported\.md\s+names`,
		},
		{
			name:     "a repository the workspace does not have",
			importID: b.workspace + "/no-such-repository/" + mainBranch + "/docs/imported.md",
			expected: `has\s+no\s+repository\s+no-such-repository`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:        config,
						ResourceName:  commitFileAddress,
						ImportState:   true,
						ImportStateId: testCase.importID,
						ExpectError:   regexp.MustCompile(testCase.expected),
					},
				},
			})
		})
	}
}

func TestCommitFile_CommitsSeveralFilesToABranchThatExistsInOneApply(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.slowCommits()
	p := b.parents(t)
	branch := testBranch(t)

	first, firstChecks := b.filesOnBranches(t, p, []string{branch}, 1)
	all, allChecks := b.filesOnBranches(t, p, []string{branch}, 5)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: first,
				Check:  resource.ComposeAggregateTestCheckFunc(firstChecks...),
			},
			{
				// Four more files at once, on the branch the first one made.
				Config: all,
				Check:  resource.ComposeAggregateTestCheckFunc(allChecks...),
			},
		},
	})
}

func TestCommitFile_CommitsSeveralFilesToANewBranchInOneApply(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.slowCommits()
	p := b.parents(t)

	config, checks := b.filesOnBranches(t, p, []string{testBranch(t)}, 5)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.ComposeAggregateTestCheckFunc(checks...),
			},
		},
	})
}

func TestCommitFile_CommitsToSeveralBranchesOfOneRepositoryInOneApply(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	b.slowCommits()
	p := b.parents(t)

	branches := make([]string, 0, 5)
	for n := range 5 {
		branches = append(branches, fmt.Sprintf("%s-%d", testBranch(t), n))
	}
	config, checks := b.filesOnBranches(t, p, branches, 1)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.ComposeAggregateTestCheckFunc(checks...),
			},
		},
	})
}

// slowCommits makes the fake's commits take time, during which it refuses another commit to the branch
// with a 500, as Bitbucket does.
func (b *backend) slowCommits() {
	if !b.againstTestWorkspace() {
		b.fake.SlowCommits(100 * time.Millisecond)
	}
}

// filesOnBranches returns a configuration that commits files files to each of branches in the parents'
// repository, docs/0.md and up, and the checks that each holds its content.
func (b *backend) filesOnBranches(t *testing.T, p parents, branches []string, files int) (string, []resource.TestCheckFunc) {
	config := b.providerBlock(noWaitsAgainstTheFake(b)...)
	checks := make([]resource.TestCheckFunc, 0, files*len(branches))
	for i, branch := range branches {
		for n := range files {
			path, content := fmt.Sprintf("docs/%d.md", n), fmt.Sprintf("file %d\n", n)
			config += namedResourceBlock("bitbucket_commit_file", fmt.Sprintf("file%d_%d", i, n),
				fmt.Sprintf("workspace = %q", b.workspace),
				fmt.Sprintf("repository = %q", p.repository),
				fmt.Sprintf("branch = %q", branch),
				fmt.Sprintf("path = %q", path),
				fmt.Sprintf("content = %q", content),
			)
			checks = append(checks, b.fileHolds(t, p.repository, branch, path, content))
		}
	}

	return config, checks
}

func TestCommitFile_RefusesAtPlanTimeWhatBitbucketWouldRefuseOrMove(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	cases := []struct {
		name     string
		path     string
		argument string
		expected string
	}{
		{
			name:     "a path ending in a slash",
			path:     "docs/",
			expected: `ends in a slash`,
		},
		{
			name:     "a path starting with a slash",
			path:     "/docs/notes.md",
			expected: `starts with a slash`,
		},
		{
			name:     "a path with an empty part",
			path:     "docs//notes.md",
			expected: `two slashes in a row`,
		},
		{
			name:     "a path climbing out of a directory",
			path:     "docs/../notes.md",
			expected: `a \. or \.\. part`,
		},
		{
			name:     "an author without an email",
			path:     "notes.md",
			argument: `commit_author = "Terraform"`,
			expected: `Name <email>`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			arguments := []string{}
			if testCase.argument != "" {
				arguments = append(arguments, testCase.argument)
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.commitFileConfig(p, "main", testCase.path, "x", arguments...),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(testCase.expected),
					},
				},
			})
		})
	}
}

// commitFileConfig is the test file at path on branch of the parents' repository, holding content.
func (b *backend) commitFileConfig(p parents, branch, path, content string, arguments ...string) string {
	return b.repositoryResource(p, "bitbucket_commit_file", slices.Concat([]string{
		fmt.Sprintf("branch = %q", branch),
		fmt.Sprintf("path = %q", path),
		fmt.Sprintf("content = %q", content),
	}, arguments)...)
}

// repositoryResource is a provider block that reads again at once against the fake, and a resource of
// resourceType, named test, in the parents' repository, with arguments after the two.
func (b *backend) repositoryResource(p parents, resourceType string, arguments ...string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) + resourceBlock(resourceType, slices.Concat([]string{
		fmt.Sprintf("workspace = %q", b.workspace),
		fmt.Sprintf("repository = %q", p.repository),
	}, arguments)...)
}

// noWaitsAgainstTheFake returns the provider block's verify that reads again at once against the fake,
// and nothing against the test workspace, which needs the waits.
func noWaitsAgainstTheFake(b *backend) []string {
	if b.againstTestWorkspace() {
		return nil
	}

	return []string{noWaits}
}

// testBranch returns a branch no other test of the run uses: the test's key, in lower case with dashes.
func testBranch(t *testing.T) string {
	t.Helper()

	return strings.ToLower(strings.ReplaceAll(testKey(t), "_", "-"))
}

// readFile reads the file at path on branch, through the branch's head commit as a provider must
// for a branch whose name holds a slash.
func (b *backend) readFile(ctx context.Context, repository, branch, path string) (string, error) {
	head, err := b.client.Refs.GetBranch(ctx, b.workspace, repository, branch)
	if err != nil {
		return "", err
	}

	file, err := b.client.Source.GetFile(ctx, b.workspace, repository, head.Target.Hash, path, "")
	if err != nil {
		return "", err
	}

	return string(file.Content), nil
}

// fileHolds checks that the file at path on branch holds content, waiting while Bitbucket shows an
// older commit or none.
func (b *backend) fileHolds(t *testing.T, repository, branch, path, content string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		held, err := b.readFile(ctx, repository, branch, path)
		if err != nil {
			return err
		}

		if held != content {
			return fmt.Errorf("%s on %s holds %q, not %q", path, branch, held, content)
		}

		return nil
	})
}

// branchHeadIs checks that branch's head commit is sha, so no other commit was made.
func (b *backend) branchHeadIs(t *testing.T, repository, branch string, sha *string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		head, err := b.client.Refs.GetBranch(ctx, b.workspace, repository, branch)
		if err != nil {
			return err
		}

		if head.Target.Hash != *sha {
			return fmt.Errorf("%s is at %s, not %s", branch, head.Target.Hash, *sha)
		}

		return nil
	})
}

// headCommitIs runs check on the head commit of branch, waiting while it fails.
func (b *backend) headCommitIs(repository, branch string, check func(*models.Commit) error) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		held, err := b.client.Refs.GetBranch(ctx, b.workspace, repository, branch)
		if err != nil {
			return err
		}

		return check(held.Target)
	})
}

// shaChanged checks that the address's commit_sha is not the one sha holds, and keeps the new one in it.
func shaChanged(address string, sha *string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		resource, found := state.RootModule().Resources[address]
		if !found {
			return fmt.Errorf("%s is not in the state", address)
		}

		changed := resource.Primary.Attributes["commit_sha"]
		if changed == *sha {
			return fmt.Errorf("%s's commit_sha is still %s", address, changed)
		}
		*sha = changed

		return nil
	}
}

// commitOutside commits content to path on branch without Terraform.
func (b *backend) commitOutside(t *testing.T, repository, branch, path, content string) {
	t.Helper()

	_, err := b.client.Source.CommitFiles(t.Context(), b.workspace, repository, models.CommitFiles{
		Branch: branch,
		Files:  map[string]string{path: content},
	})
	require.NoError(t, err)
	untilShown(t, func(ctx context.Context) error {
		held, err := b.readFile(ctx, repository, branch, path)
		if err == nil && held != content {
			return fmt.Errorf("%w: %s on %s does not hold the commit yet", client.ErrNotFound, path, branch)
		}

		return err
	})
}

// deleteBranchOutside deletes branch without Terraform, and waits until Bitbucket no longer shows it.
func (b *backend) deleteBranchOutside(t *testing.T, repository, branch string) {
	t.Helper()

	require.NoError(t, b.client.Refs.DeleteBranch(t.Context(), b.workspace, repository, branch))
	require.NoError(t, untilNoError(t.Context(), func(ctx context.Context) error {
		return b.branchNotShown(ctx, repository, branch)
	}))
}

// mainBranch returns the name of the repository's main branch.
func (b *backend) mainBranch(t *testing.T, repository string) string {
	t.Helper()

	held, err := b.client.Repositories.Get(t.Context(), b.workspace, repository)
	require.NoError(t, err)

	return held.MainBranch.Name
}
