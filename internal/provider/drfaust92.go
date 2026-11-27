package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// drfaust92Conversion turns a DrFaust92 state entry into one of ours, both ways Terraform hands one
// over: a moved block calls MoveState, and a provider switch at the same address or `terraform state
// replace-provider` calls UpgradeState from version 0. A type we renamed, such as bitbucket_deployment
// or bitbucket_pipeline_ssh_key, arrives through a moved block only: a switch keeps DrFaust92's name.
//
//	func variableConversion() drfaust92Conversion[variableModel] {
//		return drfaust92Conversion[variableModel]{
//			typeName:     "bitbucket_repository_variable",
//			identifiedBy: []string{"workspace", "repository", "uuid"},
//			convert:      variableFromDrFaust92,
//		}
//	}
//
//	func (r *variableResource) MoveState(context.Context) []resource.StateMover {
//		return variableConversion().movers()
//	}
//
//	func (r *variableResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
//		return variableConversion().upgraders()
//	}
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
				if req.SourceTypeName != c.typeName || !strings.HasSuffix(strings.ToLower(req.SourceProviderAddress), drfaust92Address) {
					return
				}

				resp.Diagnostics.Append(c.convertInto(ctx, req.SourceRawState, &resp.TargetState)...)
			},
		},
	}
}

// upgraders returns the resource's UpgradeState, which converts an entry at version 0.
func (c drfaust92Conversion[T]) upgraders() map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{
		0: {
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				resp.Diagnostics.Append(c.convertInto(ctx, req.RawState, &resp.State)...)
			},
		},
	}
}

// convertInto converts an entry as Terraform stored it and sets target to the result. An error stops
// the plan and leaves target, and with it the entry, as it was, so the next plan tries again.
func (c drfaust92Conversion[T]) convertInto(ctx context.Context, raw *tfprotov6.RawState, target *tfsdk.State) diag.Diagnostics {
	converted := tfsdk.State{Schema: target.Schema}
	diags := c.convertTo(ctx, raw, &converted)
	if !diags.HasError() {
		target.Raw = converted.Raw
	}

	return diags
}

// convertTo converts an entry as Terraform stored it into state, and refuses one that leaves an
// identifying attribute null.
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
	name := "DrFaust92's entry"
	if id := s.String("id"); !id.IsNull() {
		name += " " + id.ValueString()
	}

	return name
}

// String returns a string attribute, null when it is missing, empty or not a string.
func (s drfaust92State) String(name string) types.String {
	value, ok := s[name].(string)
	if !ok || value == "" {
		return types.StringNull()
	}

	return types.StringValue(value)
}

// Bool returns a bool attribute, null when it is missing or not a bool.
func (s drfaust92State) Bool(name string) types.Bool {
	value, ok := s[name].(bool)
	if !ok {
		return types.BoolNull()
	}

	return types.BoolValue(value)
}

// Int64 returns a whole-number attribute, null when it is missing or not a whole number.
func (s drfaust92State) Int64(name string) types.Int64 {
	number, ok := s[name].(json.Number)
	if !ok {
		return types.Int64Null()
	}

	value, err := number.Int64()
	if err != nil {
		return types.Int64Null()
	}

	return types.Int64Value(value)
}

// WorkspaceAndRepository splits DrFaust92's "workspace/slug" form of a repository into our two
// attributes; both are null when the attribute does not have that form. It reads that form only: a
// deployment's "workspace/slug:{uuid}" needs a split of its own.
//
//	"acme/website"  -> "acme", "website"
func (s drfaust92State) WorkspaceAndRepository(name string) (types.String, types.String) {
	workspace, repository, found := strings.Cut(s.String(name).ValueString(), "/")
	if !found || workspace == "" || repository == "" || strings.Contains(repository, "/") {
		return types.StringNull(), types.StringNull()
	}

	return types.StringValue(workspace), types.StringValue(repository)
}
