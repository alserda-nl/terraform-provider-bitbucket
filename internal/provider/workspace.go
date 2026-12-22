package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// workspaceDescription describes the workspace of a resource or data source.
const workspaceDescription = "The workspace's slug, as in bitbucket.org/acme, or its UUID in braces. Left out, it is the " +
	"provider's `workspace`."

// planWorkspace plans the provider's workspace for an object whose configuration leaves it out, and
// refuses one whose state holds another. Each resource in a workspace calls it first in its ModifyPlan.
func planWorkspace(ctx context.Context, data *providerData, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	attribute := path.Root("workspace")
	var configured, stated types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, attribute, &configured)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, attribute, &stated)...)
	if resp.Diagnostics.HasError() || !configured.IsNull() {
		return
	}

	if !stated.IsNull() && data.workspace == "" {
		resp.Diagnostics.AddAttributeError(attribute, "Missing workspace", fmt.Sprintf(
			"The object is in workspace %[1]s, which neither the object nor its provider block names: set workspace = %[1]q on "+
				"the object, or use a provider block with that workspace.",
			stated.ValueString(),
		))
		return
	}

	planned := data.workspaceOr(configured, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !stated.IsNull() && !stated.Equal(planned) {
		resp.Diagnostics.AddAttributeError(attribute, "Workspace differs from the provider's", fmt.Sprintf(
			"The object is in workspace %[1]s and leaves workspace out, so it takes the provider's, which is %[2]s. The "+
				"provider moves no object to another workspace: set workspace = %[1]q on the object, or use a provider block "+
				"with that workspace. Write it as it is here: a workspace's slug and its UUID count as two workspaces.",
			stated.ValueString(), planned.ValueString(),
		))
		return
	}

	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, attribute, planned)...)
}

// workspaceOr returns the configured workspace, or the provider's where the configuration leaves it out,
// and adds an error when neither names one.
func (d *providerData) workspaceOr(configured types.String, diags *diag.Diagnostics) types.String {
	if !configured.IsNull() {
		return configured
	}
	if d.workspace == "" {
		diags.AddAttributeError(
			path.Root("workspace"),
			"Missing workspace",
			"workspace is set neither here nor in the provider block. Set it in one of the two: the workspace's slug, as in "+
				"bitbucket.org/acme, or its UUID in braces.",
		)
	}

	return types.StringValue(d.workspace)
}
