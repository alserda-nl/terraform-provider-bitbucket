package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// knownHostUUID is the UUID of the known host's entries.
const knownHostUUID = "{3a5c7e9b-1d3f-4e5a-9c7e-1b3d5f7a9c1e}"

func TestPipelineSSHKnownHostConversion_ConvertsDrFaust92sKnownHost(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected pipelineSSHKnownHostModel
	}{
		{
			name: "a known host with its key's block",
			entry: `{"hostname": "git.example.com", "id": "Acme/website/` + knownHostUUID + `", "public_key": [{"key": "AAAAC3Nza",
				"key_type": "ssh-ed25519", "md5_fingerprint": "md5:01:02", "sha256_fingerprint": "SHA256:q1w2"}],
				"repository": "website", "uuid": "` + knownHostUUID + `", "workspace": "Acme"}`,
			expected: pipelineSSHKnownHostModel{
				Workspace:  types.StringValue("acme"),
				Repository: types.StringValue("website"),
				Hostname:   types.StringValue("git.example.com"),
				PublicKey: types.ObjectValueMust(knownHostKeyTypes, map[string]attr.Value{
					"key_type":           types.StringValue("ssh-ed25519"),
					"key":                types.StringValue("AAAAC3Nza"),
					"md5_fingerprint":    types.StringValue("md5:01:02"),
					"sha256_fingerprint": types.StringValue("SHA256:q1w2"),
				}),
				UUID:             types.StringValue(knownHostUUID),
				resourceSettings: noSettings(t.Context()),
			},
		},
		{
			name: "a known host without a key's block, which DrFaust92 requires but its state may lack",
			entry: `{"hostname": "git.example.com", "id": "acme/website/` + knownHostUUID + `", "public_key": [],
				"repository": "website", "uuid": "` + knownHostUUID + `", "workspace": "acme"}`,
			expected: pipelineSSHKnownHostModel{
				Workspace:        types.StringValue("acme"),
				Repository:       types.StringValue("website"),
				Hostname:         types.StringValue("git.example.com"),
				PublicKey:        types.ObjectNull(knownHostKeyTypes),
				UUID:             types.StringValue(knownHostUUID),
				resourceSettings: noSettings(t.Context()),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := pipelineSSHKnownHostConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}
