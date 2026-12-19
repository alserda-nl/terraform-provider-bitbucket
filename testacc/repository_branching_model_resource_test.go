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

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// modelAddress is the test branching model's address in the configuration.
const modelAddress = "bitbucket_repository_branching_model.test"

// gitflow is a model naming the develop branch, with production on the main branch and other prefixes.
const gitflow = `development = { name = bitbucket_branch.test.name }
  production = { enabled = true, use_mainbranch = true }
  branch_type = [
    { kind = "feature", prefix = "feat/" },
    { kind = "release", enabled = false },
  ]
  default_branch_deletion = true`

func TestRepositoryBranchingModel_IsMadeInTheApplyThatMakesItsRepositoryAndBranch(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-model-apply"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.modelConfig(p, slug, gitflow),
				Check: b.modelHolds(t, slug, func(model *models.BranchingModelSettings) error {
					return errors.Join(
						expect(model.Development.Name != nil && *model.Development.Name == "develop" && !model.Development.UseMainBranch, "development on develop"),
						expect(model.Production.Enabled != nil && *model.Production.Enabled && model.Production.UseMainBranch, "production on the main branch"),
						expect(slices.Equal(prefixes(model), []string{"bugfix=bugfix/", "feature=feat/", "hotfix=hotfix/", "release(off)=release/"}), fmt.Sprintf("the prefixes, not %v", prefixes(model))),
						expect(model.DefaultBranchDeletion != nil && bool(*model.DefaultBranchDeletion), "default_branch_deletion true"),
					)
				}),
			},
			{
				// Left out, the branch types and production go back to Bitbucket's defaults.
				Config: b.modelConfig(p, slug, "development = { name = bitbucket_branch.test.name }\n  default_branch_deletion = false"),
				Check: b.modelHolds(t, slug, func(model *models.BranchingModelSettings) error {
					return errors.Join(
						expect(model.Production.Enabled != nil && !*model.Production.Enabled, "production off"),
						expect(slices.Equal(prefixes(model), []string{"bugfix=bugfix/", "feature=feature/", "hotfix=hotfix/", "release=release/"}), fmt.Sprintf("the default prefixes, not %v", prefixes(model))),
						expect(model.DefaultBranchDeletion != nil && !bool(*model.DefaultBranchDeletion), "default_branch_deletion false"),
					)
				}),
			},
			{
				Config:                               b.modelConfig(p, slug, "development = { name = bitbucket_branch.test.name }\n  default_branch_deletion = false"),
				ResourceName:                         modelAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "repository",
				ImportStateId:                        b.workspace + "/" + slug,
			},
			{
				// The model differs from Bitbucket's default again in every part the removal puts back.
				Config: b.modelConfig(p, slug, gitflow),
			},
			{
				// Removed, the resource puts back Bitbucket's default model and leaves default_branch_deletion.
				Config: b.modelConfig(p, slug, ""),
				Check: b.modelHolds(t, slug, func(model *models.BranchingModelSettings) error {
					return errors.Join(
						expect(model.Development.UseMainBranch && model.Development.Name == nil, "development on the main branch"),
						expect(model.Production.Enabled != nil && !*model.Production.Enabled, "production off"),
						expect(slices.Equal(prefixes(model), []string{"bugfix=bugfix/", "feature=feature/", "hotfix=hotfix/", "release=release/"}), fmt.Sprintf("the default prefixes, not %v", prefixes(model))),
						expect(model.DefaultBranchDeletion != nil && bool(*model.DefaultBranchDeletion), "default_branch_deletion left true"),
					)
				}),
			},
		},
	})
}

func TestRepositoryBranchingModel_TakesABranchThatIsKnownOnlyAtTheApply(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-model-unknown"
	// terraform_data's output is unknown until the apply, so the whole development object is too.
	config := b.modelConfig(p, slug, "development = terraform_data.development.output") + `
resource "terraform_data" "development" {
  input = { name = bitbucket_branch.test.name }
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: b.modelHolds(t, slug, func(model *models.BranchingModelSettings) error {
					return expect(model.Development.Name != nil && *model.Development.Name == "develop", "development on develop")
				}),
			},
		},
	})
}

func TestRepositoryBranchingModel_SaysAFailedWriteLeftTheRepositoryOffItsProjectsModel(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-model-refused"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// No configuration makes the branch, so Bitbucket refuses the model at the apply.
				Config: b.modelConfig(p, slug, `development = { name = "missing" }`),
				ExpectError: regexp.MustCompile(fmt.Sprintf(
					`(?s)Cannot write the branching model of repository %s.*switched\s+repository\s+%s\s+off\s+its\s+project's\s+branching\s+model`,
					slug, slug,
				)),
			},
		},
	})
}

func TestRepositoryBranchingModel_TurnsEveryTypeOffAndLeavesDefaultBranchDeletionAsBitbucketHasIt(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.modelConfig(p, "tfacc-model-simple", `development = { use_mainbranch = true }
  production = { enabled = true, use_mainbranch = true }
  branch_type = [
    { enabled = false, kind = "feature", prefix = "feature/" },
    { enabled = false, kind = "hotfix", prefix = "hotfix/" },
    { enabled = false, kind = "release", prefix = "release/" },
    { enabled = false, kind = "bugfix", prefix = "bugfix/" },
  ]`),
				Check: b.modelHolds(t, "tfacc-model-simple", func(model *models.BranchingModelSettings) error {
					return errors.Join(
						expect(slices.Equal(prefixes(model), []string{"bugfix(off)=bugfix/", "feature(off)=feature/", "hotfix(off)=hotfix/", "release(off)=release/"}), fmt.Sprintf("every type off, not %v", prefixes(model))),
						expect(model.DefaultBranchDeletion == nil, "default_branch_deletion as Bitbucket has it, null"),
					)
				}),
			},
		},
	})
}

func TestRepositoryBranchingModel_WarnsOfADevelopmentBranchDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-model-deleted"
	providers, warnings := recordWarnings(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providers,
		Steps: []resource.TestStep{
			{
				Config: b.modelConfig(p, slug, gitflow),
			},
			{
				// The plan names the branch the model lacks, and the apply makes it again before the model.
				PreConfig: func() {
					b.deleteBranchOutside(t, slug, "develop")
				},
				Config: b.modelConfig(p, slug, gitflow),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("bitbucket_branch.test", plancheck.ResourceActionCreate),
						plancheck.ExpectResourceAction(modelAddress, plancheck.ResourceActionNoop),
					},
				},
				Check: func(*terraform.State) error {
					return expect(warnings.has("Branch not found"), "a plan warning of the deleted branch")
				},
			},
		},
	})
}

func TestRepositoryBranchingModel_ShowsARepositoryThatFollowsItsProjectAndAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-model-outside"
	config := b.modelConfig(p, slug, gitflow)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					b.changeModelOutside(t, slug, models.BranchingModelSettingsUpdate{
						BranchTypes: []models.BranchType{
							{
								Enabled: true,
								Kind:    models.BranchTypeFeature,
								Prefix:  "changed/",
							},
						},
					})
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(modelAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.modelHolds(t, slug, func(model *models.BranchingModelSettings) error {
					return expect(slices.Contains(prefixes(model), "feature=feat/"), fmt.Sprintf("feature on feat/, not %v", prefixes(model)))
				}),
			},
			{
				// A repository switched to its project's model has no model of its own to manage.
				PreConfig: func() {
					follow := true
					require.NoError(t, b.client.Repositories.UpdateOverrideSettings(t.Context(), b.workspace, slug, models.OverrideSettingsUpdate{BranchingModel: &follow}))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(modelAddress, plancheck.ResourceActionCreate)},
				},
				Check: b.modelHolds(t, slug, func(model *models.BranchingModelSettings) error {
					return expect(model.Development.Name != nil && *model.Development.Name == "develop", "development on develop")
				}),
			},
		},
	})
}

func TestRepositoryBranchingModel_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	cases := []struct {
		name     string
		model    string
		expected string
	}{
		{
			name:     "a kind twice",
			model:    `branch_type = [{ kind = "feature", prefix = "a/" }, { kind = "feature", prefix = "b/" }]`,
			expected: `feature\s+twice`,
		},
		{
			name:     "an empty prefix",
			model:    `branch_type = [{ kind = "feature", prefix = "" }]`,
			expected: `empty prefix`,
		},
		{
			name:     "a star in a prefix",
			model:    `branch_type = [{ kind = "feature", prefix = "feat*/" }]`,
			expected: `holds\s+a\s+\*`,
		},
		{
			name:     "a prefix too long",
			model:    fmt.Sprintf(`branch_type = [{ kind = "feature", prefix = %q }]`, strings.Repeat("f", 256)),
			expected: `has\s+256\s+characters,\s+more\s+than\s+255`,
		},
		{
			name:     "a prefix starting another",
			model:    `branch_type = [{ kind = "feature", prefix = "bugfix/x/" }]`,
			expected: `bugfix/x/,\s+starts\s+with\s+the\s+bugfix\s+prefix\s+bugfix/`,
		},
		{
			name:     "a development branch named next to use_mainbranch",
			model:    `development = { name = "develop", use_mainbranch = true }`,
			expected: `use_mainbranch\s+true\s+next\s+to\s+a\s+name`,
		},
		{
			name:     "an enabled production without a branch",
			model:    `production = { enabled = true, use_mainbranch = false }`,
			expected: `use_mainbranch\s+false\s+without\s+a\s+name`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: b.providerBlock() + resourceBlock("bitbucket_repository_branching_model",
							fmt.Sprintf("workspace = %q", b.workspace),
							fmt.Sprintf("repository = %q", p.repository),
							testCase.model,
						),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(testCase.expected),
					},
				},
			})
		})
	}
}

func TestRepositoryBranchingModel_LeavesWhatIsOffOutOfItsPlanTimeRules(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	cases := []struct {
		name  string
		model string
	}{
		{
			name:  "a type that is off with an empty prefix",
			model: `branch_type = [{ kind = "release", enabled = false, prefix = "" }]`,
		},
		{
			name:  "a type that is off with a prefix starting with another's",
			model: `branch_type = [{ kind = "feature", prefix = "x/" }, { kind = "bugfix", enabled = false, prefix = "x/y/" }]`,
		},
		{
			name:  "a production that is off without a branch",
			model: `production = { enabled = false, use_mainbranch = false }`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: b.providerBlock() + resourceBlock("bitbucket_repository_branching_model",
							fmt.Sprintf("workspace = %q", b.workspace),
							fmt.Sprintf("repository = %q", p.repository),
							testCase.model,
						),
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
					},
				},
			})
		})
	}
}

// modelConfig is a repository called slug in the parents' project, with its first commit, a develop
// branch, and the test model holding the model's arguments; an empty model leaves the model out.
func (b *backend) modelConfig(p parents, slug, model string) string {
	config := b.providerBlock(noWaitsAgainstTheFake(b)...) +
		resourceBlock("bitbucket_repository",
			fmt.Sprintf("workspace = %q", b.workspace),
			fmt.Sprintf("project_key = %q", p.projectKey),
			fmt.Sprintf("name = %q", slug),
		) +
		resourceBlock("bitbucket_commit_file",
			fmt.Sprintf("workspace = %q", b.workspace),
			"repository = bitbucket_repository.test.slug",
			`branch = "master"`,
			`path = "README.md"`,
			`content = "# Model\n"`,
		) +
		resourceBlock("bitbucket_branch",
			fmt.Sprintf("workspace = %q", b.workspace),
			"repository = bitbucket_repository.test.slug",
			`name = "develop"`,
			"depends_on = [bitbucket_commit_file.test]",
		)
	if model == "" {
		return config
	}

	return config + resourceBlock("bitbucket_repository_branching_model",
		fmt.Sprintf("workspace = %q", b.workspace),
		"repository = bitbucket_repository.test.slug",
		model,
	)
}

// modelHolds checks the branching model Bitbucket holds for the repository at slug, which must follow
// a model of its own, waiting while it shows an older one.
func (b *backend) modelHolds(t *testing.T, slug string, check func(*models.BranchingModelSettings) error) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		overrides, err := b.client.Repositories.GetOverrideSettings(ctx, b.workspace, slug)
		if err != nil {
			return err
		}
		if overrides.BranchingModel {
			return fmt.Errorf("%s follows its project's branching model", slug)
		}

		model, err := b.client.BranchingModel.GetSettings(ctx, b.workspace, slug)
		if err != nil {
			return err
		}

		return check(model)
	})
}

// changeModelOutside changes the repository's branching model without Terraform.
func (b *backend) changeModelOutside(t *testing.T, slug string, update models.BranchingModelSettingsUpdate) {
	t.Helper()

	_, err := b.client.BranchingModel.UpdateSettings(t.Context(), b.workspace, slug, update)
	require.NoError(t, err)
}

// prefixes lists a model's branch types as kind=prefix, a disabled one as kind(off)=prefix.
func prefixes(model *models.BranchingModelSettings) []string {
	listed := make([]string, 0, len(model.BranchTypes))
	for _, branchType := range model.BranchTypes {
		kind := branchType.Kind
		if !branchType.Enabled {
			kind += "(off)"
		}

		listed = append(listed, kind+"="+branchType.Prefix)
	}

	slices.Sort(listed)

	return listed
}
