package provider

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifySettings_OverriddenBy(t *testing.T) {
	attributeTypes := providerVerifyAttribute().GetType().(types.ObjectType).AttrTypes
	setting := func(model verifyModel) types.Object {
		value, diags := types.ObjectValueFrom(t.Context(), attributeTypes, model)
		require.Empty(t, diags)

		return value
	}

	cases := []struct {
		name     string
		base     verifySettings
		setting  types.Object
		expected verifySettings
	}{
		{
			name:     "no setting",
			base:     defaultVerify(),
			setting:  types.ObjectNull(attributeTypes),
			expected: defaultVerify(),
		},
		{
			name:     "a setting Terraform does not know yet",
			base:     defaultVerify(),
			setting:  types.ObjectUnknown(attributeTypes),
			expected: defaultVerify(),
		},
		{
			name: "only an interval",
			base: defaultVerify(),
			setting: setting(verifyModel{
				Interval:    types.StringValue("500ms"),
				MaxAttempts: types.Int64Null(),
			}),
			expected: verifySettings{interval: 500 * time.Millisecond, maxAttempts: 20},
		},
		{
			name: "only the attempts",
			base: defaultVerify(),
			setting: setting(verifyModel{
				Interval:    types.StringNull(),
				MaxAttempts: types.Int64Value(1),
			}),
			expected: verifySettings{interval: 3 * time.Second, maxAttempts: 1},
		},
		{
			name: "only the attempts, over settings other than the defaults",
			base: fastVerify(),
			setting: setting(verifyModel{
				Interval:    types.StringNull(),
				MaxAttempts: types.Int64Value(2),
			}),
			expected: verifySettings{interval: time.Millisecond, maxAttempts: 2},
		},
		{
			name: "both",
			base: defaultVerify(),
			setting: setting(verifyModel{
				Interval:    types.StringValue("0s"),
				MaxAttempts: types.Int64Value(5),
			}),
			expected: verifySettings{interval: 0, maxAttempts: 5},
		},
		{
			name: "values Terraform does not know yet",
			base: defaultVerify(),
			setting: setting(verifyModel{
				Interval:    types.StringUnknown(),
				MaxAttempts: types.Int64Unknown(),
			}),
			expected: defaultVerify(),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := testCase.base.overriddenBy(t.Context(), testCase.setting)

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestVerifySettings_OverriddenByRefusesAnotherObject(t *testing.T) {
	setting := types.ObjectValueMust(
		map[string]attr.Type{"interval": types.BoolType},
		map[string]attr.Value{"interval": types.BoolValue(true)},
	)

	actual, diags := defaultVerify().overriddenBy(t.Context(), setting)

	assert.True(t, diags.HasError())
	assert.Equal(t, defaultVerify(), actual)
}

func TestNonNegativeDuration_ValidateString(t *testing.T) {
	cases := []struct {
		name          string
		value         types.String
		expectedValid bool
	}{
		{
			name:          "seconds",
			value:         types.StringValue("3s"),
			expectedValid: true,
		},
		{
			name:          "zero",
			value:         types.StringValue("0s"),
			expectedValid: true,
		},
		{
			name:          "a negative duration",
			value:         types.StringValue("-1s"),
			expectedValid: false,
		},
		{
			name:          "not a duration",
			value:         types.StringValue("three seconds"),
			expectedValid: false,
		},
		{
			name:          "null",
			value:         types.StringNull(),
			expectedValid: true,
		},
		{
			name:          "unknown",
			value:         types.StringUnknown(),
			expectedValid: true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := validator.StringRequest{
				Path:        path.Root("interval"),
				ConfigValue: testCase.value,
			}
			resp := &validator.StringResponse{}

			nonNegativeDuration{}.ValidateString(t.Context(), request, resp)

			assert.Equal(t, testCase.expectedValid, !resp.Diagnostics.HasError())
		})
	}
}

func TestNonNegativeDuration_DescribesWhatItAccepts(t *testing.T) {
	actual := nonNegativeDuration{}.MarkdownDescription(t.Context())

	assert.Equal(t, "a duration of 0 or more, such as 3s or 500ms", actual)
}
