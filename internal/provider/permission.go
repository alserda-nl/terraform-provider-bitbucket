package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// needsAPIToken is what the permission resources' descriptions say of the login Bitbucket refuses.
const needsAPIToken = "Bitbucket lets no OAuth consumer grant, change or remove a permission, so the provider refuses " +
	"that in the plan: the guide [Managing permissions](" + permissionsGuide + ") " +
	"shows a configuration that keeps its OAuth consumer and has an API token for its permissions. "

// permissionFields are the attributes every permission resource has; its model embeds them next to those
// naming its repository or project and its user or group.
type permissionFields struct {
	// Permission is the user's or the group's permission.
	Permission types.String `tfsdk:"permission"`
	// resourceSettings are the permission's verify and timeouts.
	resourceSettings
}

// permissionModel is a permission resource's model, whose methods its pointer has.
type permissionModel interface {
	// permission returns the permission's own attributes.
	permission() *permissionFields
	// ids returns the values of the path parameters, in the API's order: the user or the group last.
	ids() []string
	// took sets what the model takes from an answer besides the permission, as a user's account ID.
	took(answer permissionAnswer)
}

// permissionAnswer is what Bitbucket answers of a permission.
type permissionAnswer struct {
	// permission is the permission, models.PermissionNone for none.
	permission string
	// accountID is the user's Atlassian account ID; a group's answer has none.
	accountID string
	// equalsDefault says a group's permission on a repository equals its default, which Bitbucket gives it
	// on each new repository. The answer does not say whether somebody granted it.
	equalsDefault bool
}

// userSubject is the user a user permission is of.
type userSubject struct {
	// UserID is the user's UUID, in braces.
	UserID types.String `tfsdk:"user_id"`
	// AccountID is the user's Atlassian account ID, from Bitbucket's answer.
	AccountID types.String `tfsdk:"account_id"`
}

func (s *userSubject) took(answer permissionAnswer) {
	s.AccountID = types.StringValue(answer.accountID)
}

// groupSubject is the group a group permission is of.
type groupSubject struct {
	// GroupSlug is the group's slug, as the permission's path names the group.
	GroupSlug types.String `tfsdk:"group_slug"`
}

func (*groupSubject) took(permissionAnswer) {}

// permissionKind is what one permission resource has of its own: its type, what it names and its calls.
type permissionKind struct {
	// typeName is the resource's type.
	typeName string
	// subject names the user or the group in messages, "user" or "group".
	subject string
	// parent names the repository or the project in messages, "repository" or "project".
	parent string
	// description is the resource's description in the documentation.
	description string
	// permissions are the permissions the resource takes.
	permissions []string
	// attributes are the schema's attributes but permission and the settings.
	attributes map[string]schema.Attribute
	// importID is the resource's import id.
	importID importID
	// read reads the permission, write writes it and remove deletes it, the ids in the API's order.
	read   func(context.Context, *client.Client, []string) (permissionAnswer, error)
	write  func(context.Context, *client.Client, []string, string) (permissionAnswer, error)
	remove func(context.Context, *client.Client, []string) error
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*permissionResource[repositoryUserPermissionModel, *repositoryUserPermissionModel])(nil)

// permissionResource is a permission resource: the model M, whose pointer P implements permissionModel,
// and its kind. Each keeps DrFaust92's type, so a provider switch carries its state too.
type permissionResource[M any, P interface {
	*M
	permissionModel
}] struct {
	// kind is what the resource has of its own.
	kind permissionKind
	// conversion converts DrFaust92's state of the resource.
	conversion drfaust92Conversion[M]
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

func (r *permissionResource[M, P]) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.kind.typeName
}

func (r *permissionResource[M, P]) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := maps.Clone(r.kind.attributes)
	attributes["permission"] = schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf("The %s's permission on the %s: %s.", r.kind.subject, r.kind.parent, codeList(r.kind.permissions)),
		Required:            true,
		Validators:          []validator.String{stringvalidator.OneOf(r.kind.permissions...)},
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: r.kind.description,
		Version:             schemaVersion,
		Attributes:          withSettings(ctx, attributes),
	}
}

func (r *permissionResource[M, P]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out, and refuses a change
// Bitbucket does not take from the provider's login.
func (r *permissionResource[M, P]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
	if r.data.oauthConsumer && !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(r.refuseChange(ctx, resp.Plan, req.State)...)
	}
}

// refuseChange returns an error when the plan creates, changes or deletes the permission. It lets a
// change of only verify and timeouts through, for which the provider sends Bitbucket nothing.
func (r *permissionResource[M, P]) refuseChange(ctx context.Context, plan tfsdk.Plan, state tfsdk.State) diag.Diagnostics {
	if plan.Raw.IsNull() {
		return r.refuseRemoval(ctx, state)
	}

	unchanged, diags := settingsOnly(ctx, resource.UpdateRequest{Plan: plan, State: state})
	var permission types.String
	diags.Append(plan.GetAttribute(ctx, path.Root("permission"), &permission)...)

	// Terraform plans again in the apply, where a permission known only then is refused if it is a new one.
	if diags.HasError() || unchanged || (permission.IsUnknown() && !state.Raw.IsNull()) {
		return diags
	}

	diags.Append(r.refusal(
		"Cannot set a permission with an OAuth consumer",
		"Set the resource's provider to a provider block that logs in with an API token",
	))

	return diags
}

// refuseRemoval returns the error for a permission the plan deletes. It names the permission, as
// Terraform names no resource in the error of one that left the configuration.
func (r *permissionResource[M, P]) refuseRemoval(ctx context.Context, state tfsdk.State) diag.Diagnostics {
	var stated M
	diags := state.Get(ctx, &stated)
	if diags.HasError() {
		return diags
	}

	diags.Append(r.refusal(
		fmt.Sprintf("Cannot remove the %s with an OAuth consumer", r.name(P(&stated).ids())),
		"Terraform removes a resource with the provider block of its last apply. Give this one a provider block that logs in "+
			"with an API token, putting it back into the configuration if it is gone, apply that, and then remove it",
	))

	return diags
}

// refusal returns the error of a plan that changes a permission with an OAuth consumer.
func (r *permissionResource[M, P]) refusal(summary, wayOut string) diag.Diagnostic {
	return r.data.refuseOAuthConsumer(summary, "grant, change or remove a permission", wayOut)
}

// Create grants the permission to a user or group Bitbucket answers none for, and takes over a group's
// default on a repository. It refuses any other permission, as an object already there.
func (r *permissionResource[M, P]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&plan)
	fields := model.permission()
	settings, diags := r.data.verify.overriddenBy(ctx, fields.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := r.data.withTimeout(ctx, "create", fields.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ids := model.ids()
	summary := fmt.Sprintf("Cannot create the %s", r.name(ids))

	// A repository or project made moments before can answer 404 for a while.
	held, err := callAgain(ctx, settings, r.name(ids), func() (permissionAnswer, error) {
		return r.kind.read(ctx, r.data.client, ids)
	})
	switch {
	case errors.Is(err, client.ErrNotFound):
		resp.Diagnostics.AddError(summary, fmt.Sprintf(
			"Bitbucket does not find the %s or the %s, which does not exist or does not show yet: %v. The permission was "+
				"read up to %d times, every %s; `verify` sets how long it waits for a %s made moments before.",
			r.parentName(ids), r.subjectName(ids), err, settings.maxAttempts, settings.interval, r.kind.parent,
		))
		return
	case err != nil:
		resp.Diagnostics.Append(callError(summary, err, r.data.credential))
		return
	case held.permission != models.PermissionNone && !held.equalsDefault:
		resp.Diagnostics.Append(r.kind.importID.alreadyThere(fmt.Sprintf("%s: %s", r.name(ids), held.permission), ids...))
		return
	}

	written, err := r.grant(ctx, ids, held, fields.Permission.ValueString())
	if err != nil {
		resp.Diagnostics.Append(callError(summary, err, r.data.credential))
		return
	}

	if held.equalsDefault {
		tflog.Info(ctx, "took over a permission equal to the group's default", map[string]any{
			"import_id":  r.kind.importID.of(ids...),
			"held":       held.permission,
			"configured": fields.Permission.ValueString(),
		})
	}

	resp.Diagnostics.Append(r.readBack(ctx, model, written)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Read takes the permission Bitbucket answers. Bitbucket answers none for a user or group without an
// explicit permission, which removes the resource, as a 404 does, and refuses its import.
func (r *permissionResource[M, P]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	fields := model.permission()
	ids := model.ids()

	answer, err := r.kind.read(ctx, r.data.client, ids)
	if err != nil && !errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the %s", r.name(ids)), err, r.data.credential))
		return
	}

	switch {
	case err == nil && answer.permission != models.PermissionNone:
		fields.Permission = types.StringValue(answer.permission)
		model.took(answer)
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	// Only an import leaves the permission null.
	case err == nil && fields.Permission.IsNull():
		resp.Diagnostics.AddError(fmt.Sprintf("Cannot import the %s", r.name(ids)), fmt.Sprintf(
			"The %s holds no explicit permission on the %s: Bitbucket answers %s. Create the resource instead, which grants one.",
			r.subjectName(ids), r.parentName(ids), models.PermissionNone,
		))
	default:
		removeMissing(ctx, resp, r.name(ids), map[string]any{
			"import_id":  r.kind.importID.of(ids...),
			"permission": answer.permission,
			"error":      fmt.Sprint(err),
		})
	}
}

// Update changes the permission; one PUT creates and updates alike.
func (r *permissionResource[M, P]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if only {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		return
	}

	model := P(&plan)
	fields := model.permission()
	ctx, cancel, diags := r.data.withTimeout(ctx, "update", fields.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ids := model.ids()
	written, err := r.kind.write(ctx, r.data.client, ids, fields.Permission.ValueString())
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update the %s", r.name(ids)), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(r.readBack(ctx, model, written)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Delete deletes the permission; Bitbucket's delete succeeds without one, and a 404 for its repository,
// project, user or group counts as deleted.
func (r *permissionResource[M, P]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	ids := model.ids()
	summary := fmt.Sprintf("Cannot delete the %s", r.name(ids))

	resp.Diagnostics.Append(r.data.deleteObject(ctx, model.permission().Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.kind.remove(ctx, r.data.client, ids)
	})...)
}

func (r *permissionResource[M, P]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.kind.importID.importState(ctx, req, resp)
}

func (r *permissionResource[M, P]) MoveState(context.Context) []resource.StateMover {
	return r.conversion.movers()
}

func (r *permissionResource[M, P]) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return r.conversion.upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *permissionResource[M, P]) importForm() importID {
	return r.kind.importID
}

// grant writes permission unless held is that permission already, as a grant can e-mail everyone with
// access to the repository: https://jira.atlassian.com/browse/BCLOUD-24211.
func (r *permissionResource[M, P]) grant(ctx context.Context, ids []string, held permissionAnswer, permission string) (permissionAnswer, error) {
	if held.permission == permission {
		return held, nil
	}

	return r.kind.write(ctx, r.data.client, ids, permission)
}

// readBack reads the permission back after a write until Bitbucket answers it as configured, and takes
// what the last answer adds, or written's when no read answered.
func (r *permissionResource[M, P]) readBack(ctx context.Context, model P, written permissionAnswer) diag.Diagnostics {
	fields := model.permission()
	ids := model.ids()

	answer, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		fields.Verify,
		r.name(ids),
		written,
		func(ctx context.Context) (permissionAnswer, error) {
			return r.kind.read(ctx, r.data.client, ids)
		},
		func(answer permissionAnswer) checks {
			var c checks
			c.addString("permission", fields.Permission, answer.permission)

			return c
		},
	)
	model.took(answer)

	return diags
}

// name names the permission in messages: "permission of user {...} on repository acme/website".
func (r *permissionResource[M, P]) name(ids []string) string {
	return fmt.Sprintf("permission of %s on %s", r.subjectName(ids), r.parentName(ids))
}

// subjectName names the user or the group: "user {...}".
func (r *permissionResource[M, P]) subjectName(ids []string) string {
	return fmt.Sprintf("%s %s", r.kind.subject, ids[len(ids)-1])
}

// parentName names the repository or the project: "repository acme/website".
func (r *permissionResource[M, P]) parentName(ids []string) string {
	return fmt.Sprintf("%s %s/%s", r.kind.parent, ids[0], ids[1])
}

// userIDAttribute is the user a permission is of, which a change of replaces the permission.
func userIDAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The user's UUID, in braces and lowercase, as Bitbucket answers it; `bitbucket_workspace_members` " +
			"gives the UUIDs of a workspace's members. The user must be a member of the workspace. Changing it makes a new permission.",
		Required:      true,
		Validators:    []validator.String{accountUUID()},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// accountIDAttribute is the user's account ID, which Bitbucket answers with the permission.
func accountIDAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The user's Atlassian account ID, which Bitbucket answers with the permission; `user_id` holds " +
			"Bitbucket's own UUID of the user.",
		Computed:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

// groupSlugAttribute is the group a permission is of, which a change of replaces the permission.
func groupSlugAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The group's slug, as Bitbucket names the group in its API. In a workspace administered at " +
			"admin.atlassian.com, it is the group's UUID without braces, and Bitbucket refuses the group's name. Changing it " +
			"makes a new permission.",
		Required:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// userAnswer returns what a user permission's answer says, or err.
func userAnswer(permission *models.UserPermission, err error) (permissionAnswer, error) {
	if err != nil {
		return permissionAnswer{}, err
	}

	return permissionAnswer{permission: permission.Permission, accountID: permission.User.AccountID}, nil
}

// groupAnswer returns what a group permission's answer says, or err.
func groupAnswer(permission *models.GroupPermission, err error) (permissionAnswer, error) {
	if err != nil {
		return permissionAnswer{}, err
	}

	return permissionAnswer{permission: permission.Permission}, nil
}

// repositoryGroupAnswer is groupAnswer that also compares the permission with the group's default, which
// Bitbucket gives on a new repository and on no project.
func repositoryGroupAnswer(permission *models.GroupPermission, err error) (permissionAnswer, error) {
	answer, err := groupAnswer(permission, err)
	if err != nil {
		return permissionAnswer{}, err
	}

	// Bitbucket answers null for a group without a default, which is empty here.
	byDefault := permission.Group.DefaultPermission
	answer.equalsDefault = byDefault != "" && answer.permission == byDefault

	return answer, nil
}

// repositoryPermissions are the permissions a repository takes.
func repositoryPermissions() []string {
	return []string{models.PermissionRead, models.PermissionWrite, models.PermissionAdmin}
}

// projectPermissions are the permissions a project takes: a repository's and create-repo.
func projectPermissions() []string {
	return []string{models.PermissionRead, models.PermissionWrite, models.PermissionCreateRepo, models.PermissionAdmin}
}
