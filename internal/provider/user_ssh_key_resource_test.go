package provider

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The UUIDs of the SSH key's entries.
const (
	accountUUIDOfKey = "{2c4e6a8b-1d3f-4a5c-8e7b-9d1f3a5c7e9b}"
	sshKeyUUID       = "{7e9b1d3f-5a7c-4e9b-8d1f-3a5c7e9b1d3f}"
)

func TestUserSSHKeyConversion_ConvertsDrFaust92sSSHKey(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected userSSHKeyModel
	}{
		{
			name: "a key of 2.51.0 with its comment, which kept no expiry",
			entry: `{"comment": "laptop@example.com", "id": "` + accountUUIDOfKey + `/` + sshKeyUUID + `",
				"key": "ssh-ed25519 AAAAC3Nza laptop@example.com", "label": "laptop", "user": "` + accountUUIDOfKey + `",
				"uuid": "` + sshKeyUUID + `"}`,
			expected: userSSHKeyModel{
				User:             types.StringValue(accountUUIDOfKey),
				Key:              types.StringValue("ssh-ed25519 AAAAC3Nza laptop@example.com"),
				Label:            types.StringValue("laptop"),
				Comment:          types.StringValue("laptop@example.com"),
				ExpiresOn:        types.StringNull(),
				Fingerprint:      types.StringNull(),
				LastUsed:         types.StringNull(),
				UUID:             types.StringValue(sshKeyUUID),
				resourceSettings: noSettings(t.Context()),
			},
		},
		{
			name: "a key of 2.57.0 with an expiry and a use, without a label or comment",
			entry: `{"comment": "", "expires_on": "2027-02-01T04:59:59+00:00", "fingerprint": "q1w2e3r4", "id": "` +
				accountUUIDOfKey + `/` + sshKeyUUID + `", "key": "ssh-ed25519 AAAAC3Nza", "label": "",
				"last_used": "2026-12-01T10:00:00+00:00", "user": "` + accountUUIDOfKey + `", "uuid": "` + sshKeyUUID + `"}`,
			expected: userSSHKeyModel{
				User:             types.StringValue(accountUUIDOfKey),
				Key:              types.StringValue("ssh-ed25519 AAAAC3Nza"),
				Label:            types.StringNull(),
				Comment:          types.StringValue(""),
				ExpiresOn:        types.StringValue("2027-02-01T04:59:59+00:00"),
				Fingerprint:      types.StringValue("q1w2e3r4"),
				LastUsed:         types.StringValue("2026-12-01T10:00:00+00:00"),
				UUID:             types.StringValue(sshKeyUUID),
				resourceSettings: noSettings(t.Context()),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := userSSHKeyConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestKeptExpiry_KeepsTheStatedTextWhileItNamesTheAnsweredTime(t *testing.T) {
	answered := time.Date(2027, 2, 1, 4, 59, 59, 789000000, time.UTC)

	cases := []struct {
		name     string
		stated   types.String
		answered *time.Time
		expected types.String
	}{
		{
			name:     "the same time in another zone",
			stated:   types.StringValue("2027-01-31T23:59:59.789-05:00"),
			answered: &answered,
			expected: types.StringValue("2027-01-31T23:59:59.789-05:00"),
		},
		{
			name:     "another time",
			stated:   types.StringValue("2027-01-31T23:59:59-05:00"),
			answered: &answered,
			expected: types.StringValue("2027-02-01T04:59:59.789Z"),
		},
		{
			name:     "a date for an expiry Bitbucket answers at its midnight",
			stated:   types.StringValue("2027-02-01"),
			answered: new(time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)),
			expected: types.StringValue("2027-02-01"),
		},
		{
			name:     "no expiry stated, as after an import",
			stated:   types.StringNull(),
			answered: &answered,
			expected: types.StringValue("2027-02-01T04:59:59.789Z"),
		},
		{
			name:     "no expiry answered",
			stated:   types.StringValue("2027-02-01"),
			answered: nil,
			expected: types.StringNull(),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := keptExpiry(testCase.stated, testCase.answered)

			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestSameExpiry_ComparesTimesNotText(t *testing.T) {
	cases := []struct {
		name     string
		one      types.String
		other    types.String
		expected bool
	}{
		{
			name:     "a date and its midnight in UTC",
			one:      types.StringValue("2027-02-01"),
			other:    types.StringValue("2027-02-01T00:00:00Z"),
			expected: true,
		},
		{
			name:     "the same time in two zones",
			one:      types.StringValue("2027-01-31T23:59:59-05:00"),
			other:    types.StringValue("2027-02-01T04:59:59+00:00"),
			expected: true,
		},
		{
			name:     "two times",
			one:      types.StringValue("2027-02-01"),
			other:    types.StringValue("2027-02-02"),
			expected: false,
		},
		{
			name:     "both null",
			one:      types.StringNull(),
			other:    types.StringNull(),
			expected: true,
		},
		{
			name:     "an expiry and none",
			one:      types.StringValue("2027-02-01"),
			other:    types.StringNull(),
			expected: false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := sameExpiry(testCase.one, testCase.other)

			assert.Equal(t, testCase.expected, actual)
		})
	}
}
