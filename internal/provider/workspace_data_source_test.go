package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestWorkspaceDataSource_ReadFillsTheAttributes(t *testing.T) {
	source := &workspaceDataSource{
		workspaces: stubWorkspaces{
			workspace: &models.Workspace{
				UUID:      "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
				Slug:      "acme",
				Name:      "Acme Inc.",
				IsPrivate: true,
			},
		},
	}

	resp := readWorkspace(t, source, "ACME")

	require.Empty(t, resp.Diagnostics)

	var actual workspaceModel
	require.Empty(t, resp.State.Get(t.Context(), &actual))
	assert.Equal(
		t,
		workspaceModel{
			Workspace: types.StringValue("ACME"),
			ID:        types.StringValue("{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"),
			Slug:      types.StringValue("acme"),
			Name:      types.StringValue("Acme Inc."),
			IsPrivate: types.BoolValue(true),
		},
		actual,
	)
}

func TestWorkspaceDataSource_ReadNamesTheWorkspaceItCannotRead(t *testing.T) {
	cases := []struct {
		name            string
		workspace       string
		expectedSummary string
	}{
		{
			name:            "a workspace that is not there",
			workspace:       "nobody",
			expectedSummary: `Cannot read workspace "nobody"`,
		},
		{
			name:            "an empty workspace",
			workspace:       "",
			expectedSummary: `Cannot read workspace ""`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			source := &workspaceDataSource{
				workspaces: stubWorkspaces{err: errors.New("bitbucket: GET /2.0/workspaces/nobody: 404 Not Found")},
			}

			resp := readWorkspace(t, source, testCase.workspace)

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, testCase.expectedSummary, resp.Diagnostics[0].Summary())
			assert.Equal(t, "bitbucket: GET /2.0/workspaces/nobody: 404 Not Found", resp.Diagnostics[0].Detail())
		})
	}
}

// stubWorkspaces stands in for Bitbucket: it answers every read with workspace, or fails with err.
type stubWorkspaces struct {
	// workspace is the answer to every read.
	workspace *models.Workspace
	// err, when set, is the error of every read.
	err error
}

func (s stubWorkspaces) Get(context.Context, string) (*models.Workspace, error) {
	return s.workspace, s.err
}

// readWorkspace runs the data source's Read as Terraform would, with workspace as its argument.
func readWorkspace(t *testing.T, source *workspaceDataSource, workspace string) *datasource.ReadResponse {
	t.Helper()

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
