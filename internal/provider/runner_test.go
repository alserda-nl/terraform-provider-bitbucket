package provider

import (
	"maps"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestRunnerName_CountsCharactersAsBitbucketDoes(t *testing.T) {
	cases := []struct {
		name       string
		runnerName string
		expected   []string
	}{
		{
			name:       "50 letters",
			runnerName: strings.Repeat("n", 50),
		},
		{
			name:       "50 accented letters",
			runnerName: strings.Repeat("é", 50),
		},
		{
			name:       "50 symbols of one UTF-16 unit each",
			runnerName: strings.Repeat("\u2764", 50),
		},
		{
			name:       "25 emoji",
			runnerName: strings.Repeat("\U0001F600", 25),
		},
		{
			name:       "51 letters",
			runnerName: strings.Repeat("n", 51),
			expected:   []string{"name is 51 characters long as Bitbucket counts, in UTF-16 code units, where most emoji count as two; Bitbucket takes at most 50."},
		},
		{
			name:       "26 emoji",
			runnerName: strings.Repeat("\U0001F600", 26),
			expected:   []string{"name is 52 characters long as Bitbucket counts, in UTF-16 code units, where most emoji count as two; Bitbucket takes at most 50."},
		},
		{
			name:       "an empty name",
			runnerName: "",
			expected:   []string{"name is empty; Bitbucket refuses an empty name."},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var resp validator.StringResponse
			request := validator.StringRequest{
				Path:        path.Root("name"),
				ConfigValue: types.StringValue(testCase.runnerName),
			}

			runnerName{}.ValidateString(t.Context(), request, &resp)

			assert.Equal(t, testCase.expected, errorDetails(resp.Diagnostics))
		})
	}
}

func TestRunnerLabels_RefusesWhatBitbucketRefusesOrCompletes(t *testing.T) {
	cases := []struct {
		name     string
		labels   []string
		expected []string
	}{
		{
			name:   "self.hosted, linux and a custom label",
			labels: []string{"self.hosted", "linux", "build.1"},
		},
		{
			name:   "another platform",
			labels: []string{"self.hosted", "macos"},
		},
		{
			name:   "ten custom labels",
			labels: []string{"self.hosted", "linux", "c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9"},
		},
		{
			name:     "without self.hosted",
			labels:   []string{"linux", "build"},
			expected: []string{"labels does not hold self.hosted, which Bitbucket adds to every runner, so the set would differ from Bitbucket's after every write."},
		},
		{
			name:     "without a platform",
			labels:   []string{"self.hosted", "build"},
			expected: []string{"labels holds no platform label, which Bitbucket would add; it needs one of linux, linux.shell, linux.arm64, windows or macos."},
		},
		{
			name:     "two platforms",
			labels:   []string{"self.hosted", "windows", "linux"},
			expected: []string{"labels holds the platform labels linux and windows; Bitbucket takes one of linux, linux.shell, linux.arm64, windows or macos."},
		},
		{
			name:     "custom labels Bitbucket refuses",
			labels:   []string{"self.hosted", "linux", "has-hyphen", "Upper.Case"},
			expected: []string{`labels holds "Upper.Case", "has-hyphen"; a custom label has only lowercase letters, digits and dots.`},
		},
		{
			name:     "an empty custom label",
			labels:   []string{"self.hosted", "linux", ""},
			expected: []string{`labels holds ""; a custom label has only lowercase letters, digits and dots.`},
		},
		{
			name:     "eleven custom labels",
			labels:   []string{"self.hosted", "linux", "c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9", "c10"},
			expected: []string{"labels holds 11 custom labels; Bitbucket takes at most 10 besides self.hosted and the platform label."},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			labels, diags := types.SetValueFrom(t.Context(), types.StringType, testCase.labels)
			require.False(t, diags.HasError())

			var resp validator.SetResponse
			runnerLabels{}.ValidateSet(t.Context(), validator.SetRequest{Path: path.Root("labels"), ConfigValue: labels}, &resp)

			assert.Equal(t, testCase.expected, errorDetails(resp.Diagnostics))
		})
	}
}

func TestRunnerLabels_WaitsForLabelsTerraformDoesNotKnowYet(t *testing.T) {
	labels := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("linux"), types.StringUnknown()})

	var resp validator.SetResponse
	runnerLabels{}.ValidateSet(t.Context(), validator.SetRequest{Path: path.Root("labels"), ConfigValue: labels}, &resp)

	assert.Empty(t, resp.Diagnostics)
}

func TestRunnerCreate_RefusesAndSaysHowToImportTheRunner(t *testing.T) {
	cases := []struct {
		name     string
		runners  resource.Resource
		parents  map[string]tftypes.Value
		expected []string
	}{
		{
			name:    "a workspace's runner",
			runners: newWorkspacePipelineRunnerResource(),
			parents: map[string]tftypes.Value{"workspace": tftypes.NewValue(tftypes.String, "acme")},
			expected: []string{
				"import it by its workspace and UUID",
				`terraform import 'bitbucket_workspace_pipeline_runner.<name>' 'acme/{<runner UUID>}'`,
			},
		},
		{
			name:    "a workspace's runner whose workspace is known only at apply",
			runners: newWorkspacePipelineRunnerResource(),
			parents: map[string]tftypes.Value{"workspace": tftypes.NewValue(tftypes.String, tftypes.UnknownValue)},
			expected: []string{
				`terraform import 'bitbucket_workspace_pipeline_runner.<name>' '<workspace>/{<runner UUID>}'`,
			},
		},
		{
			name:    "a repository's runner",
			runners: newRepositoryPipelineRunnerResource(),
			parents: map[string]tftypes.Value{
				"workspace":  tftypes.NewValue(tftypes.String, "acme"),
				"repository": tftypes.NewValue(tftypes.String, "website"),
			},
			expected: []string{
				"import it by its workspace, repository and UUID",
				`terraform import 'bitbucket_repository_pipeline_runner.<name>' 'acme/website/{<runner UUID>}'`,
			},
		},
		{
			name:    "a repository's runner whose repository is known only at apply",
			runners: newRepositoryPipelineRunnerResource(),
			parents: map[string]tftypes.Value{
				"workspace":  tftypes.NewValue(tftypes.String, "acme"),
				"repository": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
			},
			expected: []string{
				`terraform import 'bitbucket_repository_pipeline_runner.<name>' 'acme/<repository>/{<runner UUID>}'`,
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			runnerSchema := schemaOf(t, testCase.runners)
			plan := tfsdk.Plan{
				Schema: runnerSchema,
				Raw:    nullsBut(runnerSchema.Type().TerraformType(t.Context()).(tftypes.Object), testCase.parents),
			}
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: runnerSchema, Raw: plan.Raw},
				Plan:   plan,
				State:  tfsdk.State{Schema: runnerSchema, Raw: tftypes.NewValue(plan.Raw.Type(), nil)},
			}

			planned := resource.ModifyPlanResponse{Plan: plan}
			testCase.runners.(resource.ResourceWithModifyPlan).ModifyPlan(t.Context(), req, &planned)

			var created resource.CreateResponse
			testCase.runners.Create(t.Context(), resource.CreateRequest{Plan: plan}, &created)

			assert.Equal(t, planned.Diagnostics, created.Diagnostics, "the apply refuses as the plan does")
			require.Equal(t, []string{"Cannot create a runner"}, errorSummaries(created.Diagnostics))
			assert.Contains(t, created.Diagnostics[0].Detail(), runnerImportOnly)
			for _, expected := range testCase.expected {
				assert.Contains(t, created.Diagnostics[0].Detail(), expected)
			}
		})
	}
}

func TestRunnerModifyPlan_RefusesAPlanThatTakesANewRunner(t *testing.T) {
	inAcme := map[string]tftypes.Value{"workspace": tftypes.NewValue(tftypes.String, "acme")}
	inWebsite := map[string]tftypes.Value{
		"workspace":  tftypes.NewValue(tftypes.String, "acme"),
		"repository": tftypes.NewValue(tftypes.String, "website"),
	}
	cases := []struct {
		name     string
		runners  resource.Resource
		state    map[string]tftypes.Value
		plan     map[string]tftypes.Value
		expected []string
	}{
		{
			name:    "a workspace's runner in the same workspace",
			runners: newWorkspacePipelineRunnerResource(),
			state:   inAcme,
			plan:    inAcme,
		},
		{
			name:     "a workspace's runner in another workspace",
			runners:  newWorkspacePipelineRunnerResource(),
			state:    inAcme,
			plan:     map[string]tftypes.Value{"workspace": tftypes.NewValue(tftypes.String, "other")},
			expected: []string{"Cannot change a runner's workspace"},
		},
		{
			name:     "a workspace's runner whose workspace is known only after apply",
			runners:  newWorkspacePipelineRunnerResource(),
			state:    inAcme,
			plan:     map[string]tftypes.Value{"workspace": tftypes.NewValue(tftypes.String, tftypes.UnknownValue)},
			expected: []string{"Cannot plan a runner whose workspace is known only after apply"},
		},
		{
			name:    "a repository's runner in the same repository",
			runners: newRepositoryPipelineRunnerResource(),
			state:   inWebsite,
			plan:    inWebsite,
		},
		{
			name:    "a repository's runner in another repository",
			runners: newRepositoryPipelineRunnerResource(),
			state:   inWebsite,
			plan: map[string]tftypes.Value{
				"workspace":  tftypes.NewValue(tftypes.String, "acme"),
				"repository": tftypes.NewValue(tftypes.String, "docs"),
			},
			expected: []string{"Cannot change a runner's repository"},
		},
		{
			name:    "a repository's runner in another workspace's repository",
			runners: newRepositoryPipelineRunnerResource(),
			state:   inWebsite,
			plan: map[string]tftypes.Value{
				"workspace":  tftypes.NewValue(tftypes.String, "other"),
				"repository": tftypes.NewValue(tftypes.String, "docs"),
			},
			expected: []string{"Cannot change a runner's workspace", "Cannot change a runner's repository"},
		},
		{
			name:    "a repository's runner whose repository is known only after apply",
			runners: newRepositoryPipelineRunnerResource(),
			state:   inWebsite,
			plan: map[string]tftypes.Value{
				"workspace":  tftypes.NewValue(tftypes.String, "acme"),
				"repository": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
			},
			expected: []string{"Cannot plan a runner whose repository is known only after apply"},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			runnerSchema := schemaOf(t, testCase.runners)
			objectType := runnerSchema.Type().TerraformType(t.Context()).(tftypes.Object)
			plan := tfsdk.Plan{Schema: runnerSchema, Raw: nullsBut(objectType, testCase.plan)}
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: runnerSchema, Raw: plan.Raw},
				Plan:   plan,
				State:  tfsdk.State{Schema: runnerSchema, Raw: nullsBut(objectType, testCase.state)},
			}

			resp := resource.ModifyPlanResponse{Plan: plan}
			testCase.runners.(resource.ResourceWithModifyPlan).ModifyPlan(t.Context(), req, &resp)

			assert.Equal(t, testCase.expected, errorSummaries(resp.Diagnostics))
		})
	}
}

func TestRunnerUpdate_KeepsTheStateItHadWhenBitbucketRefuses(t *testing.T) {
	fake := fakebitbucket.New(t)
	workspace := fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	repository := fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(workspace),
		fakebitbucket.Repository.WithSlug("website"),
	))
	cases := []struct {
		name    string
		runners resource.Resource
		parents map[string]tftypes.Value
		runner  models.PipelineRunner
	}{
		{
			name:    "a workspace's runner",
			runners: newWorkspacePipelineRunnerResource(),
			parents: map[string]tftypes.Value{"workspace": tftypes.NewValue(tftypes.String, "acme")},
			runner:  fake.SeedWorkspaceRunner(workspace, fakebitbucket.NewRunner()),
		},
		{
			name:    "a repository's runner",
			runners: newRepositoryPipelineRunnerResource(),
			parents: map[string]tftypes.Value{
				"workspace":  tftypes.NewValue(tftypes.String, "acme"),
				"repository": tftypes.NewValue(tftypes.String, "website"),
			},
			runner: fake.SeedRepositoryRunner(repository, fakebitbucket.NewRunner()),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			configured(t, testCase.runners, &providerData{
				client:        fakeClient(t, fake),
				credential:    "the fake's API token",
				hasCredential: true,
			})
			runnerSchema := schemaOf(t, testCase.runners)
			state := tfsdk.State{
				Schema: runnerSchema,
				Raw:    runnerValue(t, runnerSchema, testCase.parents, testCase.runner, testCase.runner.Labels...),
			}
			// Bitbucket refuses two platform labels, which only the plan-time check keeps out of a plan.
			plan := tfsdk.Plan{
				Schema: runnerSchema,
				Raw:    runnerValue(t, runnerSchema, testCase.parents, testCase.runner, "self.hosted", "linux", "windows"),
			}

			resp := &resource.UpdateResponse{State: state}
			testCase.runners.Update(t.Context(), resource.UpdateRequest{Plan: plan, State: state}, resp)

			require.Len(t, resp.Diagnostics.Errors(), 1)
			assert.Contains(t, resp.Diagnostics.Errors()[0].Detail(), "Only one platform label must be provided.")
			assert.True(t, resp.State.Raw.Equal(state.Raw), "the state as it was")
		})
	}
}

// schemaOf returns the schema of a resource.
func schemaOf(t *testing.T, r resource.Resource) schema.Schema {
	t.Helper()

	var resp resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &resp)

	return resp.Schema
}

// configured hands data to a resource as the framework does once the provider is configured.
func configured(t *testing.T, r resource.Resource, data *providerData) {
	t.Helper()

	var resp resource.ConfigureResponse
	r.(resource.ResourceWithConfigure).Configure(t.Context(), resource.ConfigureRequest{ProviderData: data}, &resp)
	require.Empty(t, resp.Diagnostics)
}

// runnerValue is runner, placed by parents, as Terraform holds it with labels, its settings left out.
func runnerValue(t *testing.T, runnerSchema schema.Schema, parents map[string]tftypes.Value, runner models.PipelineRunner, labels ...string) tftypes.Value {
	t.Helper()

	labelValues := make([]tftypes.Value, len(labels))
	for i, label := range labels {
		labelValues[i] = tftypes.NewValue(tftypes.String, label)
	}

	values := map[string]tftypes.Value{
		"name":            tftypes.NewValue(tftypes.String, runner.Name),
		"labels":          tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, labelValues),
		"uuid":            tftypes.NewValue(tftypes.String, runner.UUID),
		"oauth_client_id": tftypes.NewValue(tftypes.String, runner.OAuthClient.ID),
	}
	maps.Copy(values, parents)

	return nullsBut(runnerSchema.Type().TerraformType(t.Context()).(tftypes.Object), values)
}

// errorSummaries returns the summaries of the errors in diags, nil when it holds none.
func errorSummaries(diags diag.Diagnostics) []string {
	errs := diags.Errors()
	if len(errs) == 0 {
		return nil
	}

	summaries := make([]string, len(errs))
	for i, d := range errs {
		summaries[i] = d.Summary()
	}

	return summaries
}

// errorDetails returns the details of the errors in diags, nil when it holds none.
func errorDetails(diags diag.Diagnostics) []string {
	errs := diags.Errors()
	if len(errs) == 0 {
		return nil
	}

	details := make([]string, len(errs))
	for i, d := range errs {
		details[i] = d.Detail()
	}

	return details
}
