package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
)

func TestNewKeyReplaces_ReplacesANewKeyButNotANewComment(t *testing.T) {
	cases := []struct {
		name     string
		stated   types.String
		planned  types.String
		expected bool
	}{
		{
			name:     "a new comment",
			stated:   types.StringValue("ssh-ed25519 AAAAC3Nza laptop"),
			planned:  types.StringValue("ssh-ed25519 AAAAC3Nza ci"),
			expected: false,
		},
		{
			name:     "a comment added to an imported key",
			stated:   types.StringValue("ssh-ed25519 AAAAC3Nza"),
			planned:  types.StringValue("ssh-ed25519 AAAAC3Nza ci"),
			expected: false,
		},
		{
			name:     "a new key",
			stated:   types.StringValue("ssh-ed25519 AAAAC3Nza ci"),
			planned:  types.StringValue("ssh-ed25519 AAAAC3Nzb ci"),
			expected: true,
		},
		{
			name:     "a key not known yet",
			stated:   types.StringValue("ssh-ed25519 AAAAC3Nza ci"),
			planned:  types.StringUnknown(),
			expected: true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var resp stringplanmodifier.RequiresReplaceIfFuncResponse
			newKeyReplaces(t.Context(), planmodifier.StringRequest{StateValue: testCase.stated, PlanValue: testCase.planned}, &resp)

			assert.Equal(t, testCase.expected, resp.RequiresReplace)
		})
	}
}

func TestDeployKeyName_NamesAKeyByItsLabelOrItsNumber(t *testing.T) {
	cases := []struct {
		name     string
		key      deployKeyModel
		expected string
	}{
		{
			name:     "a label",
			key:      deployKeyModel{Label: types.StringValue("ci"), KeyID: types.Int64Value(12345678)},
			expected: "deploy key ci",
		},
		{
			name:     "a number without a label",
			key:      deployKeyModel{Label: types.StringNull(), KeyID: types.Int64Value(12345678)},
			expected: "deploy key 12345678",
		},
		{
			name:     "neither yet",
			key:      deployKeyModel{Label: types.StringNull(), KeyID: types.Int64Unknown()},
			expected: "deploy key",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.expected, testCase.key.name())
		})
	}
}
