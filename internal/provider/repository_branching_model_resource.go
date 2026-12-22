package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// repositoryBranchingModelType is the resource's type.
const repositoryBranchingModelType = "bitbucket_repository_branching_model"

// invalidBranchesKey is the private state's key for the branches the model names that Bitbucket did
// not find at the last read.
const invalidBranchesKey = "invalid_branches"

// repositoryBranchingModelModel is bitbucket_repository_branching_model's arguments and attributes.
type repositoryBranchingModelModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the model is of.
	Repository types.String `tfsdk:"repository"`
	// branchingModelFields are the model's own attributes.
	branchingModelFields
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithValidateConfig
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
} = (*repositoryBranchingModelResource)(nil)

// repositoryBranchingModelResource is bitbucket_repository_branching_model.
type repositoryBranchingModelResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newRepositoryBranchingModelResource is bitbucket_repository_branching_model.
func newRepositoryBranchingModelResource() resource.Resource {
	return &repositoryBranchingModelResource{}
}

// repositoryBranchingModelImportID is the model's import id, DrFaust92's form too.
func repositoryBranchingModelImportID() importID {
	return importID{
		resourceType: repositoryBranchingModelType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
		},
	}
}

func (r *repositoryBranchingModelResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = repositoryBranchingModelType
}

func (r *repositoryBranchingModelResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := branchingModelAttributes(modelBranchNames{
		mainBranch: "the repository's",
		taken:      "Bitbucket refuses a name the repository has no branch of, except for a production branch that is off.",
	})
	attributes["workspace"] = workspaceAttribute()
	attributes["repository"] = repositoryAttribute()

	resp.Schema = schema.Schema{
		MarkdownDescription: "A repository's branching model: its development and production branches, and the prefixes of " +
			"its four branch types. Every write sends the whole model, with Bitbucket's default for an argument left out, so " +
			"a change made outside Terraform shows in the next plan. A repository that follows its project's branching " +
			"model, as `bitbucket_repository`'s `inherit_branching_model` true makes it, shows as a model to create, and the " +
			"create switches it to a model of its own; do not set `inherit_branching_model` to true for the same repository. " +
			"Removing the resource puts back Bitbucket's default model: development on the main branch, production off, and " +
			"each branch type on with its kind as its prefix; the repository keeps a model of its own, and " +
			"`default_branch_deletion` stays as it is; a branch restriction on the production branch then applies to no " +
			"branch. A model that changed since the last read stays, as when another `bitbucket_repository_branching_model` for the " +
			"repository wrote it earlier in the same apply. An API token needs the scope `admin:repository:bitbucket`.",
		Version:    schemaVersion,
		Attributes: withSettings(ctx, attributes),
	}
}

func (r *repositoryBranchingModelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig refuses at plan time what Bitbucket refuses at apply.
func (r *repositoryBranchingModelResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config repositoryBranchingModelModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	config.addProblems(&resp.Diagnostics)
}

// ModifyPlan plans what the configuration leaves out at Bitbucket's defaults, and warns of a configured
// branch Bitbucket did not find at the last read: it refuses a model naming one, unless the apply makes
// the branch first.
func (r *repositoryBranchingModelResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
	if req.Plan.Raw.IsNull() {
		return
	}

	var config, plan repositoryBranchingModelModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.Plan.Get(ctx, &plan)...)
	state, diags := stateOf[repositoryBranchingModelModel](ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var stateFields *branchingModelFields
	if state != nil {
		stateFields = &state.branchingModelFields
	}
	resp.Diagnostics.Append(plan.planned(config.branchingModelFields, stateFields)...)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
	if resp.Diagnostics.HasError() || state == nil {
		return
	}

	stored, diags := req.Private.GetKey(ctx, invalidBranchesKey)
	resp.Diagnostics.Append(diags...)
	var invalid []string
	if len(stored) == 0 || json.Unmarshal(stored, &invalid) != nil {
		return
	}

	for _, branch := range plan.branches() {
		name := branch.settings.name
		if branch.on && !name.IsNull() && !name.IsUnknown() && slices.Contains(invalid, name.ValueString()) {
			resp.Diagnostics.AddAttributeWarning(path.Root(branch.attribute).AtName("name"), "Branch not found", fmt.Sprintf(
				"At the last read Bitbucket found no branch %s in repository %s, which the model names as its %s branch. "+
					"Bitbucket refuses a model that names a branch the repository does not have: make it before the model, or in "+
					"the same apply with a bitbucket_branch the model depends on.",
				name.ValueString(), plan.Repository.ValueString(), branch.attribute,
			))
		}
	}
}

func (r *repositoryBranchingModelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan repositoryBranchingModelModel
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

	if r.write(ctx, &plan, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
}

func (r *repositoryBranchingModelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state repositoryBranchingModelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository := state.Workspace.ValueString(), state.Repository.ValueString()
	overrides, err := r.data.client.Repositories.GetOverrideSettings(ctx, workspace, repository)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "repository of a branching model", map[string]any{"workspace": workspace, "repository": repository, "error": err.Error()})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the branching model of repository %s", repository), err, r.data.credential))
		return
	}
	if overrides.BranchingModel {
		removeMissing(ctx, resp, "branching model of the repository's own, as it follows its project's", map[string]any{"workspace": workspace, "repository": repository})
		resp.Diagnostics.AddWarning("Repository follows its project's branching model", fmt.Sprintf(
			"Repository %s in workspace %s has no branching model of its own, so the plan creates this resource, and the "+
				"apply switches the repository to a model of its own. A bitbucket_repository with inherit_branching_model "+
				"true for it switches it back at every apply.",
			repository, workspace,
		))
		return
	}

	model, err := r.data.client.BranchingModel.GetSettings(ctx, workspace, repository)
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the branching model of repository %s", repository), err, r.data.credential))
		return
	}

	invalid, _ := json.Marshal(invalidBranches(model))
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, invalidBranchesKey, invalid)...)
	resp.Diagnostics.Append(state.answered(model)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *repositoryBranchingModelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan repositoryBranchingModelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !only {
		ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
		defer cancel()
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() || !r.write(ctx, &plan, &resp.Diagnostics) {
			return
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Delete puts back Bitbucket's default model unless it changed since the last read.
func (r *repositoryBranchingModelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state repositoryBranchingModelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel, diags := r.data.withTimeout(ctx, "delete", state.Timeouts.Delete)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(state.putBackDefault(ctx, r.data, r.calls(state))...)
}

func (r *repositoryBranchingModelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	repositoryBranchingModelImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_branching_model; there is no UpgradeState, as DrFaust92 has no
// type of this name.
func (r *repositoryBranchingModelResource) MoveState(context.Context) []resource.StateMover {
	return repositoryBranchingModelConversion().movers()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *repositoryBranchingModelResource) importForm() importID {
	return repositoryBranchingModelImportID()
}

// calls are the client's calls for the model of the repository m names.
func (r *repositoryBranchingModelResource) calls(m repositoryBranchingModelModel) branchingModelCalls {
	workspace, repository := m.Workspace.ValueString(), m.Repository.ValueString()

	return branchingModelCalls{
		what: fmt.Sprintf("branching model of repository %s", repository),
		get: func(ctx context.Context) (*models.BranchingModelSettings, error) {
			return r.data.client.BranchingModel.GetSettings(ctx, workspace, repository)
		},
		update: func(ctx context.Context, update models.BranchingModelSettingsUpdate) (*models.BranchingModelSettings, error) {
			return r.data.client.BranchingModel.UpdateSettings(ctx, workspace, repository, update)
		},
	}
}

// write switches the repository to a model of its own, writes the whole model and reports whether the
// write went well. The switch goes out again while it answers 404, as a new repository can.
func (r *repositoryBranchingModelResource) write(ctx context.Context, plan *repositoryBranchingModelModel, diags *diag.Diagnostics) bool {
	settings, settingsDiags := r.data.verify.overriddenBy(ctx, plan.Verify)
	diags.Append(settingsDiags...)
	if diags.HasError() {
		return false
	}

	workspace, repository := plan.Workspace.ValueString(), plan.Repository.ValueString()
	calls := r.calls(*plan)

	own := false
	_, err := callAgain(ctx, settings, calls.what, func() (struct{}, error) {
		return struct{}{}, r.data.client.Repositories.UpdateOverrideSettings(ctx, workspace, repository, models.OverrideSettingsUpdate{BranchingModel: &own})
	})
	if err != nil {
		diags.Append(repositoryCallError(fmt.Sprintf("Cannot give repository %s a branching model of its own", repository), workspace, repository, err, settings, r.data.credential))
		return false
	}

	if err := plan.write(ctx, r.data, calls, settings, diags); err != nil {
		refused := callError(fmt.Sprintf("Cannot write the %s", calls.what), err, r.data.credential)
		diags.AddError(refused.Summary(), fmt.Sprintf(
			"%s\n\nThe write had switched repository %s off its project's branching model first, and that stays.",
			refused.Detail(), repository,
		))
		return false
	}

	return true
}

// invalidBranches returns the names of the branches the model names that Bitbucket did not find.
func invalidBranches(model *models.BranchingModelSettings) []string {
	var invalid []string
	for _, branch := range []models.BranchingModelBranch{model.Development, model.Production} {
		if branch.Name != nil && branch.IsValid != nil && !*branch.IsValid {
			invalid = append(invalid, *branch.Name)
		}
	}

	return invalid
}

// repositoryBranchingModelConversion converts DrFaust92's bitbucket_branching_model: owner becomes
// workspace and the blocks become nested attributes; the first read replaces what Bitbucket answers
// otherwise.
func repositoryBranchingModelConversion() drfaust92Conversion[repositoryBranchingModelModel] {
	return drfaust92Conversion[repositoryBranchingModelModel]{
		typeName:     "bitbucket_branching_model",
		identifiedBy: []string{"workspace", "repository"},
		convert: func(ctx context.Context, old drfaust92State) (repositoryBranchingModelModel, diag.Diagnostics) {
			fields, diags := drfaust92BranchingModel(ctx, old)

			return repositoryBranchingModelModel{
				Workspace:            old.WorkspaceAt("owner"),
				Repository:           old.StringAt("repository"),
				branchingModelFields: fields,
			}, diags
		},
	}
}
