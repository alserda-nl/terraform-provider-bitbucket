package provider

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	_ resource.ResourceWithMoveState    = (*objectResource)(nil)
	_ resource.ResourceWithUpgradeState = (*objectResource)(nil)
)

func TestReadDrFaust92State_ReadsOnlyAJSONEntry(t *testing.T) {
	cases := []struct {
		name          string
		raw           *tfprotov6.RawState
		expected      drfaust92State
		expectedError string
	}{
		{
			name:     "an entry",
			raw:      &tfprotov6.RawState{JSON: []byte(`{"owner": "acme", "size": 12}`)},
			expected: drfaust92State{"owner": "acme", "size": json.Number("12")},
		},
		{
			name:          "no entry",
			raw:           nil,
			expectedError: "the entry holds no JSON state, which Terraform has written since 0.12",
		},
		{
			name:          "the flat form of Terraform before 0.12",
			raw:           &tfprotov6.RawState{Flatmap: map[string]string{"owner": "acme"}},
			expectedError: "the entry holds no JSON state, which Terraform has written since 0.12",
		},
		{
			name:          "JSON that does not parse",
			raw:           &tfprotov6.RawState{JSON: []byte(`{"owner": `)},
			expectedError: "reading the entry: unexpected EOF",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, err := readDrFaust92State(testCase.raw)

			if testCase.expectedError != "" {
				assert.EqualError(t, err, testCase.expectedError)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestDrFaust92State_ReadsLeniently(t *testing.T) {
	state := drfaust92State{
		"name":       "deploy",
		"empty":      "",
		"is_private": true,
		"size":       json.Number("12"),
		"fraction":   json.Number("1.5"),
		"version":    "2",
		"label":      "v2",
	}

	assert.Equal(t, types.StringValue("deploy"), state.StringAt("name"))
	assert.Equal(t, types.StringNull(), state.StringAt("empty"), "the SDK's empty string is null")
	assert.Equal(t, types.StringNull(), state.StringAt("missing"))
	assert.Equal(t, types.StringNull(), state.StringAt("is_private"), "a value of another type is null")

	assert.Equal(t, types.BoolValue(true), state.BoolAt("is_private"))
	assert.Equal(t, types.BoolNull(), state.BoolAt("missing"))

	assert.Equal(t, types.Int64Value(12), state.Int64At("size"))
	assert.Equal(t, types.Int64Null(), state.Int64At("fraction"))
	assert.Equal(t, types.Int64Null(), state.Int64At("missing"))
	assert.Equal(t, types.Int64Value(2), state.Int64At("version"), "a whole number kept as a string")
	assert.Equal(t, types.Int64Null(), state.Int64At("label"))
}

func TestDrFaust92State_WorkspaceAndRepository(t *testing.T) {
	cases := []struct {
		name               string
		value              any
		expectedWorkspace  types.String
		expectedRepository types.String
	}{
		{
			name:               "a workspace and a slug",
			value:              "acme/website",
			expectedWorkspace:  types.StringValue("acme"),
			expectedRepository: types.StringValue("website"),
		},
		{
			name:               "a workspace in capitals, which comes out in lowercase as every resource takes it",
			value:              "Acme/website",
			expectedWorkspace:  types.StringValue("acme"),
			expectedRepository: types.StringValue("website"),
		},
		{
			name:               "a slug alone",
			value:              "website",
			expectedWorkspace:  types.StringNull(),
			expectedRepository: types.StringNull(),
		},
		{
			name:               "a part too many",
			value:              "acme/website/extra",
			expectedWorkspace:  types.StringNull(),
			expectedRepository: types.StringNull(),
		},
		{
			name:               "an empty repository half",
			value:              "acme/",
			expectedWorkspace:  types.StringNull(),
			expectedRepository: types.StringNull(),
		},
		{
			name:               "an empty workspace half",
			value:              "/website",
			expectedWorkspace:  types.StringNull(),
			expectedRepository: types.StringNull(),
		},
		{
			name:               "missing",
			value:              nil,
			expectedWorkspace:  types.StringNull(),
			expectedRepository: types.StringNull(),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			state := drfaust92State{"repository": testCase.value}

			actualWorkspace, actualRepository := state.WorkspaceAndRepository("repository")

			assert.Equal(t, testCase.expectedWorkspace, actualWorkspace)
			assert.Equal(t, testCase.expectedRepository, actualRepository)
		})
	}
}

func TestDrFaust92State_NumberAt(t *testing.T) {
	state := drfaust92State{"key_id": "12345678", "empty": "", "label": "ci"}

	assert.Equal(t, types.Int64Value(12345678), state.NumberAt("key_id"))
	assert.Equal(t, types.Int64Null(), state.NumberAt("empty"))
	assert.Equal(t, types.Int64Null(), state.NumberAt("label"), "text that is no number is null")
}

func TestDrFaust92State_WorkspaceAt(t *testing.T) {
	state := drfaust92State{"workspace": "Acme", "empty": ""}

	assert.Equal(t, types.StringValue("acme"), state.WorkspaceAt("workspace"))
	assert.Equal(t, types.StringNull(), state.WorkspaceAt("empty"))
}

func TestDrFaust92State_Deployment(t *testing.T) {
	cases := []struct {
		name                string
		value               any
		expectedWorkspace   types.String
		expectedRepository  types.String
		expectedEnvironment types.String
	}{
		{
			name:                "DrFaust92's workspace/slug:{uuid}",
			value:               "Acme/website:{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
			expectedWorkspace:   types.StringValue("acme"),
			expectedRepository:  types.StringValue("website"),
			expectedEnvironment: types.StringValue("{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"),
		},
		{
			name:                "an environment in capitals, as the configuration must write it in lowercase",
			value:               "acme/website:{0B9E1B2D-6B4C-4C5F-9F4E-1A2B3C4D5E6F}",
			expectedWorkspace:   types.StringValue("acme"),
			expectedRepository:  types.StringValue("website"),
			expectedEnvironment: types.StringValue("{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"),
		},
		{
			name:                "no environment",
			value:               "acme/website",
			expectedWorkspace:   types.StringNull(),
			expectedRepository:  types.StringNull(),
			expectedEnvironment: types.StringNull(),
		},
		{
			name:                "an environment that is not a UUID in braces",
			value:               "acme/website:production",
			expectedWorkspace:   types.StringNull(),
			expectedRepository:  types.StringNull(),
			expectedEnvironment: types.StringNull(),
		},
		{
			name:                "no workspace",
			value:               "website:{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
			expectedWorkspace:   types.StringNull(),
			expectedRepository:  types.StringNull(),
			expectedEnvironment: types.StringNull(),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			state := drfaust92State{"deployment": testCase.value}

			actualWorkspace, actualRepository, actualEnvironment := state.WorkspaceRepositoryAndEnvironment("deployment")

			assert.Equal(t, testCase.expectedWorkspace, actualWorkspace)
			assert.Equal(t, testCase.expectedRepository, actualRepository)
			assert.Equal(t, testCase.expectedEnvironment, actualEnvironment)
		})
	}
}

func (r *objectResource) MoveState(context.Context) []resource.StateMover {
	return objectConversion().movers()
}

func (r *objectResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return objectConversion().upgraders()
}

// objectConversion converts DrFaust92's made-up bitbucket_test_object, which names the workspace owner.
func objectConversion() drfaust92Conversion[objectModel] {
	return drfaust92Conversion[objectModel]{
		typeName:     "bitbucket_test_object",
		identifiedBy: []string{"workspace", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (objectModel, diag.Diagnostics) {
			return objectModel{
				Workspace:        old.StringAt("owner"),
				Name:             old.StringAt("name"),
				Secret:           old.StringAt("secret"),
				UUID:             old.StringAt("uuid"),
				URL:              types.StringNull(),
				resourceSettings: noSettings(ctx),
			}, nil
		},
	}
}

// drfaust92Entry is a state entry of the made-up bitbucket_test_object as DrFaust92's SDK writes one:
// the workspace under owner, an id the provider made, and "" for the secret it was never given.
const drfaust92Entry = `{
  "id": "acme/deploy",
  "owner": "acme",
  "name": "deploy",
  "secret": "",
  "uuid": "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
  "fork_policy": "no_forks"
}`

// convertedEntry is drfaust92Entry as both routes convert it, every attribute of ours included.
func convertedEntry() map[string]any {
	return map[string]any{
		"workspace": "acme",
		"name":      "deploy",
		"secret":    nil,
		"uuid":      "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}",
		"url":       nil,
		"verify":    nil,
		"timeouts":  nil,
	}
}

func TestDrFaust92Conversion_MovesDrFaust92sEntry(t *testing.T) {
	cases := []struct {
		name    string
		address string
	}{
		{
			name:    "from the registry, in DrFaust92's capitals",
			address: "registry.terraform.io/DrFaust92/bitbucket",
		},
		{
			name:    "from another host",
			address: "terraform.example.com/drfaust92/bitbucket",
		},
		{
			name:    "under our address, at DrFaust92's version, as terraform state replace-provider leaves it",
			address: "registry.terraform.io/alserda-nl/bitbucket",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := testServer(t)

			resp, err := server.MoveResourceState(t.Context(), &tfprotov6.MoveResourceStateRequest{
				SourceProviderAddress: testCase.address,
				SourceTypeName:        "bitbucket_test_object",
				SourceSchemaVersion:   0,
				SourceState:           &tfprotov6.RawState{JSON: []byte(drfaust92Entry)},
				TargetTypeName:        "bitbucket_test_object",
			})
			require.NoError(t, err)

			require.Empty(t, summaries(resp.Diagnostics))
			assert.Equal(t, convertedEntry(), decodeObject(t, server, resp.TargetState))
		})
	}
}

func TestDrFaust92Conversion_LeavesAnotherProvidersEntry(t *testing.T) {
	cases := []struct {
		name          string
		address       string
		typeName      string
		schemaVersion int64
	}{
		{
			name:     "another provider's entry of the same type",
			address:  "registry.terraform.io/hashicorp/random",
			typeName: "bitbucket_test_object",
		},
		{
			name:     "DrFaust92's entry of another type",
			address:  "registry.terraform.io/drfaust92/bitbucket",
			typeName: "bitbucket_repository",
		},
		{
			name:          "an entry of ours, past DrFaust92's version",
			address:       "registry.terraform.io/alserda-nl/bitbucket",
			typeName:      "bitbucket_test_object",
			schemaVersion: 1,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := testServer(t)

			resp, err := server.MoveResourceState(t.Context(), &tfprotov6.MoveResourceStateRequest{
				SourceProviderAddress: testCase.address,
				SourceTypeName:        testCase.typeName,
				SourceSchemaVersion:   testCase.schemaVersion,
				SourceState:           &tfprotov6.RawState{JSON: []byte(drfaust92Entry)},
				TargetTypeName:        "bitbucket_test_object",
			})
			require.NoError(t, err)

			require.Equal(t, []string{"Unable to Move Resource State"}, summaries(resp.Diagnostics), "the framework's error: nothing moved it")
			assert.Equal(t, tfprotov6.DiagnosticSeverityError, resp.Diagnostics[0].Severity)
			assert.Contains(t, resp.Diagnostics[0].Detail, testCase.address)
		})
	}
}

func TestDrFaust92Conversion_UpgradesAnEntryAtVersion0(t *testing.T) {
	server := testServer(t)

	resp, err := server.UpgradeResourceState(t.Context(), &tfprotov6.UpgradeResourceStateRequest{
		TypeName: "bitbucket_test_object",
		Version:  0,
		RawState: &tfprotov6.RawState{JSON: []byte(drfaust92Entry)},
	})
	require.NoError(t, err)

	require.Empty(t, summaries(resp.Diagnostics))
	assert.Equal(t, convertedEntry(), decodeObject(t, server, resp.UpgradedState))
}

func TestDrFaust92Conversion_StopsAtAnEntryItCannotConvert(t *testing.T) {
	cases := []struct {
		name           string
		entry          string
		expectedDetail string
	}{
		{
			name:           "JSON that does not parse",
			entry:          `{"owner": `,
			expectedDetail: "reading the entry: unexpected EOF",
		},
		{
			name:  "an entry without its uuid",
			entry: `{"id": "acme/deploy", "owner": "acme", "name": "deploy", "secret": ""}`,
			expectedDetail: "DrFaust92's entry acme/deploy has no uuid, which identifies the object; " +
				"the state stays as it was, and nothing was created.",
		},
		{
			name:  "an entry with an empty uuid, as DrFaust92's SDK writes one never set",
			entry: `{"id": "acme/deploy", "owner": "acme", "name": "deploy", "uuid": ""}`,
			expectedDetail: "DrFaust92's entry acme/deploy has no uuid, which identifies the object; " +
				"the state stays as it was, and nothing was created.",
		},
		{
			name:  "an entry whose uuid is not a string",
			entry: `{"id": "acme/deploy", "owner": "acme", "name": "deploy", "uuid": 12345}`,
			expectedDetail: "DrFaust92's entry acme/deploy has no uuid, which identifies the object; " +
				"the state stays as it was, and nothing was created.",
		},
		{
			name:  "an entry without the owner our workspace comes from",
			entry: `{"id": "acme/deploy", "name": "deploy", "uuid": "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"}`,
			expectedDetail: "DrFaust92's entry acme/deploy has no workspace, which identifies the object; " +
				"the state stays as it was, and nothing was created.",
		},
		{
			name:  "an entry without the id that names it",
			entry: `{"owner": "acme", "name": "deploy"}`,
			expectedDetail: "DrFaust92's entry has no uuid, which identifies the object; " +
				"the state stays as it was, and nothing was created.",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := testServer(t)
			entry := &tfprotov6.RawState{JSON: []byte(testCase.entry)}

			moved, err := server.MoveResourceState(t.Context(), &tfprotov6.MoveResourceStateRequest{
				SourceProviderAddress: "registry.terraform.io/drfaust92/bitbucket",
				SourceTypeName:        "bitbucket_test_object",
				SourceState:           entry,
				TargetTypeName:        "bitbucket_test_object",
			})
			require.NoError(t, err)

			upgraded, err := server.UpgradeResourceState(t.Context(), &tfprotov6.UpgradeResourceStateRequest{
				TypeName: "bitbucket_test_object",
				Version:  0,
				RawState: entry,
			})
			require.NoError(t, err)

			assert.Nil(t, moved.TargetState, "nothing moved")
			assert.Nil(t, upgraded.UpgradedState, "nothing upgraded")

			for _, diagnostics := range [][]*tfprotov6.Diagnostic{moved.Diagnostics, upgraded.Diagnostics} {
				require.Equal(t, []string{"Cannot convert DrFaust92's bitbucket_test_object"}, summaries(diagnostics))
				assert.Equal(t, testCase.expectedDetail, diagnostics[0].Detail)
			}
		})
	}
}

func TestDrFaust92Conversion_ReturnsOnlyTheErrorOfAConvertThatFails(t *testing.T) {
	schemaResp := &resource.SchemaResponse{}
	(&objectResource{}).Schema(t.Context(), resource.SchemaRequest{}, schemaResp)
	state := tfsdk.State{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(t.Context()), nil),
	}

	failed := diag.Diagnostics{diag.NewErrorDiagnostic("Cannot read fork_policy", `fork_policy is "maybe"`)}
	conversion := drfaust92Conversion[objectModel]{
		typeName:     "bitbucket_test_object",
		identifiedBy: []string{"workspace", "uuid"},
		convert: func(context.Context, drfaust92State) (objectModel, diag.Diagnostics) {
			return objectModel{}, failed
		},
	}

	actual := conversion.convertTo(t.Context(), &tfprotov6.RawState{JSON: []byte(drfaust92Entry)}, &state)

	assert.Equal(t, failed, actual)
	assert.True(t, state.Raw.IsNull(), "nothing converted")
}

// testServer is the provider with the test resource, as Terraform talks to it.
func testServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()

	server, err := testFactories(newObjectStore())["bitbucket"]()
	require.NoError(t, err)

	return server
}

// decodeObject returns the test resource's attributes from a state Terraform received: a null one
// as nil, and any other as its string, which only a string attribute has.
func decodeObject(t *testing.T, server tfprotov6.ProviderServer, state *tfprotov6.DynamicValue) map[string]any {
	t.Helper()

	schemas, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	require.NoError(t, err)

	value, err := state.Unmarshal(schemas.ResourceSchemas["bitbucket_test_object"].ValueType())
	require.NoError(t, err)

	var attributes map[string]tftypes.Value
	require.NoError(t, value.As(&attributes))

	decoded := map[string]any{}
	for name, attribute := range attributes {
		decoded[name] = nil
		if attribute.IsNull() {
			continue
		}

		var text string
		require.NoError(t, attribute.As(&text), name)
		decoded[name] = text
	}

	return decoded
}

// summaries returns the diagnostics' summaries, which a failed assertion prints where it would print
// the diagnostics' addresses.
func summaries(diagnostics []*tfprotov6.Diagnostic) []string {
	texts := make([]string, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		texts = append(texts, diagnostic.Summary)
	}

	return texts
}
