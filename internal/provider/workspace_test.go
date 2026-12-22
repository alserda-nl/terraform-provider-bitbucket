package provider

import (
	"maps"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestEveryResource_PlansTheProvidersWorkspaceWhereItLeavesItOut(t *testing.T) {
	cases := []struct {
		name          string
		ofProvider    any
		configured    any
		stated        any
		expected      any
		expectedError string
	}{
		{
			name:       "a create without a workspace",
			ofProvider: "acme",
			configured: nil,
			stated:     nil,
			expected:   "acme",
		},
		{
			name:       "a create with a workspace of its own",
			ofProvider: "acme",
			configured: "other",
			stated:     nil,
			expected:   "other",
		},
		{
			name:       "a create whose own workspace is known only after apply",
			ofProvider: "acme",
			configured: tftypes.UnknownValue,
			stated:     nil,
			expected:   tftypes.UnknownValue,
		},
		{
			name:       "an update without a workspace",
			ofProvider: "acme",
			configured: nil,
			stated:     "acme",
			expected:   "acme",
		},
		{
			name:       "an update with a workspace of its own",
			ofProvider: "acme",
			configured: "other",
			stated:     "other",
			expected:   "other",
		},
		{
			name:          "an update after the provider's workspace changed",
			ofProvider:    "other",
			configured:    nil,
			stated:        "acme",
			expectedError: "Workspace differs from the provider's",
		},
		{
			name:          "a create without a workspace anywhere",
			ofProvider:    nil,
			configured:    nil,
			stated:        nil,
			expectedError: "Missing workspace",
		},
		{
			name:          "an update after the provider's workspace went",
			ofProvider:    nil,
			configured:    nil,
			stated:        "acme",
			expectedError: "Missing workspace",
		},
	}

	for _, testCase := range cases {
		server, schemas := configuredServer(t, "https://api.bitbucket.org", testCase.ofProvider)
		types := typesWithAWorkspace(t, schemas.ResourceSchemas, "bitbucket_user_ssh_key")
		for _, typeName := range types {
			t.Run(typeName+"/"+testCase.name, func(t *testing.T) {
				objectType := schemas.ResourceSchemas[typeName].ValueType().(tftypes.Object)

				resp := planWithWorkspace(t, server, typeName, objectType, testCase.configured, testCase.stated)

				if testCase.expectedError != "" {
					assert.Contains(t, workspaceErrors(resp.Diagnostics), testCase.expectedError)
					return
				}

				assert.Empty(t, workspaceErrors(resp.Diagnostics))
				assert.NotContains(t, resp.RequiresReplace, tftypes.NewAttributePath().WithAttributeName("workspace"))
				assert.Equal(t, workspaceValue(testCase.expected), workspaceOf(t, resp.PlannedState, objectType))
			})
		}
	}
}

func TestEveryDataSource_ReadsTheProvidersWorkspaceWhereItLeavesItOut(t *testing.T) {
	fake := fakebitbucket.New(t)
	fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("other")))
	cases := []struct {
		name          string
		ofProvider    any
		configured    any
		expected      any
		expectedError string
	}{
		{
			name:       "without a workspace",
			ofProvider: "acme",
			configured: nil,
			expected:   "acme",
		},
		{
			name:       "with a workspace of its own",
			ofProvider: "acme",
			configured: "other",
			expected:   "other",
		},
		{
			name:          "without a workspace anywhere",
			ofProvider:    nil,
			configured:    nil,
			expectedError: "Missing workspace",
		},
	}

	for _, testCase := range cases {
		server, schemas := configuredServer(t, fake.URL, testCase.ofProvider)
		types := typesWithAWorkspace(t, schemas.DataSourceSchemas, "bitbucket_current_user", "bitbucket_user", "bitbucket_webhook_events")
		for _, typeName := range types {
			t.Run(typeName+"/"+testCase.name, func(t *testing.T) {
				objectType := schemas.DataSourceSchemas[typeName].ValueType().(tftypes.Object)

				resp, err := server.ReadDataSource(t.Context(), &tfprotov6.ReadDataSourceRequest{
					TypeName: typeName,
					Config:   dynamicValue(t, nullsBut(objectType, map[string]tftypes.Value{"workspace": workspaceValue(testCase.configured)})),
				})
				require.NoError(t, err)

				if testCase.expectedError != "" {
					require.Len(t, resp.Diagnostics, 1, "nothing is read without a workspace")
					assert.Equal(t, []string{testCase.expectedError}, workspaceErrors(resp.Diagnostics))
					return
				}

				require.Empty(t, resp.Diagnostics)
				assert.Equal(t, workspaceValue(testCase.expected), workspaceOf(t, resp.State, objectType))
			})
		}
	}
}

func TestRunners_NameTheProvidersWorkspaceInTheImportTheyAskFor(t *testing.T) {
	server, schemas := configuredServer(t, "https://api.bitbucket.org", "acme")
	cases := []struct {
		typeName string
		expected string
	}{
		{
			typeName: workspacePipelineRunnerType,
			expected: "terraform import 'bitbucket_workspace_pipeline_runner.<name>' 'acme/{<runner UUID>}'",
		},
		{
			typeName: repositoryPipelineRunnerType,
			expected: "terraform import 'bitbucket_repository_pipeline_runner.<name>' 'acme/<repository>/{<runner UUID>}'",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.typeName, func(t *testing.T) {
			objectType := schemas.ResourceSchemas[testCase.typeName].ValueType().(tftypes.Object)

			resp := planWithWorkspace(t, server, testCase.typeName, objectType, nil, nil)

			require.Len(t, resp.Diagnostics, 1)
			assert.Contains(t, resp.Diagnostics[0].Detail, testCase.expected)
		})
	}
}

func TestProvider_ConfigureRefusesAWorkspaceTerraformDoesNotKnowYet(t *testing.T) {
	clearEnvironment(t)

	resp := configure(t.Context(), t, map[string]tftypes.Value{"workspace": workspaceValue(tftypes.UnknownValue)})

	require.Len(t, resp.Diagnostics, 1)
	assert.Equal(t, "Unknown workspace", resp.Diagnostics[0].Summary())
	assert.Equal(t, path.Root("workspace"), pathOf(resp.Diagnostics[0]))
}

// configuredServer returns the provider's server as Terraform runs it, with its schemas, configured with
// the fake's API token, endpoint and workspace.
func configuredServer(t *testing.T, endpoint string, workspace any) (tfprotov6.ProviderServer, *tfprotov6.GetProviderSchemaResponse) {
	t.Helper()

	server, err := providerserver.NewProtocol6WithError(&bitbucketProvider{version: "test"})()
	require.NoError(t, err)
	schemas, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	require.NoError(t, err)

	block := nullsBut(schemas.Provider.ValueType().(tftypes.Object), map[string]tftypes.Value{
		"email":     tftypes.NewValue(tftypes.String, fakebitbucket.Email),
		"api_token": tftypes.NewValue(tftypes.String, fakebitbucket.APIToken),
		"endpoint":  tftypes.NewValue(tftypes.String, endpoint),
		"workspace": workspaceValue(workspace),
	})
	resp, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{Config: dynamicValue(t, block)})
	require.NoError(t, err)
	require.Empty(t, resp.Diagnostics)

	return server, schemas
}

// typesWithAWorkspace returns the types in schemas that have a workspace, which every one but without has.
func typesWithAWorkspace(t *testing.T, schemas map[string]*tfprotov6.Schema, without ...string) []string {
	t.Helper()

	var with, others []string
	for _, typeName := range slices.Sorted(maps.Keys(schemas)) {
		if _, has := schemas[typeName].ValueType().(tftypes.Object).AttributeTypes["workspace"]; has {
			with = append(with, typeName)
		} else {
			others = append(others, typeName)
		}
	}
	require.Equal(t, without, others, "the types without a workspace")

	return with
}

// planWithWorkspace plans an object of typeName whose configuration has the workspace configured and an
// interval for verify, which its state, holding the workspace stated, lacks: a create when stated is nil.
func planWithWorkspace(
	t *testing.T,
	server tfprotov6.ProviderServer,
	typeName string,
	objectType tftypes.Object,
	configured any,
	stated any,
) *tfprotov6.PlanResourceChangeResponse {
	t.Helper()

	verify := nullsBut(objectType.AttributeTypes["verify"].(tftypes.Object), map[string]tftypes.Value{
		"interval": tftypes.NewValue(tftypes.String, "1s"),
	})
	config := nullsBut(objectType, map[string]tftypes.Value{"workspace": workspaceValue(configured), "verify": verify})
	prior := tftypes.NewValue(objectType, nil)
	proposed := config
	if stated != nil {
		prior = nullsBut(objectType, map[string]tftypes.Value{"workspace": workspaceValue(stated)})
	}
	if stated != nil && configured == nil {
		// Terraform proposes the state's value for an attribute the configuration leaves out.
		proposed = nullsBut(objectType, map[string]tftypes.Value{"workspace": workspaceValue(stated), "verify": verify})
	}

	resp, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         typeName,
		PriorState:       dynamicValue(t, prior),
		ProposedNewState: dynamicValue(t, proposed),
		Config:           dynamicValue(t, config),
	})
	require.NoError(t, err)

	return resp
}

// workspaceValue returns a workspace as Terraform holds it: its name, nil for one left out, or
// tftypes.UnknownValue.
func workspaceValue(workspace any) tftypes.Value {
	return tftypes.NewValue(tftypes.String, workspace)
}

// dynamicValue returns value as Terraform and a provider send it to each other.
func dynamicValue(t *testing.T, value tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()

	dynamic, err := tfprotov6.NewDynamicValue(value.Type(), value)
	require.NoError(t, err)

	return &dynamic
}

// workspaceOf returns the workspace of the object in value.
func workspaceOf(t *testing.T, value *tfprotov6.DynamicValue, objectType tftypes.Object) tftypes.Value {
	t.Helper()

	object, err := value.Unmarshal(objectType)
	require.NoError(t, err)
	var attributes map[string]tftypes.Value
	require.NoError(t, object.As(&attributes))

	return attributes["workspace"]
}

// workspaceErrors returns the summaries of the errors among diagnostics that are about workspace.
func workspaceErrors(diagnostics []*tfprotov6.Diagnostic) []string {
	var summaries []string
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == tfprotov6.DiagnosticSeverityError &&
			diagnostic.Attribute.Equal(tftypes.NewAttributePath().WithAttributeName("workspace")) {
			summaries = append(summaries, diagnostic.Summary)
		}
	}

	return summaries
}
