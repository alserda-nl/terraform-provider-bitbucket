package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
			name:       "25 emoji",
			runnerName: strings.Repeat("\U0001F600", 25),
		},
		{
			name:       "51 letters",
			runnerName: strings.Repeat("n", 51),
			expected:   []string{"name is 51 characters long as Bitbucket counts, an emoji as two; Bitbucket takes at most 50."},
		},
		{
			name:       "26 emoji",
			runnerName: strings.Repeat("\U0001F600", 26),
			expected:   []string{"name is 52 characters long as Bitbucket counts, an emoji as two; Bitbucket takes at most 50."},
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

func TestCreateRefusal_SaysWhyAndHowToImportTheRunner(t *testing.T) {
	cases := []struct {
		name      string
		workspace types.String
		expected  string
	}{
		{
			name:      "a workspace the plan knows",
			workspace: types.StringValue("acme"),
			expected:  `terraform import 'bitbucket_workspace_runner.<name>' 'acme/{<runner UUID>}'`,
		},
		{
			name:      "a workspace known only at apply",
			workspace: types.StringUnknown(),
			expected:  `terraform import 'bitbucket_workspace_runner.<name>' '<workspace>/{<runner UUID>}'`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := createRefusal(testCase.workspace)

			assert.Equal(t, "Cannot create a runner", actual.Summary())
			assert.Contains(t, actual.Detail(), runnerImportOnly)
			assert.Contains(t, actual.Detail(), testCase.expected)
		})
	}
}

func TestWorkspaceRunnerCreate_RefusesAsItsPlanDoes(t *testing.T) {
	runners := &workspaceRunnerResource{}
	schemaResp := &resource.SchemaResponse{}
	runners.Schema(t.Context(), resource.SchemaRequest{}, schemaResp)
	plan := tfsdk.Plan{
		Schema: schemaResp.Schema,
		Raw: nullsBut(schemaResp.Schema.Type().TerraformType(t.Context()).(tftypes.Object), map[string]tftypes.Value{
			"workspace": tftypes.NewValue(tftypes.String, "acme"),
		}),
	}

	var resp resource.CreateResponse
	runners.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)

	assert.Equal(t, diag.Diagnostics{createRefusal(types.StringValue("acme"))}, resp.Diagnostics)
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
