package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// drfaust92Address is the end of DrFaust92's provider address, registry.terraform.io/drfaust92/bitbucket,
// in lowercase. The host is not compared: terraform-plugin-framework's documentation recommends
// ignoring it unless a request needs it to tell providers apart.
const drfaust92Address = "/drfaust92/bitbucket"

// ourAddress is the end of our own provider's address, which terraform state replace-provider gives
// DrFaust92's entries while they keep its schema version 0.
const ourAddress = "/alserda-nl/bitbucket"

// drfaust92Conversion turns a state entry of DrFaust92's, the community provider DrFaust92/bitbucket
// that users move from, into one of ours, both ways Terraform hands one
// over: a moved block calls MoveState, and a provider switch at the same address or `terraform state
// replace-provider` calls UpgradeState from version 0. A type we renamed, such as bitbucket_deployment
// or bitbucket_pipeline_ssh_key, arrives through a moved block on every route: a switch keeps its name.
// The test resource's objectConversion, in drfaust92_test.go, shows how a resource uses it.
type drfaust92Conversion[T any] struct {
	// typeName is DrFaust92's type, such as bitbucket_deployment for our bitbucket_deployment_environment.
	typeName string
	// identifiedBy are our attributes that identify the object. A conversion that leaves one null is
	// refused: the read after it could not find the object, and the plan would create it again.
	identifiedBy []string
	// convert reads the attributes the resource needs from DrFaust92's entry. What it leaves null,
	// the read that follows fills in.
	convert func(context.Context, drfaust92State) (T, diag.Diagnostics)
}

// movers returns the resource's MoveState: it converts an entry of DrFaust92's type, and leaves any
// other source to terraform-plugin-framework, which then answers that nothing could move it.
func (c drfaust92Conversion[T]) movers() []resource.StateMover {
	return []resource.StateMover{
		{
			StateMover: func(ctx context.Context, req resource.MoveStateRequest, resp *resource.MoveStateResponse) {
				if req.SourceTypeName != c.typeName || !fromDrFaust92(req.SourceProviderAddress, req.SourceSchemaVersion) {
					return
				}

				resp.Diagnostics.Append(c.convertTo(ctx, req.SourceRawState, &resp.TargetState)...)
			},
		},
	}
}

// fromDrFaust92 reports whether an entry under address at version was written by DrFaust92's provider:
// under its address, or under ours at its version 0, after terraform state replace-provider.
func fromDrFaust92(address string, version int64) bool {
	address = strings.ToLower(address)

	return strings.HasSuffix(address, drfaust92Address) || (strings.HasSuffix(address, ourAddress) && version == 0)
}

// upgraders returns the resource's UpgradeState, which converts an entry at version 0.
func (c drfaust92Conversion[T]) upgraders() map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{
		0: {
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				resp.Diagnostics.Append(c.convertTo(ctx, req.RawState, &resp.State)...)
			},
		},
	}
}

// convertTo converts an entry as Terraform stored it into state, and refuses one that leaves an
// identifying attribute null. On an error Terraform keeps the entry as it was, so the next plan tries again.
func (c drfaust92Conversion[T]) convertTo(ctx context.Context, raw *tfprotov6.RawState, state *tfsdk.State) diag.Diagnostics {
	summary := fmt.Sprintf("Cannot convert DrFaust92's %s", c.typeName)

	old, err := readDrFaust92State(raw)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError(summary, err.Error())
		return diags
	}

	model, diags := c.convert(ctx, old)
	if !diags.HasError() {
		diags.Append(state.Set(ctx, model)...)
		diags.Append(c.refuseNullIdentifier(ctx, *state, summary, old)...)
	}

	return diags
}

// refuseNullIdentifier returns an error for the first identifying attribute state holds as null,
// naming old's entry: Terraform shows a moved block's conversion error with no address.
func (c drfaust92Conversion[T]) refuseNullIdentifier(ctx context.Context, state tfsdk.State, summary string, old drfaust92State) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, name := range c.identifiedBy {
		var value attr.Value
		diags.Append(state.GetAttribute(ctx, path.Root(name), &value)...)
		if value == nil || value.IsNull() {
			diags.AddError(
				summary,
				fmt.Sprintf("%s has no %s, which identifies the object; the state stays as it was, and nothing was created.", old.entry(), name),
			)
			return diags
		}
	}

	return diags
}

// drfaust92State is a DrFaust92 resource's state entry, read leniently: DrFaust92's releases differ
// in their attributes, so a missing attribute is null rather than an error, and its SDK writes "" for
// an argument that was never set, which is null here too.
type drfaust92State map[string]any

// readDrFaust92State decodes an entry from the JSON Terraform stores; numbers stay exact.
func readDrFaust92State(raw *tfprotov6.RawState) (drfaust92State, error) {
	if raw == nil || len(raw.JSON) == 0 {
		return nil, errors.New("the entry holds no JSON state, which Terraform has written since 0.12")
	}

	decoder := json.NewDecoder(bytes.NewReader(raw.JSON))
	decoder.UseNumber()

	var state drfaust92State
	if err := decoder.Decode(&state); err != nil {
		return nil, fmt.Errorf("reading the entry: %w", err)
	}

	return state, nil
}

// entry names the entry by its id attribute, which every DrFaust92 entry has: "DrFaust92's entry acme/website".
func (s drfaust92State) entry() string {
	if id := s.StringAt("id"); !id.IsNull() {
		return fmt.Sprintf("DrFaust92's entry %s", id.ValueString())
	}

	return "DrFaust92's entry"
}

// StringAt returns a string attribute, null when it is missing, empty or not a string.
func (s drfaust92State) StringAt(name string) types.String {
	value, ok := s[name].(string)
	if !ok || value == "" {
		return types.StringNull()
	}

	return types.StringValue(value)
}

// TextAt returns a string attribute as StringAt does, but keeps an empty one: for an attribute whose
// empty value Bitbucket answers too, such as a repository's language.
func (s drfaust92State) TextAt(name string) types.String {
	value, ok := s[name].(string)
	if !ok {
		return types.StringNull()
	}

	return types.StringValue(value)
}

// BlockAt returns the one entry of a block DrFaust92 keeps as a list of at most one, such as
// restrictions, and nil when the list is missing or empty: old.BlockAt("restrictions").BoolAt("admin_only").
func (s drfaust92State) BlockAt(name string) drfaust92State {
	entries, _ := s[name].([]any)
	if len(entries) == 0 {
		return nil
	}

	entry, _ := entries[0].(map[string]any)

	return entry
}

// MapAt returns a map attribute, such as a fork's parent, nil when it is missing or not a map:
// old.MapAt("parent").StringAt("slug").
func (s drfaust92State) MapAt(name string) drfaust92State {
	entries, _ := s[name].(map[string]any)

	return entries
}

// StringSetAt returns the strings of a set DrFaust92 keeps as a list, such as a webhook's events, null
// when the list is missing or holds no string.
func (s drfaust92State) StringSetAt(name string) (types.Set, diag.Diagnostics) {
	listed, _ := s[name].([]any)
	var values []attr.Value
	for _, value := range listed {
		if text, ok := value.(string); ok {
			values = append(values, types.StringValue(text))
		}
	}

	return stringSetOrNull(values)
}

// BlockStringSetAt returns the string field of each block DrFaust92 keeps in a list, such as the slug of
// a restriction's groups, as a set, null when there is none.
func (s drfaust92State) BlockStringSetAt(name, field string) (types.Set, diag.Diagnostics) {
	blocks, _ := s[name].([]any)
	var values []attr.Value
	for _, block := range blocks {
		held, _ := block.(map[string]any)
		if text, ok := held[field].(string); ok {
			values = append(values, types.StringValue(text))
		}
	}

	return stringSetOrNull(values)
}

// stringSetOrNull returns values as a set of strings, null when there is none.
func stringSetOrNull(values []attr.Value) (types.Set, diag.Diagnostics) {
	if len(values) == 0 {
		return types.SetNull(types.StringType), nil
	}

	return types.SetValue(types.StringType, values)
}

// BoolAt returns a bool attribute, null when it is missing or not a bool.
func (s drfaust92State) BoolAt(name string) types.Bool {
	value, ok := s[name].(bool)
	if !ok {
		return types.BoolNull()
	}

	return types.BoolValue(value)
}

// Int64At returns a whole-number attribute, also one kept as a string, such as value_wo_version; null
// when it is missing or not a whole number.
func (s drfaust92State) Int64At(name string) types.Int64 {
	var text string
	switch value := s[name].(type) {
	case json.Number:
		text = value.String()
	case string:
		text = value
	default:
		return types.Int64Null()
	}

	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return types.Int64Null()
	}

	return types.Int64Value(value)
}

// NumberAt returns a whole number DrFaust92 keeps as a string, such as a branch restriction's id, null
// when it is missing or not a whole number.
func (s drfaust92State) NumberAt(name string) types.Int64 {
	number, err := strconv.ParseInt(s.StringAt(name).ValueString(), 10, 64)
	if err != nil {
		return types.Int64Null()
	}

	return types.Int64Value(number)
}

// WorkspaceAt returns a workspace's slug attribute in lowercase, as every resource takes it, null as
// StringAt gives it.
func (s drfaust92State) WorkspaceAt(name string) types.String {
	workspace := s.StringAt(name)
	if workspace.IsNull() {
		return workspace
	}

	return types.StringValue(strings.ToLower(workspace.ValueString()))
}

// WorkspaceAndRepository splits DrFaust92's "workspace/slug" form of a repository into our two
// attributes, the workspace in lowercase; both are null when the attribute does not have that form.
//
//	"acme/website"  -> "acme", "website"
func (s drfaust92State) WorkspaceAndRepository(name string) (types.String, types.String) {
	return splitRepository(s.StringAt(name).ValueString())
}

// WorkspaceRepositoryAndEnvironment splits DrFaust92's "workspace/slug:{uuid}" form of a deployment
// environment into the workspace and the environment's UUID, both in lowercase, and the repository;
// all three are null when the attribute does not have that form.
//
//	"acme/website:{0b9e...}"  -> "acme", "website", "{0b9e...}"
func (s drfaust92State) WorkspaceRepositoryAndEnvironment(name string) (types.String, types.String, types.String) {
	repository, environment, found := strings.Cut(s.StringAt(name).ValueString(), ":")
	workspace, slug := splitRepository(repository)
	if !found || workspace.IsNull() || !bracedUUID.MatchString(environment) {
		return types.StringNull(), types.StringNull(), types.StringNull()
	}

	return workspace, slug, types.StringValue(strings.ToLower(environment))
}

// splitRepository splits DrFaust92's "workspace/slug" into the workspace, in lowercase, and the slug;
// both are null when value does not have that form.
func splitRepository(value string) (types.String, types.String) {
	workspace, repository, found := strings.Cut(value, "/")
	if !found || workspace == "" || repository == "" || strings.Contains(repository, "/") {
		return types.StringNull(), types.StringNull()
	}

	return types.StringValue(strings.ToLower(workspace)), types.StringValue(repository)
}
