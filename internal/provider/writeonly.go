package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// writeOnly is a secret's write-only argument, such as value_wo, and the version that sends it
// again, value_wo_version. Terraform keeps the argument out of the plan and the state.
type writeOnly struct {
	// name is the argument's name, which ends in _wo.
	name string
}

// version is the name of the argument's version: value_wo_version.
func (w writeOnly) version() string {
	return fmt.Sprintf("%s_version", w.name)
}

// attributes returns the argument, described by description and checked by validators, and its
// version; each requires the other.
func (w writeOnly) attributes(description string, validators ...validator.String) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		w.name: schema.StringAttribute{
			MarkdownDescription: description,
			Optional:            true,
			Sensitive:           true,
			WriteOnly:           true,
			Validators:          append(validators, stringvalidator.AlsoRequires(path.MatchRoot(w.version()))),
		},
		w.version(): schema.Int64Attribute{
			MarkdownDescription: fmt.Sprintf("A number to change, such as raise by one, whenever `%s` should be sent again. Required with `%s`.", w.name, w.name),
			Optional:            true,
			Validators:          []validator.Int64{int64validator.AlsoRequires(path.MatchRoot(w.name))},
		},
	}
}

// value returns the argument from the configuration, as Terraform leaves it out of the plan.
func (w writeOnly) value(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) types.String {
	var value types.String
	diags.Append(config.GetAttribute(ctx, path.Root(w.name), &value)...)

	return value
}
