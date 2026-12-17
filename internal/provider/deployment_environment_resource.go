package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// deploymentEnvironmentType is the resource's type. DrFaust92's is bitbucket_deployment.
const deploymentEnvironmentType = "bitbucket_deployment_environment"

// environmentName is the names Bitbucket takes for an environment.
var environmentName = regexp.MustCompile(`^[\w -]+$`)

// environmentNameRule is the rule of an environment's name, as the errors that refuse one say it.
const environmentNameRule = "must hold only letters, digits, spaces, dashes and underscores"

// restrictionsTypes are the attribute types of an environment's restrictions.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var restrictionsTypes = map[string]attr.Type{"admin_only": types.BoolType}

// deploymentEnvironmentModel is bitbucket_deployment_environment's arguments and attributes.
type deploymentEnvironmentModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the environment is in.
	Repository types.String `tfsdk:"repository"`
	// Name is the environment's name, from which Bitbucket makes its slug.
	Name types.String `tfsdk:"name"`
	// EnvironmentType is Test, Staging or Production.
	EnvironmentType types.String `tfsdk:"environment_type"`
	// Restrictions says who may deploy to the environment: an object of admin_only.
	Restrictions types.Object `tfsdk:"restrictions"`
	// Slug is the environment's name made into an address part.
	Slug types.String `tfsdk:"slug"`
	// Hidden says the environment is one Bitbucket added when pipelines were switched on.
	Hidden types.Bool `tfsdk:"hidden"`
	// UUID is the environment's UUID, in braces, by which the provider addresses it.
	UUID types.String `tfsdk:"uuid"`
	// resourceSettings are the environment's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
} = (*deploymentEnvironmentResource)(nil)

// deploymentEnvironmentResource is bitbucket_deployment_environment.
type deploymentEnvironmentResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newDeploymentEnvironmentResource is bitbucket_deployment_environment.
func newDeploymentEnvironmentResource() resource.Resource {
	return &deploymentEnvironmentResource{}
}

// environmentImportID is the environment's import id: its workspace, its repository, and its UUID or
// else its name.
func environmentImportID() importID {
	return importID{
		resourceType: deploymentEnvironmentType,
		drfaust92:    "workspace/repo-slug:{uuid}",
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			{
				attribute:     "uuid",
				uuid:          true,
				otherwise:     "name",
				otherwiseForm: environmentName,
				otherwiseRule: environmentNameRule,
			},
		},
	}
}

func (r *deploymentEnvironmentResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = deploymentEnvironmentType
}

func (r *deploymentEnvironmentResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A repository's deployment environment, which deployments go to and deployment variables belong " +
			"to. A repository holds at most ten, the hidden ones included. Switching pipelines on in a repository without " +
			"environments makes Bitbucket add the hidden environments Test, Staging and Production; a create whose name makes " +
			"the slug of one of them, with its type, takes it over, keeping its UUID, where any other environment of that slug " +
			"fails the create. An API token needs the scopes `read:pipeline:bitbucket` and `admin:pipeline:bitbucket`.",
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace":  workspaceAttribute(),
			"repository": repositoryAttribute(),
			"name": schema.StringAttribute{
				MarkdownDescription: "The environment's name: letters, digits, spaces, dashes and underscores. Bitbucket makes " +
					"the slug from it, in lower case with each space a dash, and refuses a name whose slug another environment of " +
					"the repository has, such as `test` next to `Test`. Changing it renames the environment.",
				Required:   true,
				Validators: []validator.String{stringvalidator.RegexMatches(environmentName, environmentNameRule)},
			},
			"environment_type": schema.StringAttribute{
				MarkdownDescription: "The environment's type: `Test`, `Staging` or `Production`. Changing it makes a new " +
					"environment, as Bitbucket changes only an environment's name and restrictions.",
				Required: true,
				Validators: []validator.String{stringvalidator.OneOf(
					models.DeploymentEnvironmentTypeTest,
					models.DeploymentEnvironmentTypeStaging,
					models.DeploymentEnvironmentTypeProduction,
				)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"restrictions": restrictionsAttribute(),
			"slug": schema.StringAttribute{
				MarkdownDescription: "The environment's slug, which Bitbucket makes from its name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"hidden": schema.BoolAttribute{
				MarkdownDescription: "Whether the environment is one of those Bitbucket adds when pipelines are switched on, " +
					"which stay hidden after a rename.",
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The environment's UUID, in braces, which a rename keeps; a deployment variable's " +
					"`environment` takes it.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		}),
	}
}

// restrictionsAttribute is who may deploy to an environment.
func restrictionsAttribute() schema.Attribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "Who may deploy to the environment.",
		Optional:            true,
		Computed:            true,
		Default:             objectdefault.StaticValue(restrictionsOf(false)),
		Attributes: map[string]schema.Attribute{
			"admin_only": schema.BoolAttribute{
				MarkdownDescription: "Whether only the repository's administrators may deploy to the environment. False by default.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
		},
	}
}

// ModifyPlan plans a rename's slug as unknown: Bitbucket moves it to the new name's.
func (r *deploymentEnvironmentResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// A create or a destroy has no rename to plan.
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state deploymentEnvironmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.Name.Equal(state.Name) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("slug"), types.StringUnknown())...)
	}
}

func (r *deploymentEnvironmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (r *deploymentEnvironmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan deploymentEnvironmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	settings, diags := r.data.verify.overriddenBy(ctx, plan.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := withTimeout(ctx, "create", plan.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	written, ok := r.sendCreate(ctx, settings, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	plan.UUID = types.StringValue(written.UUID)
	plan.answered(r.readBack(ctx, plan, written, &resp.Diagnostics))
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *deploymentEnvironmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state deploymentEnvironmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	environment, err := r.find(ctx, state)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "deployment environment", map[string]any{
			"workspace":   state.Workspace.ValueString(),
			"repository":  state.Repository.ValueString(),
			"environment": state.Name.ValueString(),
			"error":       err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read deployment environment %s", state.Name.ValueString()), err, r.data.credential))
		return
	}

	state.Name = types.StringValue(environment.Name)
	state.EnvironmentType = types.StringValue(environment.EnvironmentType.Name)
	state.Restrictions = restrictionsOf(environment.Restrictions.AdminOnly)
	state.Slug = types.StringValue(environment.Slug)
	state.Hidden = types.BoolValue(environment.Hidden)
	state.UUID = types.StringValue(environment.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *deploymentEnvironmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state deploymentEnvironmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !only {
		ctx, cancel, diags := withTimeout(ctx, "update", plan.Timeouts.Update)
		defer cancel()
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		if !r.sendChange(ctx, plan, state, &resp.Diagnostics) {
			return
		}

		// The change answers 202 without a body: without a read, the slug is the one the name makes.
		written := &models.DeploymentEnvironment{
			Name:   plan.Name.ValueString(),
			Slug:   models.DeploymentEnvironmentSlug(plan.Name.ValueString()),
			Hidden: state.Hidden.ValueBool(),
			UUID:   state.UUID.ValueString(),
		}
		plan.answered(r.readBack(ctx, plan, written, &resp.Diagnostics))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *deploymentEnvironmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state deploymentEnvironmentModel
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

	err := r.data.client.Deployments.DeleteEnvironment(ctx, state.Workspace.ValueString(), state.Repository.ValueString(), state.UUID.ValueString())
	if err != nil && !errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot delete deployment environment %s", state.Name.ValueString()), err, r.data.credential))
	}
}

func (r *deploymentEnvironmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	environmentImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_deployment. No UpgradeState: DrFaust92 has no type of this name.
func (r *deploymentEnvironmentResource) MoveState(context.Context) []resource.StateMover {
	return deploymentEnvironmentConversion().movers()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *deploymentEnvironmentResource) importForm() importID {
	return environmentImportID()
}

// find reads the environment by its UUID or, after an import by name, finds it in the repository's list
// by the slug the name makes.
func (r *deploymentEnvironmentResource) find(ctx context.Context, state deploymentEnvironmentModel) (*models.DeploymentEnvironment, error) {
	workspace, repository := state.Workspace.ValueString(), state.Repository.ValueString()
	if !state.UUID.IsNull() {
		return r.data.client.Deployments.GetEnvironment(ctx, workspace, repository, state.UUID.ValueString())
	}

	environments, err := r.data.client.Deployments.ListEnvironments(ctx, workspace, repository)
	if err != nil {
		return nil, err
	}

	environment, found := withSlugOf(environments, state.Name.ValueString())
	if !found {
		return nil, fmt.Errorf("%w: repository %s has no environment named %s", client.ErrNotFound, repository, state.Name.ValueString())
	}

	return environment, nil
}

// sendCreate creates the environment, or takes over the hidden default its name and type name, and
// returns it as Bitbucket answered. The create goes out again while it answers 404, as a repository
// can straight after its create.
func (r *deploymentEnvironmentResource) sendCreate(ctx context.Context, settings verifySettings, plan deploymentEnvironmentModel, diags *diag.Diagnostics) (*models.DeploymentEnvironment, bool) {
	workspace, repository, name := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.Name.ValueString()
	what := fmt.Sprintf("deployment environment %s", name)

	created, err := callAgain(ctx, settings, what, func() (*models.DeploymentEnvironment, error) {
		return r.data.client.Deployments.CreateEnvironment(ctx, workspace, repository, models.DeploymentEnvironmentRequest{
			Name:            name,
			EnvironmentType: models.DeploymentEnvironmentTypeName{Name: plan.EnvironmentType.ValueString()},
			Restrictions:    &models.DeploymentEnvironmentRestrictionsRequest{AdminOnly: adminOnlyOf(plan.Restrictions).ValueBool()},
		})
	})
	switch {
	case environmentSlugTaken(err):
		return r.takeOver(ctx, settings, plan, diags)
	case errors.Is(err, client.ErrNotFound):
		diags.AddError(fmt.Sprintf("Cannot create %s", what), fmt.Sprintf(
			"Bitbucket does not find the workspace %s, repository %s, which does not exist or does not show yet: %v. The create "+
				"went out up to %d times, every %s; `verify` sets how long it waits for a repository made moments before.",
			workspace, repository, err, settings.maxAttempts, settings.interval,
		))
		return nil, false
	case err != nil:
		diags.Append(callError(fmt.Sprintf("Cannot create %s", what), err, r.data.credential))
		return nil, false
	}

	return created, true
}

// takeOver takes over the environment whose slug the configured name makes when it is a hidden default
// of the configured type, sending the name and restrictions where they differ, and returns it as
// written. Any other environment of that slug is an error with its import id. The list goes out again
// while it leaves the slug out, as it can for an environment created moments before.
func (r *deploymentEnvironmentResource) takeOver(ctx context.Context, settings verifySettings, plan deploymentEnvironmentModel, diags *diag.Diagnostics) (*models.DeploymentEnvironment, bool) {
	workspace, repository, name := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.Name.ValueString()
	what := fmt.Sprintf("deployment environment %s", name)

	// listed says whether the last list answered, so a list that kept answering 404 shows its own error.
	listed := false
	taken, err := callAgain(ctx, settings, what, func() (*models.DeploymentEnvironment, error) {
		environments, err := r.data.client.Deployments.ListEnvironments(ctx, workspace, repository)
		listed = err == nil
		if err != nil {
			return nil, err
		}

		taken, found := withSlugOf(environments, name)
		if !found {
			return nil, fmt.Errorf("%w: repository %s lists no environment named %s", client.ErrNotFound, repository, name)
		}

		return taken, nil
	})
	switch {
	case listed && errors.Is(err, client.ErrNotFound):
		diags.Append(environmentImportID().alreadyThere(what, workspace, repository, name))
		return nil, false
	case err != nil:
		diags.Append(callError(fmt.Sprintf("Cannot create %s", what), err, r.data.credential))
		return nil, false
	case !taken.Hidden || taken.EnvironmentType.Name != plan.EnvironmentType.ValueString():
		diags.Append(environmentTaken(what, taken, workspace, repository))
		return nil, false
	}

	if change, changed := plan.changeFrom(taken.Name, taken.Restrictions.AdminOnly); changed {
		err := r.data.client.Deployments.UpdateEnvironment(ctx, workspace, repository, taken.UUID, change)
		if err != nil {
			diags.Append(callError(fmt.Sprintf("Cannot take over %s", what), err, r.data.credential))
			return nil, false
		}
	}

	tflog.Info(ctx, "took over a hidden default deployment environment", map[string]any{
		"repository":  repository,
		"environment": taken.Name,
		"uuid":        taken.UUID,
	})
	taken.Name, taken.Restrictions.AdminOnly = name, adminOnlyOf(plan.Restrictions).ValueBool()
	return taken, true
}

// sendChange sends what changed of the name and the restrictions, and reports whether the update went
// well: when neither changed, nothing goes out.
func (r *deploymentEnvironmentResource) sendChange(ctx context.Context, plan, state deploymentEnvironmentModel, diags *diag.Diagnostics) bool {
	change, changed := plan.changeFrom(state.Name.ValueString(), adminOnlyOf(state.Restrictions).ValueBool())
	if !changed {
		return true
	}

	err := r.data.client.Deployments.UpdateEnvironment(ctx, plan.Workspace.ValueString(), plan.Repository.ValueString(), state.UUID.ValueString(), change)
	if err != nil {
		diags.Append(callError(fmt.Sprintf("Cannot change deployment environment %s", state.Name.ValueString()), err, r.data.credential))
		return false
	}

	return true
}

// readBack reads the environment after a write until it answers as configured, and warns when it does
// not. It returns the last answer, or written when no read answered.
func (r *deploymentEnvironmentResource) readBack(ctx context.Context, plan deploymentEnvironmentModel, written *models.DeploymentEnvironment, diags *diag.Diagnostics) *models.DeploymentEnvironment {
	workspace, repository, uuid := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.UUID.ValueString()
	read, readDiags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		fmt.Sprintf("deployment environment %s", plan.Name.ValueString()),
		written,
		func(ctx context.Context) (*models.DeploymentEnvironment, error) {
			return r.data.client.Deployments.GetEnvironment(ctx, workspace, repository, uuid)
		},
		func(environment *models.DeploymentEnvironment) checks {
			var c checks
			c.addString("name", plan.Name, environment.Name)
			c.addString("environment_type", plan.EnvironmentType, environment.EnvironmentType.Name)
			c.addBool("restrictions.admin_only", adminOnlyOf(plan.Restrictions), environment.Restrictions.AdminOnly)
			return c
		},
	)
	diags.Append(readDiags...)

	return read
}

// answered sets what the plan leaves unknown from Bitbucket's answer.
func (m *deploymentEnvironmentModel) answered(environment *models.DeploymentEnvironment) {
	m.Slug = knownOr(m.Slug, environment.Slug)
	m.Hidden = knownBoolOr(m.Hidden, environment.Hidden)
	m.UUID = knownOr(m.UUID, environment.UUID)
}

// withSlugOf returns the environment whose slug the name makes, which Bitbucket keeps unique in a
// repository regardless of case.
func withSlugOf(environments []models.DeploymentEnvironment, name string) (*models.DeploymentEnvironment, bool) {
	slug := models.DeploymentEnvironmentSlug(name)
	index := slices.IndexFunc(environments, func(environment models.DeploymentEnvironment) bool {
		return strings.EqualFold(environment.Slug, slug)
	})
	if index < 0 {
		return nil, false
	}

	return &environments[index], true
}

// environmentTaken is the error of a create whose slug an environment it cannot take over has.
func environmentTaken(what string, taken *models.DeploymentEnvironment, workspace, repository string) diag.Diagnostic {
	there := environmentImportID().alreadyThere(what, workspace, repository, taken.UUID)
	if !taken.Hidden {
		return there
	}

	return diag.NewErrorDiagnostic(there.Summary(), fmt.Sprintf(
		"It is %s, one of the hidden environments Bitbucket adds when pipelines are switched on, of the type %s: a create "+
			"with that environment_type takes it over. %s",
		taken.Name, taken.EnvironmentType.Name, there.Detail(),
	))
}

// environmentSlugTaken reports whether err is Bitbucket's refusal of a name whose slug the repository has.
func environmentSlugTaken(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && apiErr.Arguments["environment.slug.unique"] != nil
}

// changeFrom returns the change that gives an environment of name and adminOnly the configured ones,
// and whether there is one: Bitbucket refuses an empty change.
func (m deploymentEnvironmentModel) changeFrom(name string, adminOnly bool) (models.DeploymentEnvironmentChange, bool) {
	var change models.DeploymentEnvironmentChange
	if configured := m.Name.ValueString(); name != configured {
		change.Name = new(configured)
	}
	if configured := adminOnlyOf(m.Restrictions).ValueBool(); adminOnly != configured {
		change.Restrictions = &models.DeploymentEnvironmentRestrictionsRequest{AdminOnly: configured}
	}

	return change, change.Name != nil || change.Restrictions != nil
}

// restrictionsOf returns the restrictions object of admin_only.
func restrictionsOf(adminOnly bool) types.Object {
	return types.ObjectValueMust(restrictionsTypes, map[string]attr.Value{"admin_only": types.BoolValue(adminOnly)})
}

// adminOnlyOf returns the admin_only of restrictions, unknown while Terraform does not know it.
func adminOnlyOf(restrictions types.Object) types.Bool {
	adminOnly, ok := restrictions.Attributes()["admin_only"].(types.Bool)
	if !ok {
		return types.BoolUnknown()
	}

	return adminOnly
}

// deploymentEnvironmentConversion converts DrFaust92's bitbucket_deployment: repository splits into
// workspace and repository, stage becomes environment_type, and its restrictions block the object.
func deploymentEnvironmentConversion() drfaust92Conversion[deploymentEnvironmentModel] {
	return drfaust92Conversion[deploymentEnvironmentModel]{
		typeName:     "bitbucket_deployment",
		identifiedBy: []string{"workspace", "repository", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (deploymentEnvironmentModel, diag.Diagnostics) {
			workspace, repository := old.WorkspaceAndRepository("repository")
			name := old.StringAt("name")

			return deploymentEnvironmentModel{
				Workspace:       workspace,
				Repository:      repository,
				Name:            name,
				EnvironmentType: old.StringAt("stage"),
				// Without the block Bitbucket has admin_only false.
				Restrictions: restrictionsOf(old.BlockAt("restrictions").BoolAt("admin_only").ValueBool()),
				Slug:         types.StringValue(models.DeploymentEnvironmentSlug(name.ValueString())),
				// An environment a configuration made is not hidden; the read that follows tells.
				Hidden:           types.BoolValue(false),
				UUID:             old.StringAt("uuid"),
				resourceSettings: noSettings(ctx),
			}, nil
		},
	}
}
