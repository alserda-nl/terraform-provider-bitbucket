package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// forkedRepositoryType is the resource's type, the same as DrFaust92's.
const forkedRepositoryType = "bitbucket_forked_repository"

// forkNameHeld ends Bitbucket's refusal of a fork's name, or of the slug it makes, that the workspace
// has.
const forkNameHeld = "already has a repository with this name."

// forkParentTypes are the attribute types of a fork's parent.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var forkParentTypes = map[string]attr.Type{
	"workspace":  types.StringType,
	"repository": types.StringType,
	"uuid":       types.StringType,
}

// forkedRepositoryModel is bitbucket_forked_repository's arguments and attributes.
type forkedRepositoryModel struct {
	// repositoryModel is the fork as a repository.
	repositoryModel
	// Parent is the repository the fork was made from: an object of forkParentTypes.
	Parent types.Object `tfsdk:"parent"`
}

// forkParent is a fork's parent as the configuration or the state names it.
type forkParent struct {
	// workspace is the workspace the parent is in.
	workspace string
	// repository is the parent's slug, or its UUID in braces.
	repository string
	// uuid is the parent's UUID in braces, "" while unknown.
	uuid string
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithValidateConfig
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*forkedRepositoryResource)(nil)

// forkedRepositoryResource is bitbucket_forked_repository.
type forkedRepositoryResource struct {
	repositoryCalls
}

// newForkedRepositoryResource is bitbucket_forked_repository.
func newForkedRepositoryResource() resource.Resource {
	return &forkedRepositoryResource{}
}

func (r *forkedRepositoryResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = forkedRepositoryType
}

func (r *forkedRepositoryResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := repositoryPlace()
	maps.Copy(attributes, repositorySettings())
	attributes["has_issues"] = droppedArgument("Bitbucket no longer answers whether a repository has an issue tracker.")
	attributes["has_wiki"] = droppedArgument("Bitbucket no longer answers whether a repository has a wiki.")
	attributes["slug"] = schema.StringAttribute{
		MarkdownDescription: "The fork's slug, which Bitbucket makes from `name`, such as `website-fork` from `Website fork`. A " +
			"rename moves the fork to the slug of its new name.",
		Computed: true,
	}
	attributes["fork_policy"] = schema.StringAttribute{
		MarkdownDescription: "Who may fork the fork: `allow_forks`, `no_public_forks` or `no_forks`. Left out, it stays as " +
			"Bitbucket has it: a new fork takes its parent's. Bitbucket refuses `no_public_forks` for a public repository.",
		Optional:      true,
		Computed:      true,
		Validators:    []validator.String{oneForkPolicy()},
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
	attributes["language"] = schema.StringAttribute{
		MarkdownDescription: "The fork's programming language, such as `go`; an empty one clears it. Left out, it stays as " +
			"Bitbucket has it: a new fork takes its parent's.",
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
	attributes["inherit_branching_model"] = forkInheritAttribute("branching model")
	attributes["inherit_default_merge_strategy"] = forkInheritAttribute("default merge strategy")
	attributes["parent"] = forkParentAttribute()

	resp.Schema = schema.Schema{
		MarkdownDescription: "A fork of a repository, in the parent's workspace or another one. The fork takes its parent's " +
			"description, fork policy and language, which the create then changes to the configured ones. Once it is in the " +
			"state the provider addresses it by its UUID, so a rename never loses it. A refresh reads the fork, its " +
			"Pipelines setting and its override settings: three requests. An API token needs the scopes " +
			"`read:repository:bitbucket`, `write:repository:bitbucket`, `admin:repository:bitbucket` and " +
			"`delete:repository:bitbucket`.",
		Version:    schemaVersion,
		Attributes: withSettings(ctx, attributes),
	}
}

// forkInheritAttribute is one of the project's settings a fork can follow, which a new fork does not.
func forkInheritAttribute(setting string) schema.Attribute {
	return schema.BoolAttribute{
		MarkdownDescription: fmt.Sprintf("Whether the fork follows its project's %s rather than its own. Left out, it stays as "+
			"Bitbucket has it: a new fork does not follow it.", setting),
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
	}
}

// forkParentAttribute is the repository a fork is made from.
func forkParentAttribute() schema.Attribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "The repository to fork. Another repository makes a new fork; the same one written otherwise, such " +
			"as by its UUID instead of its slug, keeps the fork.",
		Required: true,
		Attributes: map[string]schema.Attribute{
			"workspace": schema.StringAttribute{
				MarkdownDescription: "The workspace the parent is in: its slug, or its UUID in braces.",
				Required:            true,
				Validators:          []validator.String{lowercaseSlug{}},
			},
			"repository": schema.StringAttribute{
				MarkdownDescription: "The parent's slug, or its UUID in braces, which keeps naming it after a rename of the parent.",
				Required:            true,
				Validators: []validator.String{stringvalidator.Any(
					stringvalidator.RegexMatches(repositorySlug, repositorySlugRule),
					stringvalidator.RegexMatches(lowercaseUUID, "must be a UUID in braces, in lowercase"),
				)},
			},
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The parent's UUID, in braces.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// ValidateConfig refuses what Bitbucket refuses of a repository.
func (r *forkedRepositoryResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config forkedRepositoryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkForkPolicy(config.repositoryModel, &resp.Diagnostics)
	checkForkName(config, &resp.Diagnostics)
}

// checkForkName refuses a fork in its parent's workspace whose name makes the parent's slug, which Bitbucket
// refuses as a name the workspace has. A fork that takes the provider's workspace has one in the plan only.
func checkForkName(fork forkedRepositoryModel, diags *diag.Diagnostics) {
	parent, known := forkParentOf(fork.Parent)
	if !known || fork.Workspace.IsUnknown() || fork.Name.IsUnknown() || fork.Workspace.ValueString() != parent.workspace {
		return
	}

	slug := models.RepositorySlug(fork.Name.ValueString())
	if slug == parent.repository {
		diags.AddAttributeError(path.Root("name"), "Invalid fork name", fmt.Sprintf(
			"name %q makes the slug %s, its parent's, which Bitbucket refuses for a fork in its parent's workspace. Give the fork "+
				"another name.",
			fork.Name.ValueString(), slug,
		))
	}
}

func (r *forkedRepositoryResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans an update's slug as planRename does, and replaces the fork when its parent becomes
// another repository; a create's slug stays unknown, as Bitbucket makes it. It checks the name here, as
// only the plan holds a workspace taken from the provider.
func (r *forkedRepositoryResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
	if req.Plan.Raw.IsNull() || resp.Diagnostics.HasError() {
		return
	}

	var plan forkedRepositoryModel
	resp.Diagnostics.Append(resp.Plan.Get(ctx, &plan)...)
	checkForkName(plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || req.State.Raw.IsNull() {
		return
	}

	var config, state forkedRepositoryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	planRename(ctx, resp, plan.repositoryModel, config.repositoryModel, state.repositoryModel)

	planned, known := forkParentOf(plan.Parent)
	stated, _ := forkParentOf(state.Parent)
	if known {
		same, failure := r.sameParent(ctx, planned, stated)
		if failure != nil {
			resp.Diagnostics.Append(failure)
			return
		}
		if same {
			// Left out, the policy is the one the fork has, which ValidateConfig does not know.
			checkForkPolicy(plan.repositoryModel, &resp.Diagnostics)
			return
		}
	}

	resp.RequiresReplace = append(resp.RequiresReplace, path.Root("parent"))
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("parent").AtName("uuid"), types.StringUnknown())...)
}

// sameParent reports whether the planned parent is the stated one: the same text, its UUID, or a
// repository Bitbucket answers with its UUID, such as the parent at the slug of its new name.
func (r *forkedRepositoryResource) sameParent(ctx context.Context, planned, stated forkParent) (bool, diag.Diagnostic) {
	if planned.workspace == stated.workspace && (planned.repository == stated.repository || planned.repository == stated.uuid) {
		return true, nil
	}
	if stated.uuid == "" || r.data == nil {
		return false, nil
	}

	parent, err := r.data.client.Repositories.Get(ctx, planned.workspace, planned.repository)
	switch {
	case errors.Is(err, client.ErrNotFound):
		return false, nil
	case err != nil:
		failure := callError("Cannot read the parent", err, r.data.credential)
		return false, diag.NewAttributeErrorDiagnostic(path.Root("parent"), failure.Summary(), fmt.Sprintf(
			"Reading repository %s/%s tells whether it is the fork's parent, written otherwise, or another repository, which "+
				"makes a new fork: %s",
			planned.workspace, planned.repository, failure.Detail(),
		))
	}

	return parent.UUID == stated.uuid, nil
}

func (r *forkedRepositoryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan forkedRepositoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	settings, diags := r.data.verify.overriddenBy(ctx, plan.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := r.data.withTimeout(ctx, "create", plan.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	parent, _ := forkParentOf(plan.Parent)
	request := models.ForkRequest{
		IsPrivate: plan.IsPrivate.ValueBool(),
		Name:      plan.Name.ValueString(),
		Project:   projectKeyOf(plan.ProjectKey),
	}
	if workspace := plan.Workspace.ValueString(); workspace != parent.workspace {
		request.Workspace = &models.WorkspaceSlug{Slug: workspace}
	}

	// The fork goes out again while it answers 404, as a parent can straight after its create.
	forked, err := callAgain(ctx, settings, plan.name(), func() (*models.Repository, error) {
		return r.data.client.Repositories.Fork(ctx, parent.workspace, parent.repository, request)
	})
	if isForkNameTaken(err) {
		resp.Diagnostics.Append(r.nameTaken(ctx, settings, plan, err))
		return
	}
	if err != nil {
		summary := fmt.Sprintf("Cannot fork repository %s/%s", parent.workspace, parent.repository)
		resp.Diagnostics.Append(repositoryCallError(summary, parent.workspace, parent.repository, err, settings, r.data.credential))
		return
	}

	plan.UUID = types.StringValue(forked.UUID)
	plan.Parent = parentObject(plan.Parent, forked.Parent)

	// The update sets what the fork took from its parent; one that fails leaves the fork in the state,
	// which Terraform then marks for replacement.
	updated, ok := r.updateFork(ctx, settings, plan, forked, &resp.Diagnostics)
	if ok {
		r.settle(ctx, settings, &plan.repositoryModel, cmp.Or(updated.repository, forked), &resp.Diagnostics)
	} else {
		plan.answered(repositoryRead{repository: forked, overrides: forked.OverrideSettings})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// updateFork waits until a read of the new fork answers, since a new fork answers 404, then 403, for a
// few seconds, and then sends the update of what differs from the fork's answer.
func (r *forkedRepositoryResource) updateFork(ctx context.Context, settings verifySettings, plan forkedRepositoryModel, forked *models.Repository, diags *diag.Diagnostics) (repositoryRead, bool) {
	workspace := plan.Workspace.ValueString()
	_, err := callAgain(ctx, settings, plan.name(), func() (*models.Repository, error) {
		return r.data.client.Repositories.Get(ctx, workspace, forked.UUID)
	})
	if err != nil {
		summary := fmt.Sprintf("Cannot read the new fork %s", forked.FullName)
		diags.Append(repositoryCallError(summary, workspace, forked.UUID, err, settings, r.data.credential))
		return repositoryRead{}, false
	}

	return r.sendUpdate(ctx, plan.repositoryModel, forkAnswered(plan.repositoryModel, forked), diags)
}

func (r *forkedRepositoryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state forkedRepositoryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	read, found := r.refresh(ctx, &state.repositoryModel, resp)
	if !found {
		return
	}

	// An import knows no parent, and a repository that is not a fork has none.
	if read.repository.Parent == nil && (state.Parent.IsNull() || state.Parent.IsUnknown()) {
		resp.Diagnostics.AddError("Not a fork", fmt.Sprintf(
			"Repository %s is not a fork: import it as bitbucket_repository.", read.repository.FullName,
		))
		return
	}

	state.Parent = parentObject(state.Parent, read.repository.Parent)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *forkedRepositoryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state forkedRepositoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.update(ctx, req, &plan.repositoryModel, state.repositoryModel, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
}

func (r *forkedRepositoryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state forkedRepositoryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.remove(ctx, state.repositoryModel, &resp.Diagnostics)
}

func (r *forkedRepositoryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	repositoryImportID(forkedRepositoryType).importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_forked_repository through a moved block.
func (r *forkedRepositoryResource) MoveState(context.Context) []resource.StateMover {
	return forkedRepositoryConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_forked_repository after a provider switch.
func (r *forkedRepositoryResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return forkedRepositoryConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *forkedRepositoryResource) importForm() importID {
	return repositoryImportID(forkedRepositoryType)
}

// nameTaken is the error of a fork Bitbucket refused for a name the workspace has: it names the import
// id of the fork at the name's slug once Bitbucket shows it, and otherwise Bitbucket's refusal, as for a
// repository that is not a fork.
func (r *forkedRepositoryResource) nameTaken(ctx context.Context, settings verifySettings, plan forkedRepositoryModel, refusal error) diag.Diagnostic {
	workspace, slug := plan.Workspace.ValueString(), models.RepositorySlug(plan.Name.ValueString())

	held, err := callAgain(ctx, settings, plan.name(), func() (*models.Repository, error) {
		return r.data.client.Repositories.Get(ctx, workspace, slug)
	})
	if err != nil || held.Parent == nil {
		return callError(fmt.Sprintf("Cannot create the %s", plan.name()), refusal, r.data.credential)
	}

	return repositoryImportID(forkedRepositoryType).alreadyThere(plan.name(), workspace, held.Slug)
}

// name names the fork in messages by its name: "fork Website fork".
func (m forkedRepositoryModel) name() string {
	return fmt.Sprintf("fork %s", m.Name.ValueString())
}

// forkAnswered is the fork as its create answered it, which the update that follows compares the plan
// with.
func forkAnswered(plan repositoryModel, forked *models.Repository) repositoryModel {
	return repositoryModel{
		Workspace:   plan.Workspace,
		Name:        types.StringValue(forked.Name),
		Slug:        types.StringValue(forked.Slug),
		ProjectKey:  types.StringValue(forked.Project.Key),
		IsPrivate:   types.BoolValue(forked.IsPrivate),
		Description: types.StringValue(forked.Description),
		Website:     types.StringValue(forked.Website),
		ForkPolicy:  types.StringValue(forked.ForkPolicy),
		Language:    types.StringValue(forked.Language),
		Avatar:      types.StringNull(),
		UUID:        types.StringValue(forked.UUID),
	}
}

// forkParentOf returns a parent object's values, and whether its workspace and repository are known.
func forkParentOf(parent types.Object) (forkParent, bool) {
	if parent.IsNull() || parent.IsUnknown() {
		return forkParent{}, false
	}

	attributes := parent.Attributes()
	workspace, _ := attributes["workspace"].(types.String)
	repository, _ := attributes["repository"].(types.String)
	known := !workspace.IsNull() && !workspace.IsUnknown() && !repository.IsNull() && !repository.IsUnknown()

	return forkParent{
		workspace:  workspace.ValueString(),
		repository: repository.ValueString(),
		uuid:       stringAttribute(attributes, "uuid"),
	}, known
}

// parentObject returns the parent object with the UUID Bitbucket answers for it, keeping the configured
// workspace and repository; after an import, which names neither, both come from the parent's full name.
func parentObject(stated types.Object, answered *models.Repository) types.Object {
	if answered == nil {
		return stated
	}

	parent, known := forkParentOf(stated)
	if !known {
		parent.workspace, parent.repository, _ = strings.Cut(answered.FullName, "/")
	}

	return types.ObjectValueMust(forkParentTypes, map[string]attr.Value{
		"workspace":  types.StringValue(parent.workspace),
		"repository": types.StringValue(parent.repository),
		"uuid":       types.StringValue(answered.UUID),
	})
}

// isForkNameTaken reports whether err is Bitbucket's refusal of a fork's name, or of the slug it makes,
// that the workspace has.
func isForkNameTaken(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest &&
		slices.ContainsFunc(apiErr.Fields["name"], func(message string) bool { return strings.HasSuffix(message, forkNameHeld) })
}

// forkedRepositoryConversion converts DrFaust92's bitbucket_forked_repository as repositoryConversion
// converts a repository; the parent's owner and slug become its workspace and repository. DrFaust92's
// slug holds the name, so it stays null until the first read.
func forkedRepositoryConversion() drfaust92Conversion[forkedRepositoryModel] {
	return drfaust92Conversion[forkedRepositoryModel]{
		typeName:     forkedRepositoryType,
		identifiedBy: []string{"workspace", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (forkedRepositoryModel, diag.Diagnostics) {
			repository, diags := repositoryConversion().convert(ctx, old)
			repository.Slug = types.StringNull()
			parent := old.MapAt("parent")

			return forkedRepositoryModel{
				repositoryModel: repository,
				Parent: types.ObjectValueMust(forkParentTypes, map[string]attr.Value{
					"workspace":  parent.WorkspaceAt("owner"),
					"repository": parent.StringAt("slug"),
					"uuid":       types.StringNull(),
				}),
			}, diags
		},
	}
}
