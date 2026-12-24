package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// groupMembershipType is the resource's type, the same as DrFaust92's.
const groupMembershipType = "bitbucket_group_membership"

// groupMembershipModel is bitbucket_group_membership's arguments and attributes.
type groupMembershipModel struct {
	// Workspace is the workspace the group is in.
	Workspace types.String `tfsdk:"workspace"`
	// GroupSlug is the slug of the group the account is a member of.
	GroupSlug types.String `tfsdk:"group_slug"`
	// UUID is the member's account UUID, in braces.
	UUID types.String `tfsdk:"uuid"`
	// Slug is DrFaust92's attribute, which it never sets: always empty.
	Slug types.String `tfsdk:"slug"`
	// resourceSettings are the membership's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*groupMembershipResource)(nil)

// groupMembershipResource is bitbucket_group_membership.
type groupMembershipResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newGroupMembershipResource is bitbucket_group_membership.
func newGroupMembershipResource() resource.Resource {
	return &groupMembershipResource{}
}

// groupMembershipImportID is the membership's import id, DrFaust92's form too.
func groupMembershipImportID() importID {
	return importID{
		resourceType: groupMembershipType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "group_slug"},
			{attribute: "uuid", uuid: true},
		},
	}
}

func (r *groupMembershipResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = groupMembershipType
}

func (r *groupMembershipResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: fmt.Sprintf("An account's membership of a group, which Bitbucket's older 1.0 API manages: the "+
			"current 2.0 API has no call for a group's members. A create refuses an account the group has already, and "+
			"names the membership's import id. A member removed outside Terraform shows in the next plan, which adds it "+
			"again; one added there shows in no plan, but `bitbucket_groups` lists every member. %s %s", groupsReadOnly, groupScopes),
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace": workspaceAttribute(),
			"group_slug": schema.StringAttribute{
				MarkdownDescription: "The group's slug, as `bitbucket_group` gives it. Changing it makes a new membership.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The member's account UUID in braces, in lowercase, as Bitbucket answers it. Changing it " +
					"makes a new membership.",
				Required:      true,
				Validators:    []validator.String{accountUUID()},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "Always empty, as Bitbucket gives a membership no slug. Kept for configurations written " +
					"for DrFaust92/bitbucket, which read it; a later major version removes it.",
				DeprecationMessage: "slug is always empty; stop reading it.",
				Computed:           true,
				Default:            stringdefault.StaticString(""),
			},
		}),
	}
}

func (r *groupMembershipResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out.
func (r *groupMembershipResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
}

func (r *groupMembershipResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupMembershipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel, diags := r.data.withTimeout(ctx, "create", plan.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, group, uuid := plan.Workspace.ValueString(), plan.GroupSlug.ValueString(), plan.UUID.ValueString()
	_, err := r.data.client.Groups.AddMember(ctx, workspace, group, uuid)
	if isAlreadyMember(err) {
		resp.Diagnostics.Append(groupMembershipImportID().alreadyThere(plan.name(), workspace, group, uuid))
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot add %s", plan.name()), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(r.readBack(ctx, plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *groupMembershipResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state groupMembershipModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, group, uuid := state.Workspace.ValueString(), state.GroupSlug.ValueString(), state.UUID.ValueString()
	members, err := r.data.client.Groups.ListMembers(ctx, workspace, group)
	if err != nil && !errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the members of group %s", group), err, r.data.credential))
		return
	}

	if listedMember(members, uuid) == "" {
		fields := map[string]any{
			"workspace":  workspace,
			"group_slug": group,
			"uuid":       uuid,
		}
		if err != nil {
			fields["error"] = err.Error()
		}

		removeMissing(ctx, resp, "group membership", fields)
		return
	}

	// An import leaves slug null, which the schema's default makes empty only in a plan.
	state.Slug = types.StringValue("")
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update saves the plan: every argument makes a new membership, so only verify and timeouts, which
// Bitbucket does not hold, change in place.
func (r *groupMembershipResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan groupMembershipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Delete removes the member. Removing an account that is no member succeeds, and a group that is gone
// answers 404, which counts as removed.
func (r *groupMembershipResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state groupMembershipModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot remove %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.Groups.RemoveMember(ctx, state.Workspace.ValueString(), state.GroupSlug.ValueString(), state.UUID.ValueString())
	})...)
}

func (r *groupMembershipResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	groupMembershipImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_group_membership through a moved block.
func (r *groupMembershipResource) MoveState(context.Context) []resource.StateMover {
	return groupMembershipConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_group_membership after a provider switch.
func (r *groupMembershipResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return groupMembershipConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *groupMembershipResource) importForm() importID {
	return groupMembershipImportID()
}

// readBack reads the group's members after the add until they list the account.
func (r *groupMembershipResource) readBack(ctx context.Context, plan groupMembershipModel) diag.Diagnostics {
	workspace, group, uuid := plan.Workspace.ValueString(), plan.GroupSlug.ValueString(), plan.UUID.ValueString()
	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		uuid,
		func(ctx context.Context) (string, error) {
			members, err := r.data.client.Groups.ListMembers(ctx, workspace, group)

			return listedMember(members, uuid), err
		},
		func(listed string) checks {
			var c checks
			c.addString("uuid", plan.UUID, listed)

			return c
		},
	)

	return diags
}

// name names the membership in messages: "member {0b9e...} of group developers".
func (m groupMembershipModel) name() string {
	return fmt.Sprintf("member %s of group %s", m.UUID.ValueString(), m.GroupSlug.ValueString())
}

// listedMember returns the UUID of the member of members that uuid names, in any case, or "".
func listedMember(members []models.AccountV1, uuid string) string {
	index := slices.IndexFunc(members, func(member models.AccountV1) bool {
		return strings.EqualFold(member.UUID, uuid)
	})
	if index < 0 {
		return ""
	}

	return members[index].UUID
}

// isAlreadyMember reports whether err is Bitbucket's 409 to an account the group has already.
func isAlreadyMember(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict
}

// groupMembershipConversion converts DrFaust92's bitbucket_group_membership: its id is dropped, and
// its slug, which it never sets, stays empty.
func groupMembershipConversion() drfaust92Conversion[groupMembershipModel] {
	return drfaust92Conversion[groupMembershipModel]{
		typeName:     groupMembershipType,
		identifiedBy: []string{"workspace", "group_slug", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (groupMembershipModel, diag.Diagnostics) {
			return groupMembershipModel{
				Workspace:        old.WorkspaceAt("workspace"),
				GroupSlug:        old.StringAt("group_slug"),
				UUID:             old.StringAt("uuid"),
				Slug:             types.StringValue(""),
				resourceSettings: noSettings(ctx),
			}, nil
		},
	}
}
