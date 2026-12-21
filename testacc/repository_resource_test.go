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
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// repositoryAddress is the test repository's address in the configuration.
const repositoryAddress = "bitbucket_repository.test"

func TestRepository_IsCreatedRenamedImportedAndDestroyed(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	var uuid string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.repositoryGone(t, "tfacc-renamed"),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryConfig(p,
					`name              = "TFACC Rename"`,
					`description       = "first"`,
					`website           = "https://example.com"`,
					`language          = "go"`,
					`pipelines_enabled = true`,
				),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "slug", "tfacc-rename"),
					resource.TestCheckResourceAttr(repositoryAddress, "project_key", p.projectKey),
					resource.TestCheckResourceAttr(repositoryAddress, "is_private", "true"),
					resource.TestCheckResourceAttr(repositoryAddress, "fork_policy", "allow_forks"),
					resource.TestCheckResourceAttr(repositoryAddress, "scm", "git"),
					resource.TestCheckResourceAttr(repositoryAddress, "inherit_branching_model", "true"),
					resource.TestCheckResourceAttr(repositoryAddress, "inherit_default_merge_strategy", "true"),
					resource.TestMatchResourceAttr(repositoryAddress, "uuid", regexp.MustCompile(`^\{[0-9a-f-]{36}\}$`)),
					resource.TestMatchResourceAttr(repositoryAddress, "clone_https", regexp.MustCompile(`tfacc-rename\.git$`)),
					resource.TestMatchResourceAttr(repositoryAddress, "clone_ssh", regexp.MustCompile(`tfacc-rename\.git$`)),
					resource.TestCheckResourceAttr(repositoryAddress, "enforced_signed_commits", "false"),
					keptIn(repositoryAddress, "uuid", &uuid),
					b.repositoryHolds(t, "tfacc-rename", func(read repositoryState) error {
						return expect(read.repository.Name == "TFACC Rename" && read.repository.Description == "first" &&
							read.repository.Website == "https://example.com" && read.repository.Language == "go" && read.pipelines,
							"name, description, website, language and pipelines as configured")
					}),
				),
			},
			{
				// A new name moves the repository to its slug, and the old one no longer answers.
				Config: b.repositoryConfig(p,
					`name                    = "TFACC Renamed"`,
					`fork_policy             = "no_forks"`,
					`inherit_branching_model = false`,
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "slug", "tfacc-renamed"),
					resource.TestCheckResourceAttrPtr(repositoryAddress, "uuid", &uuid),
					resource.TestCheckResourceAttr(repositoryAddress, "description", ""),
					resource.TestCheckResourceAttr(repositoryAddress, "language", "go"),
					resource.TestMatchResourceAttr(repositoryAddress, "clone_https", regexp.MustCompile(`tfacc-renamed\.git$`)),
					b.repositoryHolds(t, "tfacc-renamed", func(read repositoryState) error {
						return expect(read.repository.Description == "" && read.repository.Website == "" && read.repository.ForkPolicy == "no_forks" &&
							!read.pipelines && !read.overrides.BranchingModel && read.overrides.DefaultMergeStrategy,
							"the description and website cleared, no forks, pipelines off and only the merge strategy inherited")
					}),
					b.repositoryGone(t, "tfacc-rename"),
				),
			},
			{
				ResourceName:                         repositoryAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateId:                        b.workspace + "/tfacc-renamed",
			},
			{
				ResourceName:                         repositoryAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateIdFunc: func(*terraform.State) (string, error) {
					return b.workspace + "/" + uuid, nil
				},
			},
		},
	})
}

func TestRepository_MovesToTheSlugItsNewNameMakes(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	// Dashes and spaces in a row, signs, and letters outside a to z.
	name := "TFACC -- Odd_Name.v2 & Ünïcode!"
	slug := models.RepositorySlug(name)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.repositoryGone(t, slug),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryConfig(p, `name = "TFACC Odd"`),
			},
			{
				Config: b.repositoryConfig(p, fmt.Sprintf("name = %q", name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "slug", slug),
					b.repositoryHolds(t, slug, func(read repositoryState) error {
						return expect(read.repository.Name == name, "the new name at its slug")
					}),
				),
			},
		},
	})
}

func TestRepository_RefusesASlugNoCallCanGiveIt(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryConfig(p, `name = "TFACC Slug Alone"`),
			},
			{
				Config:      b.repositoryConfig(p, `name = "TFACC Slug Alone"`, `slug = "tfacc-another-slug"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Cannot change the slug alone`),
			},
			{
				Config:      b.repositoryConfig(p, `name = "TFACC Slug Moved"`, `slug = "tfacc-slug-alone"`),
				PlanOnly:    true,
				ExpectError: wrappedMessage(`"TFACC Slug Moved" moves it to tfacc-slug-moved, not tfacc-slug-alone`),
			},
		},
	})
}

func TestRepository_TakesOnlyAMoveAtASlugItsNameDoesNotMake(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryConfig(p, `name = "TFACC Own Name"`, `slug = "tfacc-own-slug"`),
				Check:  resource.TestCheckResourceAttr(repositoryAddress, "slug", "tfacc-own-slug"),
			},
			{
				// Bitbucket refuses the update, though it leaves the unchanged name out.
				Config:      b.repositoryConfig(p, `name = "TFACC Own Name"`, `slug = "tfacc-own-slug"`, `description = "changed"`),
				ExpectError: wrappedMessage(`as "TFACC Own Name" makes tfacc-own-name, other than a rename to a name whose slug is free`),
			},
			{
				Config: b.repositoryConfig(p, `name = "TFACC Own Slug Moved"`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "slug", "tfacc-own-slug-moved"),
					b.repositoryHolds(t, "tfacc-own-slug-moved", func(read repositoryState) error {
						return expect(read.repository.Name == "TFACC Own Slug Moved", "the rename moved it")
					}),
				),
			},
		},
	})
}

func TestRepository_KnowsItsSlugInAPlanThatKeepsItsName(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryConfig(p, `name = "TFACC Kept Slug"`),
			},
			{
				Config: b.repositoryConfig(p, `name = "TFACC Kept Slug"`, `description = "changed"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(repositoryAddress, tfjsonpath.New("slug"), knownvalue.StringExact("tfacc-kept-slug")),
						plancheck.ExpectKnownValue(repositoryAddress, tfjsonpath.New("clone_https"), knownvalue.StringRegexp(regexp.MustCompile(`tfacc-kept-slug\.git$`))),
					},
				},
			},
		},
	})
}

func TestRepository_ShowsAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	config := b.repositoryConfig(
		p,
		`name                           = "TFACC Outside"`,
		`description                    = "configured"`,
		`website                        = "https://example.com"`,
		`language                       = "go"`,
		`fork_policy                    = "no_public_forks"`,
		`inherit_default_merge_strategy = false`,
	)
	var uuid string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  keptIn(repositoryAddress, "uuid", &uuid),
			},
			{
				PreConfig: func() {
					b.changeRepositoryOutside(t, uuid, models.RepositoryUpdate{
						Name:        new("TFACC Outside Renamed"),
						Description: new("changed"),
						Website:     new("https://example.org"),
						Language:    new("python"),
						ForkPolicy:  new(models.ForkPolicyAllowForks),
					})
					require.NoError(t, b.client.Repositories.UpdateOverrideSettings(t.Context(), b.workspace, uuid, models.OverrideSettingsUpdate{
						BranchingModel:       new(true),
						DefaultMergeStrategy: new(true),
					}))
					_, err := b.client.Pipelines.UpdateConfig(t.Context(), b.workspace, uuid, models.PipelinesConfigRequest{Enabled: true})
					require.NoError(t, err)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "slug", "tfacc-outside"),
					b.repositoryHolds(t, "tfacc-outside", func(read repositoryState) error {
						return expect(read.repository.Description == "configured" && read.repository.Website == "https://example.com" &&
							read.repository.Language == "go" && read.repository.ForkPolicy == models.ForkPolicyNoPublicForks &&
							!read.overrides.DefaultMergeStrategy && !read.pipelines,
							"the configured description, website, language, fork policy and merge strategy, and pipelines off")
					}),
				),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Repositories.Delete(t.Context(), b.workspace, uuid))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(repositoryAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestRepository_NamesTheImportIDOfASlugBitbucketHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	b.createRepositoryOutside(t, p, "tfacc-taken-slug", "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.repositoryConfig(p, `name = "TFACC Taken Slug Again"`, `slug = "tfacc-taken-slug"`),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Bitbucket already has the repository tfacc-taken-slug.*terraform import\s+'bitbucket_repository.<name>'\s+'%s/tfacc-taken-slug'`, b.workspace)),
			},
		},
	})
}

func TestRepository_ShowsBitbucketsRefusalOfANameAnotherRepositoryHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	b.createRepositoryOutside(t, p, "tfacc-taken-name", "TFACC Taken Name")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.repositoryConfig(p, `name = "TFACC Taken Name"`, `slug = "tfacc-name-elsewhere"`),
				ExpectError: regexp.MustCompile(`already has a repository with this name`),
			},
		},
	})
}

func TestRepository_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	cases := []struct {
		name          string
		arguments     []string
		expectedError string
	}{
		{
			name:          "a public repository without public forks",
			arguments:     []string{`name = "TFACC Refused"`, "is_private = false", `fork_policy = "no_public_forks"`},
			expectedError: `refuses the fork policy no_public_forks for a public repository`,
		},
		{
			name:          "a slug in capitals",
			arguments:     []string{`name = "TFACC Refused"`, `slug = "TFACC-Capitals"`},
			expectedError: `must hold only lowercase letters, digits, underscores, dashes and dots`,
		},
		{
			name:          "Mercurial",
			arguments:     []string{`name = "TFACC Refused"`, `scm = "hg"`},
			expectedError: `value must be one of: ["git"]`,
		},
		{
			name:          "a name that makes no slug",
			arguments:     []string{`name = "!!!"`},
			expectedError: `"!!!" makes an empty one`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.repositoryConfig(p, testCase.arguments...),
						PlanOnly:    true,
						ExpectError: wrappedMessage(testCase.expectedError),
					},
				},
			})
		})
	}
}

func TestRepository_AcceptsTheArgumentsBitbucketDropped(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	config := b.repositoryConfig(p, `name = "TFACC Dropped"`, "has_issues = true", "has_wiki = false")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "has_issues", "true"),
					resource.TestCheckResourceAttr(repositoryAddress, "has_wiki", "false"),
				),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestRepository_MovesToAnotherProject(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key := testKey(t)
	project := fmt.Sprintf(
		"resource \"bitbucket_project\" \"other\" {\n  workspace  = %q\n  key        = %q\n  name       = %q\n  is_private = false\n}\n",
		b.workspace, key, nameOf(key),
	)
	config := func(arguments ...string) string {
		return b.repositoryConfig(p, append([]string{`name = "TFACC Mover"`}, arguments...)...) + project
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.projectGone(t, key),
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf("project_key = %q", p.projectKey)),
			},
			{
				// The repository moves into the project, which the destroy deletes after it.
				Config: config("project_key = bitbucket_project.other.key"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "project_key", key),
					b.repositoryHolds(t, "tfacc-mover", func(read repositoryState) error {
						return expect(read.repository.Project.Key == key, "the repository in the other project")
					}),
				),
			},
			{
				// In a public project the repository can turn public.
				Config: config("project_key = bitbucket_project.other.key", "is_private  = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(repositoryAddress, "is_private", "false"),
					b.repositoryHolds(t, "tfacc-mover", func(read repositoryState) error {
						return expect(!read.repository.IsPrivate, "a public repository")
					}),
				),
			},
		},
	})
}

func TestRepository_SendsItsAvatarAndNeverComparesIt(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	config := b.repositoryConfig(p, `name = "TFACC Avatar"`, fmt.Sprintf("avatar = %q", onePixel))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  b.sentAvatar(http.MethodPost, onePixel),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: b.repositoryConfig(p, `name = "TFACC Avatar"`, fmt.Sprintf("avatar = %q", anotherPixel)),
				Check:  b.sentAvatar(http.MethodPut, anotherPixel),
			},
		},
	})
}

// repositoryState is what Bitbucket holds of a repository: the repository and its two settings.
type repositoryState struct {
	// repository is the repository itself.
	repository *models.Repository
	// pipelines says its Pipelines builds are on, false while Bitbucket answers 404 for them.
	pipelines bool
	// overrides says which of its project's settings it follows.
	overrides *models.OverrideSettings
}

// repositoryConfig returns the provider block and a repository named test, with its arguments added
// one a line, in the parents' project unless they name another.
func (b *backend) repositoryConfig(p parents, arguments ...string) string {
	lines := []string{fmt.Sprintf("workspace = %q", b.workspace)}
	if !slices.ContainsFunc(arguments, func(argument string) bool { return strings.HasPrefix(argument, "project_key") }) {
		lines = append(lines, fmt.Sprintf("project_key = %q", p.projectKey))
	}
	lines = append(lines, arguments...)

	return b.providerBlock() + resourceBlock("bitbucket_repository", lines...)
}

// ownRepositoryConfig returns the provider block and a repository of the test's own, named slug, in the
// parents' project.
func (b *backend) ownRepositoryConfig(p parents, slug string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) +
		resourceBlock("bitbucket_repository",
			fmt.Sprintf("workspace = %q", b.workspace),
			fmt.Sprintf("project_key = %q", p.projectKey),
			fmt.Sprintf("name = %q", slug),
		)
}

// repositoryHolds checks what Bitbucket holds of the repository at slug, waiting while it shows an
// older version or none.
func (b *backend) repositoryHolds(t *testing.T, slug string, check func(repositoryState) error) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		repository, err := b.client.Repositories.Get(ctx, b.workspace, slug)
		if err != nil {
			return err
		}

		config, err := b.client.Pipelines.GetConfig(ctx, b.workspace, slug)
		if err != nil && !errors.Is(err, client.ErrNotFound) {
			return err
		}

		overrides, err := b.client.Repositories.GetOverrideSettings(ctx, b.workspace, slug)
		if err != nil {
			return err
		}

		return check(repositoryState{
			repository: repository,
			pipelines:  config != nil && config.Enabled,
			overrides:  overrides,
		})
	})
}

// repositoryGone checks that Bitbucket holds no repository at slug, waiting while it still shows one.
func (b *backend) repositoryGone(t *testing.T, slug string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		_, err := b.client.Repositories.Get(ctx, b.workspace, slug)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}

		return fmt.Errorf("Bitbucket still holds the repository %s: %v", slug, err)
	})
}

// changeRepositoryOutside changes the repository with uuid outside Terraform.
func (b *backend) changeRepositoryOutside(t *testing.T, uuid string, update models.RepositoryUpdate) {
	t.Helper()

	_, err := b.client.Repositories.Update(t.Context(), b.workspace, uuid, update)
	require.NoError(t, err)
}

// createRepositoryOutside makes a repository at slug, with name unless it is empty, in the parents'
// project outside Terraform, and deletes it after the test.
func (b *backend) createRepositoryOutside(t *testing.T, p parents, slug, name string) {
	t.Helper()

	_, err := b.client.Repositories.Create(t.Context(), b.workspace, slug, models.RepositoryRequest{
		SCM:       "git",
		IsPrivate: true,
		Project:   &models.ProjectKey{Key: p.projectKey},
		Name:      name,
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		if err := b.client.Repositories.Delete(ctx, b.workspace, slug); err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing the repository %s: %v", slug, err)
		}
	})

	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Repositories.Get(ctx, b.workspace, slug)
		return err
	})
}

// expect returns nil when ok, and otherwise an error saying what was expected.
func expect(ok bool, expected string) error {
	if ok {
		return nil
	}

	return fmt.Errorf("Bitbucket does not hold %s", expected)
}
