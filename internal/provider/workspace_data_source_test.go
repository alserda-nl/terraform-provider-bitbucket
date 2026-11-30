package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestWorkspaceDataSource_ReadFillsTheAttributes(t *testing.T) {
	cases := []struct {
		name      string
		isPrivate bool
		expected  workspaceModel
	}{
		{
			name:      "a private workspace",
			isPrivate: true,
			expected: workspaceModel{
				Workspace: types.StringValue("ACME"),
				ID:        types.StringValue("{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"),
				Slug:      types.StringValue("acme"),
				Name:      types.StringValue("Acme Inc."),
				IsPrivate: types.BoolValue(true),
			},
		},
		{
			name:      "a public workspace",
			isPrivate: false,
			expected: workspaceModel{
				Workspace: types.StringValue("ACME"),
				ID:        types.StringValue("{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"),
				Slug:      types.StringValue("acme"),
				Name:      types.StringValue("Acme Inc."),
				IsPrivate: types.BoolValue(false),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := fakebitbucket.New(t)
			workspace := fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme"))
			workspace.UUID = "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"
			workspace.Name = "Acme Inc."
			workspace.IsPrivate = testCase.isPrivate
			fake.SeedWorkspace(workspace)

			resp := readWorkspace(t, fake, "ACME")

			require.Empty(t, resp.Diagnostics)

			var actual workspaceModel
			require.Empty(t, resp.State.Get(t.Context(), &actual))
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestWorkspaceDataSource_ReadNamesTheWorkspaceItCannotRead(t *testing.T) {
	cases := []struct {
		name             string
		workspace        string
		expectedSummary  string
		expectedDetail   string
		expectedRequests int
	}{
		{
			name:             "a workspace that is not there",
			workspace:        "nobody",
			expectedSummary:  `Cannot read workspace "nobody"`,
			expectedDetail:   "bitbucket: GET /2.0/workspaces/nobody: 404 Not Found: No workspace with identifier 'nobody'.",
			expectedRequests: 1,
		},
		{
			name:             "an empty workspace, which the client refuses without asking Bitbucket",
			workspace:        "",
			expectedSummary:  `Cannot read workspace ""`,
			expectedDetail:   `bitbucket: invalid option: the path /2.0/workspaces/ has a part that is empty, "." or ".."`,
			expectedRequests: 0,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := fakebitbucket.New(t)

			resp := readWorkspace(t, fake, testCase.workspace)

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, testCase.expectedSummary, resp.Diagnostics[0].Summary())
			assert.Equal(t, testCase.expectedDetail, resp.Diagnostics[0].Detail())
			assert.Len(t, fake.Requests(), testCase.expectedRequests)
		})
	}
}

// readWorkspace runs bitbucket_workspace's Read as Terraform would, with workspace as its argument,
// through a client on fake.
func readWorkspace(t *testing.T, fake *fakebitbucket.Server, workspace string) *datasource.ReadResponse {
	t.Helper()

	source := &workspaceDataSource{workspaces: fakeClient(t, fake).Workspaces}
	schemaResp := &datasource.SchemaResponse{}
	source.Schema(t.Context(), datasource.SchemaRequest{}, schemaResp)
	objectType := schemaResp.Schema.Type().TerraformType(t.Context()).(tftypes.Object)

	config := tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    nullsBut(objectType, map[string]tftypes.Value{"workspace": tftypes.NewValue(tftypes.String, workspace)}),
	}
	resp := &datasource.ReadResponse{
		State: tfsdk.State{
			Schema: schemaResp.Schema,
			Raw:    tftypes.NewValue(objectType, nil),
		},
	}
	source.Read(t.Context(), datasource.ReadRequest{Config: config}, resp)

	return resp
}
