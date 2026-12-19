package provider

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

// unknownUserUUID is a UUID no account of the fake has.
const unknownUserUUID = "{11111111-2222-4333-8444-555555555555}"

func TestCurrentUserDataSource_ReadNamesTheCallThatFailed(t *testing.T) {
	cases := []struct {
		name            string
		path            string
		status          int
		expectedSummary string
		expectedDetail  string
	}{
		{
			name:            "the account, with the credential refused",
			path:            "/2.0/user",
			status:          http.StatusUnauthorized,
			expectedSummary: "Cannot read the credential's account",
			expectedDetail:  "The provider logged in with the fake's API token.",
		},
		{
			name:            "the addresses",
			path:            "/2.0/user/emails",
			status:          http.StatusForbidden,
			expectedSummary: "Cannot list the email addresses of the credential's account",
			expectedDetail:  "403 Forbidden",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := fakebitbucket.New(t)
			answering := clientWithAnswer(
				t,
				fake,
				func(r *http.Request) bool { return r.URL.Path == testCase.path },
				testCase.status,
				`{"type":"error","error":{"message":"refused"}}`,
			)
			source := &currentUserDataSource{data: &providerData{client: answering, credential: "the fake's API token"}}

			resp := readDataSource(t, source, nil)

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, testCase.expectedSummary, resp.Diagnostics[0].Summary())
			assert.Contains(t, resp.Diagnostics[0].Detail(), testCase.expectedDetail)
		})
	}
}

func TestUserDataSource_ReadSaysNoAccountHasAnUnknownUUID(t *testing.T) {
	fake := fakebitbucket.New(t)
	source := &userDataSource{data: &providerData{client: fakeClient(t, fake), credential: "the fake's API token"}}

	resp := readDataSource(t, source, map[string]tftypes.Value{"uuid": tftypes.NewValue(tftypes.String, unknownUserUUID)})

	require.Len(t, resp.Diagnostics, 1)
	assert.Equal(t, "User not found", resp.Diagnostics[0].Summary())
	assert.Equal(t, "No Bitbucket account has the UUID {11111111-2222-4333-8444-555555555555}.", resp.Diagnostics[0].Detail())
}

func TestUserDataSource_ReadNamesAnotherFailure(t *testing.T) {
	fake := fakebitbucket.New(t)
	answering := clientWithAnswer(
		t,
		fake,
		func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/2.0/users/") },
		http.StatusForbidden,
		`{"type":"error","error":{"message":"refused"}}`,
	)
	source := &userDataSource{data: &providerData{client: answering, credential: "the fake's API token"}}

	resp := readDataSource(t, source, map[string]tftypes.Value{"uuid": tftypes.NewValue(tftypes.String, unknownUserUUID)})

	require.Len(t, resp.Diagnostics, 1)
	assert.Equal(t, "Cannot read user {11111111-2222-4333-8444-555555555555}", resp.Diagnostics[0].Summary())
	assert.Contains(t, resp.Diagnostics[0].Detail(), "403 Forbidden")
}

func TestUserDataSource_ValidateConfigWarnsWhenADisplayNameIsSet(t *testing.T) {
	cases := []struct {
		name        string
		displayName tftypes.Value
		expected    diag.Diagnostics
	}{
		{
			name:        "none set",
			displayName: tftypes.NewValue(tftypes.String, nil),
			expected:    nil,
		},
		{
			name:        "one set",
			displayName: tftypes.NewValue(tftypes.String, "Someone Else"),
			expected: diag.Diagnostics{diag.NewAttributeWarningDiagnostic(
				path.Root("display_name"),
				"display_name does nothing",
				"The data source reads the account's display name, whatever the configuration sets. Remove display_name: "+
					"a later major version refuses it.",
			)},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			source := &userDataSource{}
			config := dataSourceConfig(t, source, map[string]tftypes.Value{
				"uuid":         tftypes.NewValue(tftypes.String, unknownUserUUID),
				"display_name": testCase.displayName,
			})
			resp := &datasource.ValidateConfigResponse{}

			source.ValidateConfig(t.Context(), datasource.ValidateConfigRequest{Config: config}, resp)

			assert.Equal(t, testCase.expected, resp.Diagnostics)
		})
	}
}

func TestPipelineOIDCDataSources_ReadNamesAnAnswerThatIsNotA200(t *testing.T) {
	cases := []struct {
		name            string
		source          func(*providerData) datasource.DataSource
		pathSuffix      string
		expectedSummary string
	}{
		{
			name: "the configuration",
			source: func(data *providerData) datasource.DataSource {
				return &pipelineOIDCConfigDataSource{data: data}
			},
			pathSuffix:      "/.well-known/openid-configuration",
			expectedSummary: "Cannot read the OpenID Connect configuration of workspace acme",
		},
		{
			name: "the keys",
			source: func(data *providerData) datasource.DataSource {
				return &pipelineOIDCKeysDataSource{data: data}
			},
			pathSuffix:      "/keys.json",
			expectedSummary: "Cannot read the OpenID Connect keys of workspace acme",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := fakebitbucket.New(t)
			fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
			answering := clientWithAnswer(
				t,
				fake,
				func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, testCase.pathSuffix) },
				http.StatusForbidden,
				`{"type":"error","error":{"message":"refused"}}`,
			)
			source := testCase.source(&providerData{client: answering, credential: "the fake's API token"})

			resp := readDataSource(t, source, map[string]tftypes.Value{"workspace": tftypes.NewValue(tftypes.String, "acme")})

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, testCase.expectedSummary, resp.Diagnostics[0].Summary())
			assert.Contains(t, resp.Diagnostics[0].Detail(), "403 Forbidden")
		})
	}
}
