package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// groupType is the resource's type, the same as DrFaust92's.
const groupType = "bitbucket_group"

// groupTaken is Bitbucket's refusal of a name another group of the workspace has.
const groupTaken = "A group with that name already exists."

// groupScopes says which scopes an API token needs for groups, as both group resources describe it.
const groupScopes = "An API token with the scopes `admin:workspace:bitbucket`, `read:permission:bitbucket`, " +
	"`write:permission:bitbucket` and `delete:permission:bitbucket` manages groups; `admin:workspace:bitbucket` alone " +
	"is not enough for a create or a delete."

// groupsReadOnly says why a workspace administered at admin.atlassian.com takes no group write.
const groupsReadOnly = "A workspace administered at admin.atlassian.com has its groups managed in Atlassian Administration " +
	"instead of the workspace's settings in Bitbucket, and the 1.0 API refuses every change to them."

// createdButNotSet says what happens to a group whose create succeeded and whose setting did not.
const createdButNotSet = "Bitbucket created the group. Terraform keeps it in the state as tainted, so the next apply " +
	"deletes it and creates it again."

// groupsReadOnlyWayOut says what to do once such a workspace refused a group write.
const groupsReadOnlyWayOut = "Make the change at admin.atlassian.com instead, and import a group or membership that is " +
	"there. To stop managing one without deleting it, take it out of the state with `terraform state rm` or a " +
	"`removed` block with `destroy = false`."

// groupModel is bitbucket_group's arguments and attributes.
type groupModel struct {
	// Workspace is the workspace the group is in.
	Workspace types.String `tfsdk:"workspace"`
	// Name is the group's name, from which Bitbucket makes its slug.
	Name types.String `tfsdk:"name"`
	// EmailForwardingDisabled turns email forwarding to the group's members off.
	EmailForwardingDisabled types.Bool `tfsdk:"email_forwarding_disabled"`
	// Slug names the group in Bitbucket's API.
	Slug types.String `tfsdk:"slug"`
	// resourceSettings are the group's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*groupResource)(nil)

// groupResource is bitbucket_group.
type groupResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newGroupResource is bitbucket_group.
func newGroupResource() resource.Resource {
	return &groupResource{}
}

// groupImportID is the group's import id, DrFaust92's form too.
func groupImportID() importID {
	return importID{
		resourceType: groupType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "slug"},
		},
	}
}

func (r *groupResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = groupType
}

func (r *groupResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: fmt.Sprintf("A group of a workspace. Bitbucket's older 1.0 API manages it, as the current 2.0 API "+
			"has no call that creates, changes or deletes a group. A create refuses a name the workspace has already, and "+
			"names the group's import id. %s %s", groupsReadOnly, groupScopes),
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace": workspaceAttribute(),
			"name": schema.StringAttribute{
				MarkdownDescription: "The group's name. Bitbucket makes the group's slug from it, and a new name a new slug.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"email_forwarding_disabled": schema.BoolAttribute{
				MarkdownDescription: "Whether email forwarding to the group's members is turned off; `false` by default.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "The group's slug, which names it in Bitbucket's API and in its import id. A group in a " +
					"workspace administered at admin.atlassian.com, which only an import or a move brings into Terraform, has " +
					"its UUID without braces as its slug.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{slugOfTheSameName{}},
			},
		}),
	}
}

func (r *groupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out.
func (r *groupResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
}

// Create makes the group, and then sets email_forwarding_disabled, as Bitbucket's create takes only the
// name. A failed setting leaves the group in the state, tainted, so the next apply replaces it.
func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupModel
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

	workspace := plan.Workspace.ValueString()
	created, err := r.data.client.Groups.Create(ctx, workspace, plan.Name.ValueString())
	if isGroupTaken(err) {
		resp.Diagnostics.Append(r.alreadyThere(ctx, plan, err))
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot create %s", plan.name()), err, r.data.credential))
		return
	}

	plan.Slug = types.StringValue(created.Slug)
	written := created
	if plan.EmailForwardingDisabled.ValueBool() {
		written, err = r.data.client.Groups.Update(ctx, workspace, created.Slug, plan.request())
		if err != nil {
			failed := callError(fmt.Sprintf("Cannot set email_forwarding_disabled of %s", plan.name()), err, r.data.credential)
			resp.Diagnostics.AddError(failed.Summary(), fmt.Sprintf("%s\n\n%s", failed.Detail(), createdButNotSet))
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			return
		}
	}

	resp.Diagnostics.Append(r.readBack(ctx, plan, written)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *groupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, slug := state.Workspace.ValueString(), state.Slug.ValueString()
	group, err := r.data.client.Groups.Get(ctx, workspace, slug)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "group", map[string]any{
			"workspace": workspace,
			"slug":      slug,
			"error":     err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read group %s", slug), err, r.data.credential))
		return
	}

	state.answered(group)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update sends the name and email_forwarding_disabled together, as Bitbucket sets a setting the update
// leaves out to false; a new name gives the group a new slug.
func (r *groupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if only {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		return
	}

	ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.data.client.Groups.Update(ctx, plan.Workspace.ValueString(), state.Slug.ValueString(), plan.request())
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update %s", state.name()), err, r.data.credential))
		return
	}

	plan.Slug = types.StringValue(updated.Slug)
	resp.Diagnostics.Append(r.readBack(ctx, plan, updated)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *groupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.Groups.Delete(ctx, state.Workspace.ValueString(), state.Slug.ValueString())
	})...)
}

func (r *groupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	groupImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_group through a moved block.
func (r *groupResource) MoveState(context.Context) []resource.StateMover {
	return groupConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_group after a provider switch.
func (r *groupResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return groupConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *groupResource) importForm() importID {
	return groupImportID()
}

// alreadyThere is the error of a create Bitbucket refused for a name the workspace has: it names the
// group's import id when the workspace's list shows the group, and otherwise Bitbucket's refusal.
func (r *groupResource) alreadyThere(ctx context.Context, plan groupModel, refusal error) diag.Diagnostic {
	workspace, name := plan.Workspace.ValueString(), plan.Name.ValueString()
	groups, err := r.data.client.Groups.List(ctx, workspace)
	index := slices.IndexFunc(groups, func(group models.GroupV1) bool {
		return group.Name == name
	})
	if err != nil || index < 0 {
		return callError(fmt.Sprintf("Cannot create %s", plan.name()), refusal, r.data.credential)
	}

	return groupImportID().alreadyThere(plan.name(), workspace, groups[index].Slug)
}

// readBack reads the group back after a write until it holds what was sent.
func (r *groupResource) readBack(ctx context.Context, plan groupModel, written *models.GroupV1) diag.Diagnostics {
	workspace, slug := plan.Workspace.ValueString(), plan.Slug.ValueString()
	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		written,
		func(ctx context.Context) (*models.GroupV1, error) {
			return r.data.client.Groups.Get(ctx, workspace, slug)
		},
		func(group *models.GroupV1) checks {
			var c checks
			c.addString("name", plan.Name, group.Name)
			c.addBool("email_forwarding_disabled", plan.EmailForwardingDisabled, forwardingDisabled(group))

			return c
		},
	)

	return diags
}

// request is the group's update: its name and email_forwarding_disabled.
func (m groupModel) request() models.GroupV1Request {
	return models.GroupV1Request{
		EmailForwardingDisabled: m.EmailForwardingDisabled.ValueBool(),
		Name:                    m.Name.ValueString(),
	}
}

// answered takes what Bitbucket holds of the group, for a read.
func (m *groupModel) answered(group *models.GroupV1) {
	m.Name = types.StringValue(group.Name)
	m.Slug = types.StringValue(group.Slug)
	m.EmailForwardingDisabled = types.BoolValue(forwardingDisabled(group))
}

// name names the group in messages: "group developers".
func (m groupModel) name() string {
	return fmt.Sprintf("group %s", m.Name.ValueString())
}

// forwardingDisabled returns a group's email forwarding setting, which Bitbucket answers as null until
// the group's first update and then treats as false.
func forwardingDisabled(group *models.GroupV1) bool {
	return group.EmailForwardingDisabled != nil && *group.EmailForwardingDisabled
}

// isGroupTaken reports whether err is Bitbucket's refusal of a name another group of the workspace has.
func isGroupTaken(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && slices.Contains(apiErr.Fields["name"], groupTaken)
}

// slugOfTheSameName keeps a group's slug while its name stays, and leaves it unknown for a new name,
// from which Bitbucket makes the new slug.
type slugOfTheSameName struct{}

func (slugOfTheSameName) Description(context.Context) string {
	return "the slug stays while the name does"
}

func (m slugOfTheSameName) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (slugOfTheSameName) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || !req.PlanValue.IsUnknown() {
		return
	}

	var planned, stated types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("name"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &stated)...)
	if planned.Equal(stated) {
		resp.PlanValue = req.StateValue
	}
}

// groupConversion converts DrFaust92's bitbucket_group: its id, permission and auto_add are dropped,
// as Bitbucket refuses every permission and auto_add true.
func groupConversion() drfaust92Conversion[groupModel] {
	return drfaust92Conversion[groupModel]{
		typeName:     groupType,
		identifiedBy: []string{"workspace", "slug"},
		convert: func(ctx context.Context, old drfaust92State) (groupModel, diag.Diagnostics) {
			return groupModel{
				Workspace:               old.WorkspaceAt("workspace"),
				Name:                    old.StringAt("name"),
				EmailForwardingDisabled: types.BoolValue(old.BoolAt("email_forwarding_disabled").ValueBool()),
				Slug:                    old.StringAt("slug"),
				resourceSettings:        noSettings(ctx),
			}, nil
		},
	}
}
