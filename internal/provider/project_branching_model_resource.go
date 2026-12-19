package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// projectBranchingModelType is the resource's type, the same as DrFaust92's.
const projectBranchingModelType = "bitbucket_project_branching_model"

// projectBranchingModelModel is bitbucket_project_branching_model's arguments and attributes.
type projectBranchingModelModel struct {
	// Workspace is the workspace the project is in.
	Workspace types.String `tfsdk:"workspace"`
	// ProjectKey is the key of the project the model is of.
	ProjectKey types.String `tfsdk:"project_key"`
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
	resource.ResourceWithUpgradeState
} = (*projectBranchingModelResource)(nil)

// projectBranchingModelResource is bitbucket_project_branching_model.
type projectBranchingModelResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newProjectBranchingModelResource is bitbucket_project_branching_model.
func newProjectBranchingModelResource() resource.Resource {
	return &projectBranchingModelResource{}
}

// projectBranchingModelImportID is the model's import id, DrFaust92's form too.
func projectBranchingModelImportID() importID {
	return importID{
		resourceType: projectBranchingModelType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "project_key"},
		},
	}
}

func (r *projectBranchingModelResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = projectBranchingModelType
}

func (r *projectBranchingModelResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := branchingModelAttributes(modelBranchNames{
		mainBranch: "each repository's",
		taken:      "Bitbucket takes a name that no repository of the project has a branch of.",
	})
	attributes["workspace"] = workspaceAttribute()
	attributes["project_key"] = schema.StringAttribute{
		MarkdownDescription: "The key of the project the model is of. Changing it makes a new object.",
		Required:            true,
		Validators:          []validator.String{stringvalidator.RegexMatches(projectKey, projectKeyRule)},
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "A project's branching model: its development and production branches, and the prefixes of its " +
			"four branch types. A repository that follows its project's branching model, as `bitbucket_repository`'s " +
			"`inherit_branching_model` true makes it, reads these settings as its own. Every write sends the whole model, with Bitbucket's default for an argument left out, so a change made outside " +
			"Terraform shows in the next plan. Removing the resource puts back Bitbucket's default model: development on " +
			"the main branch, production off, and each branch type on with its kind as its prefix; `default_branch_deletion` " +
			"stays as it is. A model that changed since the last read stays, as when another " +
			"`bitbucket_project_branching_model` for the project wrote it earlier in the same apply. An API token needs the " +
			"scope `admin:project:bitbucket`, also to read the model.",
		Version:    schemaVersion,
		Attributes: withSettings(ctx, attributes),
	}
}

func (r *projectBranchingModelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig refuses at plan time what Bitbucket refuses at apply.
func (r *projectBranchingModelResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config projectBranchingModelModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	config.addProblems(&resp.Diagnostics)
}

// ModifyPlan plans what the configuration leaves out at Bitbucket's defaults.
func (r *projectBranchingModelResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var config, plan projectBranchingModelModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	state, diags := stateOf[projectBranchingModelModel](ctx, req.State)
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
}

func (r *projectBranchingModelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectBranchingModelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel, diags := withTimeout(ctx, "create", plan.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.write(ctx, &plan, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
}

func (r *projectBranchingModelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectBranchingModelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	calls := r.calls(state)
	model, err := calls.get(ctx)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "project of a branching model", map[string]any{
			"workspace":   state.Workspace.ValueString(),
			"project_key": state.ProjectKey.ValueString(),
			"error":       err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the %s", calls.what), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(state.answered(model)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *projectBranchingModelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectBranchingModelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !only {
		ctx, cancel, diags := withTimeout(ctx, "update", plan.Timeouts.Update)
		defer cancel()
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() || !r.write(ctx, &plan, &resp.Diagnostics) {
			return
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Delete puts back Bitbucket's default model unless it changed since the last read.
func (r *projectBranchingModelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectBranchingModelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel, diags := withTimeout(ctx, "delete", state.Timeouts.Delete)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(state.putBackDefault(ctx, r.data, r.calls(state))...)
}

func (r *projectBranchingModelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectBranchingModelImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_project_branching_model through a moved block.
func (r *projectBranchingModelResource) MoveState(context.Context) []resource.StateMover {
	return projectBranchingModelConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_project_branching_model after a provider switch.
func (r *projectBranchingModelResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return projectBranchingModelConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *projectBranchingModelResource) importForm() importID {
	return projectBranchingModelImportID()
}

// calls are the client's calls for the model of the project m names.
func (r *projectBranchingModelResource) calls(m projectBranchingModelModel) branchingModelCalls {
	workspace, key := m.Workspace.ValueString(), m.ProjectKey.ValueString()

	return branchingModelCalls{
		what: fmt.Sprintf("branching model of project %s", key),
		get: func(ctx context.Context) (*models.BranchingModelSettings, error) {
			return r.data.client.BranchingModel.GetProjectSettings(ctx, workspace, key)
		},
		update: func(ctx context.Context, update models.BranchingModelSettingsUpdate) (*models.BranchingModelSettings, error) {
			return r.data.client.BranchingModel.UpdateProjectSettings(ctx, workspace, key, update)
		},
	}
}

// write writes the whole model and reports whether the write went well. It goes out again while it
// answers 404, as a project can straight after its create.
func (r *projectBranchingModelResource) write(ctx context.Context, plan *projectBranchingModelModel, diags *diag.Diagnostics) bool {
	settings, settingsDiags := r.data.verify.overriddenBy(ctx, plan.Verify)
	diags.Append(settingsDiags...)
	if diags.HasError() {
		return false
	}

	calls := r.calls(*plan)
	if err := plan.write(ctx, r.data, calls, settings, diags); err != nil {
		diags.Append(callError(fmt.Sprintf("Cannot write the %s", calls.what), err, r.data.credential))
		return false
	}

	return true
}

// projectBranchingModelConversion converts DrFaust92's bitbucket_project_branching_model: project becomes
// project_key and the blocks become nested attributes; the first read fills in default_branch_deletion,
// which DrFaust92's type lacks.
func projectBranchingModelConversion() drfaust92Conversion[projectBranchingModelModel] {
	return drfaust92Conversion[projectBranchingModelModel]{
		typeName:     projectBranchingModelType,
		identifiedBy: []string{"workspace", "project_key"},
		convert: func(ctx context.Context, old drfaust92State) (projectBranchingModelModel, diag.Diagnostics) {
			fields, diags := drfaust92BranchingModel(ctx, old)

			return projectBranchingModelModel{
				Workspace:            old.WorkspaceAt("workspace"),
				ProjectKey:           old.StringAt("project"),
				branchingModelFields: fields,
			}, diags
		},
	}
}
