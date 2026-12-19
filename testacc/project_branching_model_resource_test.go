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
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// projectModelAddress is the test project branching model's address in the configuration.
const projectModelAddress = "bitbucket_project_branching_model.test"

// projectGitflow is a project model naming a develop branch, with production on the main branch and
// other prefixes.
const projectGitflow = `development = { name = "develop" }
  production = { enabled = true, use_mainbranch = true }
  branch_type = [
    { kind = "feature", prefix = "feat/" },
    { kind = "release", enabled = false },
  ]
  default_branch_deletion = true`

func TestProjectBranchingModel_IsMadeInTheApplyThatMakesItsProjectImportedAndRemoved(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	developOnly := "development = { name = \"develop\" }\n  default_branch_deletion = false"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// The project has no repository, so none has the develop branch the model names.
				Config: b.projectModelConfig(key, projectGitflow),
				Check: b.projectModelHolds(t, key, func(model *models.BranchingModelSettings) error {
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
				Config: b.projectModelConfig(key, developOnly),
				Check: b.projectModelHolds(t, key, func(model *models.BranchingModelSettings) error {
					return errors.Join(
						expect(model.Production.Enabled != nil && !*model.Production.Enabled, "production off"),
						expect(slices.Equal(prefixes(model), []string{"bugfix=bugfix/", "feature=feature/", "hotfix=hotfix/", "release=release/"}), fmt.Sprintf("the default prefixes, not %v", prefixes(model))),
						expect(model.DefaultBranchDeletion != nil && !bool(*model.DefaultBranchDeletion), "default_branch_deletion false"),
					)
				}),
			},
			{
				Config:                               b.projectModelConfig(key, developOnly),
				ResourceName:                         projectModelAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "project_key",
				ImportStateId:                        fmt.Sprintf("%s/%s", b.workspace, key),
			},
			{
				Config: b.projectModelConfig(key, projectGitflow),
			},
			{
				// Removed, the resource puts back Bitbucket's default model and leaves default_branch_deletion.
				Config: b.projectModelConfig(key, ""),
				Check: b.projectModelHolds(t, key, func(model *models.BranchingModelSettings) error {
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

func TestProjectBranchingModel_ShowsAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	config := b.projectModelConfig(key, projectGitflow)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					_, err := b.client.BranchingModel.UpdateProjectSettings(t.Context(), b.workspace, key, models.BranchingModelSettingsUpdate{
						BranchTypes: []models.BranchType{
							{
								Enabled: true,
								Kind:    models.BranchTypeFeature,
								Prefix:  "changed/",
							},
						},
					})
					require.NoError(t, err)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(projectModelAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.projectModelHolds(t, key, func(model *models.BranchingModelSettings) error {
					return expect(slices.Contains(prefixes(model), "feature=feat/"), fmt.Sprintf("feature on feat/, not %v", prefixes(model)))
				}),
			},
		},
	})
}

func TestProjectBranchingModel_LeavesTheStateWithItsProject(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	config := b.projectModelConfig(key, projectGitflow)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Projects.Delete(t.Context(), b.workspace, key))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(projectModelAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestProjectBranchingModel_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	cases := []struct {
		name      string
		arguments []string
		expected  string
	}{
		{
			name:      "a development branch named next to use_mainbranch",
			arguments: []string{`project_key = "WEB"`, `development = { name = "develop", use_mainbranch = true }`},
			expected:  `use_mainbranch\s+true\s+next\s+to\s+a\s+name`,
		},
		{
			name:      "a prefix starting another",
			arguments: []string{`project_key = "WEB"`, `branch_type = [{ kind = "feature", prefix = "bugfix/x/" }]`},
			expected:  `bugfix/x/,\s+starts\s+with\s+the\s+bugfix\s+prefix\s+bugfix/`,
		},
		{
			name:      "a project key Bitbucket refuses",
			arguments: []string{`project_key = "1WEB"`},
			expected:  `must\s+start\s+with\s+a\s+letter`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: b.providerBlock() + resourceBlock("bitbucket_project_branching_model",
							append([]string{fmt.Sprintf("workspace = %q", b.workspace)}, testCase.arguments...)...,
						),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(testCase.expected),
					},
				},
			})
		})
	}
}

// projectModelConfig is a project with key and the test model holding the model's arguments; an empty
// model leaves the model out.
func (b *backend) projectModelConfig(key, model string) string {
	config := b.projectConfig(keyArgument(key), nameArgument(key))
	if model == "" {
		return config
	}

	return config + resourceBlock("bitbucket_project_branching_model",
		fmt.Sprintf("workspace = %q", b.workspace),
		"project_key = bitbucket_project.test.key",
		model,
	)
}

// projectModelHolds checks the branching model Bitbucket holds for the project with key, waiting while
// it shows an older one.
func (b *backend) projectModelHolds(t *testing.T, key string, check func(*models.BranchingModelSettings) error) resource.TestCheckFunc {
	t.Helper()

	return eventually(func(ctx context.Context) error {
		model, err := b.client.BranchingModel.GetProjectSettings(ctx, b.workspace, key)
		if err != nil {
			return err
		}

		return check(model)
	})
}
