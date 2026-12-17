package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
)

func TestBranchRestrictionName_NamesTheKindAndBranchesOnceKnown(t *testing.T) {
	cases := []struct {
		name        string
		restriction branchRestrictionModel
		expected    string
	}{
		{
			name: "a restriction on a pattern",
			restriction: branchRestrictionModel{
				ID:              types.Int64Value(42),
				Kind:            types.StringValue("push"),
				BranchMatchKind: types.StringValue("glob"),
				Pattern:         types.StringValue("main"),
			},
			expected: "branch restriction 42 (push on main)",
		},
		{
			name: "a restriction on a branch type",
			restriction: branchRestrictionModel{
				ID:              types.Int64Value(42),
				Kind:            types.StringValue("delete"),
				BranchMatchKind: types.StringValue("branching_model"),
				BranchType:      types.StringValue("release"),
			},
			expected: "branch restriction 42 (delete on the release branches)",
		},
		{
			name: "an imported restriction before its first read",
			restriction: branchRestrictionModel{
				ID:   types.Int64Value(42),
				Kind: types.StringNull(),
			},
			expected: "branch restriction 42",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.expected, testCase.restriction.name())
		})
	}
}
