package provider

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// memberInState is an element of a listed group's members.
type memberInState struct {
	UUID        string `tfsdk:"uuid"`
	AccountID   string `tfsdk:"account_id"`
	DisplayName string `tfsdk:"display_name"`
	Nickname    string `tfsdk:"nickname"`
}

// groupInState is an element of groups.
type groupInState struct {
	Slug                    string          `tfsdk:"slug"`
	Name                    string          `tfsdk:"name"`
	Permission              *string         `tfsdk:"permission"`
	AutoAdd                 bool            `tfsdk:"auto_add"`
	EmailForwardingDisabled bool            `tfsdk:"email_forwarding_disabled"`
	Members                 []memberInState `tfsdk:"members"`
}

func TestGroupsOf_HoldsWhatBitbucketAnswers(t *testing.T) {
	defaultAccess, forwardingDisabled := "read", true
	cases := []struct {
		name     string
		listed   models.GroupV1
		expected groupInState
	}{
		{
			name: "a group with default access and a member, whose emails are not forwarded",
			listed: models.GroupV1{
				Slug:                    "developers",
				Name:                    "Developers",
				Permission:              &defaultAccess,
				AutoAdd:                 true,
				EmailForwardingDisabled: &forwardingDisabled,
				Members: []models.AccountV1{
					{
						UUID:        "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
						AccountID:   "557058:0b9e1b2d",
						DisplayName: "Jane Doe",
						Nickname:    "jane",
					},
				},
			},
			expected: groupInState{
				Slug:                    "developers",
				Name:                    "Developers",
				Permission:              &defaultAccess,
				AutoAdd:                 true,
				EmailForwardingDisabled: true,
				Members: []memberInState{
					{
						UUID:        "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
						AccountID:   "557058:0b9e1b2d",
						DisplayName: "Jane Doe",
						Nickname:    "jane",
					},
				},
			},
		},
		{
			name: "a group without default access or members that was never updated",
			listed: models.GroupV1{
				Slug: "guests",
				Name: "Guests",
			},
			expected: groupInState{
				Slug:    "guests",
				Name:    "Guests",
				Members: []memberInState{},
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			groups, diags := groupsOf([]models.GroupV1{testCase.listed})
			require.Empty(t, diags)

			var actual []groupInState
			require.Empty(t, groups.ElementsAs(t.Context(), &actual, false))
			assert.Equal(t, []groupInState{testCase.expected}, actual)
		})
	}
}
