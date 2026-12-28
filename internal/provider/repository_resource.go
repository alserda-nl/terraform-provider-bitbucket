package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// repositoryType is the resource's type, the same as DrFaust92's.
const repositoryType = "bitbucket_repository"

// repositorySlug is the slugs Bitbucket takes.
var repositorySlug = regexp.MustCompile(`^[a-z0-9_.-]+$`)

// repositorySlugRule is the rule of a repository's slug, as the errors that refuse one say it.
const repositorySlugRule = "must hold only lowercase letters, digits, underscores, dashes and dots"

// repositoryModel is bitbucket_repository's arguments and attributes.
type repositoryModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Name is the repository's name, from which Bitbucket makes its slug.
	Name types.String `tfsdk:"name"`
	// Slug names the repository in addresses.
	Slug types.String `tfsdk:"slug"`
	// ProjectKey is the key of the project the repository is in.
	ProjectKey types.String `tfsdk:"project_key"`
	// IsPrivate says only those with access to the workspace may see the repository.
	IsPrivate types.Bool `tfsdk:"is_private"`
	// Description is the repository's description, "" for none.
	Description types.String `tfsdk:"description"`
	// Website is the repository's website, "" for none.
	Website types.String `tfsdk:"website"`
	// ForkPolicy says who may fork the repository.
	ForkPolicy types.String `tfsdk:"fork_policy"`
	// Language is the repository's programming language.
	Language types.String `tfsdk:"language"`
	// HasIssues is accepted and does nothing.
	HasIssues types.Bool `tfsdk:"has_issues"`
	// HasWiki is accepted and does nothing.
	HasWiki types.Bool `tfsdk:"has_wiki"`
	// SCM is "git".
	SCM types.String `tfsdk:"scm"`
	// PipelinesEnabled says Pipelines builds run in the repository.
	PipelinesEnabled types.Bool `tfsdk:"pipelines_enabled"`
	// InheritBranchingModel says the repository follows its project's branching model.
	InheritBranchingModel types.Bool `tfsdk:"inherit_branching_model"`
	// InheritDefaultMergeStrategy says the repository follows its project's default merge strategy.
	InheritDefaultMergeStrategy types.Bool `tfsdk:"inherit_default_merge_strategy"`
	// Avatar is the picture the configuration sends, which Bitbucket never answers as sent.
	Avatar types.String `tfsdk:"avatar"`
	// UUID is the repository's UUID, in braces, by which the provider addresses it.
	UUID types.String `tfsdk:"uuid"`
	// CloneHTTPS is the address git clones the repository from over HTTPS.
	CloneHTTPS types.String `tfsdk:"clone_https"`
	// CloneSSH is the address git clones the repository from over SSH.
	CloneSSH types.String `tfsdk:"clone_ssh"`
	// EnforcedSignedCommits says the repository enforces signed commits, which only a Premium plan turns on.
	EnforcedSignedCommits types.Bool `tfsdk:"enforced_signed_commits"`
	// resourceSettings are the repository's verify and timeouts.
	resourceSettings
}

// repositoryRead is what a read of a repository answers: the repository and its two settings that
// have endpoints of their own.
type repositoryRead struct {
	// repository is the repository itself.
	repository *models.Repository
	// pipelines says its Pipelines builds are on.
	pipelines bool
	// overrides says which of its project's settings it follows.
	overrides models.OverrideSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithValidateConfig
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*repositoryResource)(nil)

// repositoryResource is bitbucket_repository.
type repositoryResource struct {
	repositoryCalls
}

// repositoryCalls are the calls bitbucket_repository and bitbucket_forked_repository share.
type repositoryCalls struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newRepositoryResource is bitbucket_repository.
func newRepositoryResource() resource.Resource {
	return &repositoryResource{}
}

// repositoryImportID is a repository's import id: its workspace, and its UUID or else its slug.
func repositoryImportID(resourceType string) importID {
	return importID{
		resourceType: resourceType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{
				attribute:     "uuid",
				uuid:          true,
				otherwise:     "slug",
				otherwiseForm: repositorySlug,
				otherwiseRule: repositorySlugRule,
			},
		},
	}
}

func (r *repositoryResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = repositoryType
}

func (r *repositoryResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := repositoryPlace()
	maps.Copy(attributes, repositorySettings())
	attributes["has_issues"] = droppedArgument("Bitbucket no longer answers whether a repository has an issue tracker.")
	attributes["has_wiki"] = droppedArgument("Bitbucket no longer answers whether a repository has a wiki.")

	resp.Schema = schema.Schema{
		MarkdownDescription: "A repository. Once it is in the state the provider addresses it by its UUID, so a rename, in " +
			"Terraform or outside it, never loses it. A refresh reads the repository, its Pipelines setting and its override " +
			"settings: three requests. An API token needs the scopes `read:repository:bitbucket`, `admin:repository:bitbucket` " +
			"and `delete:repository:bitbucket`; reading the two settings takes `admin:repository:bitbucket`, in a refresh too.",
		Version:    schemaVersion,
		Attributes: withSettings(ctx, attributes),
	}
}

// repositoryPlace is the attributes that name and place a repository: its workspace, project, name,
// slug, UUID and clone addresses.
func repositoryPlace() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"workspace": workspaceAttribute(),
		"name": schema.StringAttribute{
			MarkdownDescription: "The repository's name. Bitbucket refuses a name that equals another repository's name when " +
				"case is ignored and a space counts as a dash, such as `Web Site` next to `web-site`. Changing it renames the " +
				"repository, which Bitbucket moves to the slug its new name makes.",
			Required:   true,
			Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"slug": schema.StringAttribute{
			MarkdownDescription: "The repository's slug, as in bitbucket.org/acme/website: lowercase letters, digits, " +
				"underscores, dashes and dots. Left out, the create takes the slug Bitbucket makes from `name`: lower case, " +
				"a dash for every other character, one where several meet and none at the ends, at most 62 characters. " +
				"Bitbucket refuses every change to a repository at a slug its name does not make, other than a rename to a " +
				"name whose slug is free. A rename moves the repository to the slug of its new name, so a slug set with a new " +
				"name must be that one; no call changes the slug alone.",
			Optional:   true,
			Computed:   true,
			Validators: []validator.String{stringvalidator.RegexMatches(repositorySlug, repositorySlugRule)},
		},
		"project_key": schema.StringAttribute{
			MarkdownDescription: "The key of the project the repository is in. Left out, the create puts it in the workspace's " +
				"oldest project. Changing it moves the repository to that project.",
			Optional:      true,
			Computed:      true,
			Validators:    []validator.String{stringvalidator.RegexMatches(projectKey, projectKeyRule)},
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"uuid": schema.StringAttribute{
			MarkdownDescription: "The repository's UUID, in braces, which a rename keeps.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"clone_https": schema.StringAttribute{
			MarkdownDescription: "The address git clones the repository from over HTTPS.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"clone_ssh": schema.StringAttribute{
			MarkdownDescription: "The address git clones the repository from over SSH.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"enforced_signed_commits": schema.BoolAttribute{
			MarkdownDescription: "Whether the repository enforces signed commits, a setting only a Premium plan can turn on.",
			Computed:            true,
			PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
		},
	}
}

// repositorySettings is the repository's settings, Pipelines among them.
func repositorySettings() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"is_private": schema.BoolAttribute{
			MarkdownDescription: "Whether only those with access to the workspace may see the repository. True by default. " +
				"Bitbucket refuses a public repository in a private project.",
			Optional: true,
			Computed: true,
			Default:  booldefault.StaticBool(true),
		},
		"description": schema.StringAttribute{
			MarkdownDescription: "The repository's description, empty by default.",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString(""),
		},
		"website": schema.StringAttribute{
			MarkdownDescription: "The repository's website, empty by default.",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString(""),
		},
		"fork_policy": schema.StringAttribute{
			MarkdownDescription: "Who may fork the repository: `allow_forks`, the default, `no_public_forks` or `no_forks`. " +
				"Bitbucket refuses `no_public_forks` for a public repository.",
			Optional:   true,
			Computed:   true,
			Default:    stringdefault.StaticString(models.ForkPolicyAllowForks),
			Validators: []validator.String{oneForkPolicy()},
		},
		"language": schema.StringAttribute{
			MarkdownDescription: "The repository's programming language, such as `go`; an empty one clears it. Left out, it " +
				"stays as Bitbucket has it, empty for a new repository.",
			Optional:      true,
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"scm": schema.StringAttribute{
			MarkdownDescription: "The repository's version control system: `git`, the only one Bitbucket keeps, and the default.",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString("git"),
			Validators:          []validator.String{stringvalidator.OneOf("git")},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"pipelines_enabled": schema.BoolAttribute{
			MarkdownDescription: "Whether Pipelines builds run in the repository. False by default. Switching them on in a " +
				"repository without deployment environments makes Bitbucket add the hidden environments Test, Staging and " +
				"Production a few seconds later, which a `bitbucket_deployment_environment` of that name and type takes over, " +
				"whatever the name's case. In some workspaces Bitbucket refuses an OAuth consumer that switches " +
				"them on: `Two-step verification must be set up for this user`.",
			Optional: true,
			Computed: true,
			Default:  booldefault.StaticBool(false),
		},
		"inherit_branching_model":        inheritAttribute("branching model"),
		"inherit_default_merge_strategy": inheritAttribute("default merge strategy"),
		"avatar":                         avatarAttribute("The repository's picture, as a data URL, such as `data:image/png;base64,...`."),
	}
}

// oneForkPolicy refuses a fork policy Bitbucket does not have.
func oneForkPolicy() validator.String {
	return stringvalidator.OneOf(models.ForkPolicyAllowForks, models.ForkPolicyNoPublicForks, models.ForkPolicyNoForks)
}

func (r *repositoryResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config repositoryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkForkPolicy(config, &resp.Diagnostics)
}

// checkForkPolicy refuses the fork policy no_public_forks of a public repository, as Bitbucket does.
func checkForkPolicy(config repositoryModel, diags *diag.Diagnostics) {
	public := !config.IsPrivate.IsNull() && !config.IsPrivate.IsUnknown() && !config.IsPrivate.ValueBool()
	if public && config.ForkPolicy.ValueString() == models.ForkPolicyNoPublicForks {
		diags.AddAttributeError(
			path.Root("fork_policy"),
			"Invalid fork policy",
			"Bitbucket refuses the fork policy no_public_forks for a public repository: set allow_forks, or make the repository private.",
		)
	}
}

// ModifyPlan plans the slug: a create's slug is the configured one or else the one Bitbucket makes from
// the name, and an update's as planRename plans it.
func (r *repositoryResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan, config repositoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.State.Raw.IsNull() {
		if config.Slug.IsNull() && !plan.Name.IsUnknown() {
			slugOfName(ctx, plan.Name.ValueString(), resp)
		}

		return
	}

	var state repositoryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	planRename(ctx, resp, plan, config, state)
}

// planRename plans an update's slug: it stays while the name does, and a rename moves the repository to
// its new name's slug. A slug that no call can give the repository is refused here, before anything is
// sent.
func planRename(ctx context.Context, resp *resource.ModifyPlanResponse, plan, config, state repositoryModel) {
	slug, slugKnown := config.Slug.ValueString(), !config.Slug.IsNull() && !config.Slug.IsUnknown()
	switch {
	case plan.Name.Equal(state.Name):
		if slugKnown && slug != state.Slug.ValueString() {
			resp.Diagnostics.AddAttributeError(path.Root("slug"), "Cannot change the slug alone", fmt.Sprintf(
				"No call changes a repository's slug: Bitbucket moves a repository to the slug of its new name, so it stays "+
					"at %s while its name stays %q. Change the name, or set the slug back to %s.",
				state.Slug.ValueString(), state.Name.ValueString(), state.Slug.ValueString(),
			))
		}

		// The framework plans an unconfigured slug as unknown whenever anything else changes.
		if config.Slug.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("slug"), state.Slug)...)
		}
	case plan.Name.IsUnknown():
		slugMoves(ctx, resp, config)
	default:
		moved := models.RepositorySlug(plan.Name.ValueString())
		if slugKnown && slug != moved {
			resp.Diagnostics.AddAttributeError(path.Root("slug"), "Invalid slug for the new name", fmt.Sprintf(
				"Bitbucket moves a renamed repository to the slug of its new name: %q moves it to %s, not %s. Set the slug to "+
					"%s, or leave it out.",
				plan.Name.ValueString(), moved, slug, moved,
			))
			return
		}

		slugMoves(ctx, resp, config)
	}
}

// slugOfName plans a create's slug from the name, as Bitbucket makes a renamed repository's slug, and
// refuses a name that makes none.
func slugOfName(ctx context.Context, name string, resp *resource.ModifyPlanResponse) {
	slug := models.RepositorySlug(name)
	if slug == "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Cannot make a slug from the name", fmt.Sprintf(
			"Left out, the slug is made from the name as Bitbucket makes it at a rename, and %q makes an empty one: "+
				"it holds no letter or digit. Set slug.",
			name,
		))
		return
	}

	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("slug"), slug)...)
}

// slugMoves plans a rename: the slug, unless configured, and the clone addresses are known after it.
func slugMoves(ctx context.Context, resp *resource.ModifyPlanResponse, config repositoryModel) {
	if config.Slug.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("slug"), types.StringUnknown())...)
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("clone_https"), types.StringUnknown())...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("clone_ssh"), types.StringUnknown())...)
}

func (r *repositoryResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (r *repositoryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan repositoryModel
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

	workspace := plan.Workspace.ValueString()
	slug := plan.Slug.ValueString()
	// Left out, the slug is the one Bitbucket makes from the name at a rename.
	if plan.Slug.IsUnknown() {
		slug = models.RepositorySlug(plan.Name.ValueString())
	}

	created, err := r.data.client.Repositories.Create(ctx, workspace, slug, models.RepositoryRequest{
		SCM:         "git",
		IsPrivate:   plan.IsPrivate.ValueBool(),
		Project:     projectKeyOf(plan.ProjectKey),
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
		Website:     plan.Website.ValueString(),
		Language:    plan.Language.ValueString(),
		ForkPolicy:  plan.ForkPolicy.ValueString(),
		Links:       avatarLinks(plan.Avatar),
	})
	switch {
	case repositorySlugTaken(err):
		resp.Diagnostics.Append(repositoryImportID(repositoryType).alreadyThere(fmt.Sprintf("repository %s", slug), workspace, slug))
		return
	case err != nil:
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot create repository %s", slug), err, r.data.credential))
		return
	}

	plan.UUID = types.StringValue(created.UUID)
	r.settle(ctx, settings, &plan, created, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *repositoryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state repositoryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if _, found := r.refresh(ctx, &state, resp); found {
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
	}
}

// refresh reads the repository into state and returns what it read. A repository Bitbucket does not have
// leaves the state, and either that or an error reports it not found.
func (c repositoryCalls) refresh(ctx context.Context, state *repositoryModel, resp *resource.ReadResponse) (repositoryRead, bool) {
	// An import by slug leaves the UUID null.
	identifier := cmp.Or(state.UUID.ValueString(), state.Slug.ValueString())
	read, err := c.read(ctx, state.Workspace.ValueString(), identifier)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "repository", map[string]any{
			"workspace":  state.Workspace.ValueString(),
			"repository": identifier,
			"error":      err.Error(),
		})
		return repositoryRead{}, false
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read repository %s", identifier), err, c.data.credential))
		return repositoryRead{}, false
	}

	repository := read.repository
	state.Name = types.StringValue(repository.Name)
	state.Slug = types.StringValue(repository.Slug)
	state.ProjectKey = types.StringValue(repository.Project.Key)
	state.IsPrivate = types.BoolValue(repository.IsPrivate)
	state.Description = types.StringValue(repository.Description)
	state.Website = types.StringValue(repository.Website)
	state.ForkPolicy = types.StringValue(repository.ForkPolicy)
	state.Language = types.StringValue(repository.Language)
	state.SCM = types.StringValue(repository.SCM)
	state.PipelinesEnabled = types.BoolValue(read.pipelines)
	state.InheritBranchingModel = types.BoolValue(read.overrides.BranchingModel)
	state.InheritDefaultMergeStrategy = types.BoolValue(read.overrides.DefaultMergeStrategy)
	state.UUID = types.StringValue(repository.UUID)
	state.CloneHTTPS = types.StringValue(cloneLink(repository, "https"))
	state.CloneSSH = types.StringValue(cloneLink(repository, "ssh"))
	state.EnforcedSignedCommits = types.BoolValue(repository.EnforcedSignedCommits)

	return read, true
}

func (r *repositoryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state repositoryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.update(ctx, req, &plan, state, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
}

// update sends what the plan changes of the repository and its settings, and reports whether the plan
// goes into the state: not when a write failed.
func (c repositoryCalls) update(ctx context.Context, req resource.UpdateRequest, plan *repositoryModel, state repositoryModel, diags *diag.Diagnostics) bool {
	only, settingsDiags := settingsOnly(ctx, req)
	diags.Append(settingsDiags...)
	if diags.HasError() || only {
		return !diags.HasError()
	}

	settings, settingsDiags := c.data.verify.overriddenBy(ctx, plan.Verify)
	diags.Append(settingsDiags...)
	ctx, cancel, timeoutDiags := c.data.withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	diags.Append(timeoutDiags...)
	if diags.HasError() {
		return false
	}

	written, ok := c.sendUpdate(ctx, *plan, state, diags)
	if !ok || !c.sendSettings(ctx, settings, *plan, &state, diags) {
		return false
	}

	plan.answered(c.readBack(ctx, *plan, written, diags))

	return true
}

func (r *repositoryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state repositoryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.remove(ctx, state, &resp.Diagnostics)
}

// remove deletes the repository; one Bitbucket no longer has is gone already.
func (c repositoryCalls) remove(ctx context.Context, state repositoryModel, diags *diag.Diagnostics) {
	ctx, cancel, timeoutDiags := c.data.withTimeout(ctx, "delete", state.Timeouts.Delete)
	defer cancel()
	diags.Append(timeoutDiags...)
	if diags.HasError() {
		return
	}

	err := c.data.client.Repositories.Delete(ctx, state.Workspace.ValueString(), state.UUID.ValueString())
	if err != nil && !errors.Is(err, client.ErrNotFound) {
		diags.Append(callError(fmt.Sprintf("Cannot delete repository %s", state.Slug.ValueString()), err, c.data.credential))
	}
}

func (r *repositoryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	repositoryImportID(repositoryType).importState(ctx, req, resp)
}

func (r *repositoryResource) MoveState(context.Context) []resource.StateMover {
	return repositoryConversion().movers()
}

func (r *repositoryResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return repositoryConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *repositoryResource) importForm() importID {
	return repositoryImportID(repositoryType)
}

// read reads the repository by its UUID or its slug, with its Pipelines setting, off while Bitbucket
// answers 404 for it, and its override settings.
func (c repositoryCalls) read(ctx context.Context, workspace, identifier string) (repositoryRead, error) {
	repository, err := c.data.client.Repositories.Get(ctx, workspace, identifier)
	if err != nil {
		return repositoryRead{}, err
	}

	// The settings go by the UUID: an import by slug knows no more.
	config, err := c.data.client.Pipelines.GetConfig(ctx, workspace, repository.UUID)
	switch {
	case errors.Is(err, client.ErrNotFound):
		config = &models.PipelinesConfig{}
	case err != nil:
		return repositoryRead{}, err
	}

	overrides, err := c.data.client.Repositories.GetOverrideSettings(ctx, workspace, repository.UUID)
	if err != nil {
		return repositoryRead{}, err
	}

	return repositoryRead{
		repository: repository,
		pipelines:  config.Enabled,
		overrides:  *overrides,
	}, nil
}

// sendUpdate sends what changed of the repository itself and returns the answer, with a nil repository
// when nothing was sent.
func (c repositoryCalls) sendUpdate(ctx context.Context, plan, state repositoryModel, diags *diag.Diagnostics) (repositoryRead, bool) {
	written := repositoryRead{pipelines: plan.PipelinesEnabled.ValueBool()}

	update := models.RepositoryUpdate{
		Description: new(plan.Description.ValueString()),
		Website:     new(plan.Website.ValueString()),
		IsPrivate:   new(plan.IsPrivate.ValueBool()),
	}
	changed := !plan.Description.Equal(state.Description) || !plan.Website.Equal(state.Website) || !plan.IsPrivate.Equal(state.IsPrivate)
	if !plan.ForkPolicy.IsUnknown() {
		update.ForkPolicy = new(plan.ForkPolicy.ValueString())
		changed = changed || !plan.ForkPolicy.Equal(state.ForkPolicy)
	}
	if !plan.Name.Equal(state.Name) {
		update.Name, changed = new(plan.Name.ValueString()), true
	}
	if !plan.Language.Equal(state.Language) && !plan.Language.IsUnknown() {
		update.Language, changed = new(plan.Language.ValueString()), true
	}
	if !plan.ProjectKey.Equal(state.ProjectKey) && !plan.ProjectKey.IsUnknown() {
		update.Project, changed = projectKeyOf(plan.ProjectKey), true
	}
	if links := avatarChange(plan.Avatar, state.Avatar); links != nil {
		update.Links, changed = links, true
	}
	if !changed {
		return written, true
	}

	repository, err := c.data.client.Repositories.Update(ctx, plan.Workspace.ValueString(), state.UUID.ValueString(), update)
	if err != nil {
		diags.Append(updateError(state, err, c.data.credential))
		return repositoryRead{}, false
	}

	written.repository = repository
	return written, true
}

// sendSettings switches Pipelines and sets the override settings: those the plan changes from state, or,
// for a new repository (nil state), Pipelines always and the override settings when configured. Each goes
// out again while it answers 404, as a repository can straight after its create; it reports success.
func (c repositoryCalls) sendSettings(ctx context.Context, settings verifySettings, plan repositoryModel, state *repositoryModel, diags *diag.Diagnostics) bool {
	workspace, uuid := plan.Workspace.ValueString(), plan.UUID.ValueString()
	what := fmt.Sprintf("repository %s", cmp.Or(plan.Slug.ValueString(), plan.Name.ValueString()))

	if state == nil || !plan.PipelinesEnabled.Equal(state.PipelinesEnabled) {
		_, err := callAgain(ctx, settings, what, func() (*models.PipelinesConfig, error) {
			return c.data.client.Pipelines.UpdateConfig(ctx, workspace, uuid, models.PipelinesConfigRequest{Enabled: plan.PipelinesEnabled.ValueBool()})
		})
		if err != nil {
			diags.Append(callError(fmt.Sprintf("Cannot switch the Pipelines of %s", what), err, c.data.credential))
			return false
		}
	}

	var overrides models.OverrideSettingsUpdate
	if changedFrom(plan.InheritBranchingModel, state, func(m *repositoryModel) types.Bool { return m.InheritBranchingModel }) {
		overrides.BranchingModel = new(plan.InheritBranchingModel.ValueBool())
	}
	if changedFrom(plan.InheritDefaultMergeStrategy, state, func(m *repositoryModel) types.Bool { return m.InheritDefaultMergeStrategy }) {
		overrides.DefaultMergeStrategy = new(plan.InheritDefaultMergeStrategy.ValueBool())
	}
	if overrides.BranchingModel == nil && overrides.DefaultMergeStrategy == nil {
		return true
	}

	_, err := callAgain(ctx, settings, what, func() (struct{}, error) {
		return struct{}{}, c.data.client.Repositories.UpdateOverrideSettings(ctx, workspace, uuid, overrides)
	})
	if err != nil {
		diags.Append(callError(fmt.Sprintf("Cannot change the override settings of %s", what), err, c.data.credential))
		return false
	}

	return true
}

// settle sends a new repository's settings, Pipelines always, reads it back and sets what the plan
// leaves unknown. A setting that fails leaves the repository in the state, which Terraform marks for
// replacement.
func (c repositoryCalls) settle(ctx context.Context, settings verifySettings, plan *repositoryModel, created *models.Repository, diags *diag.Diagnostics) {
	written := repositoryRead{
		repository: created,
		pipelines:  plan.PipelinesEnabled.ValueBool(),
		overrides:  created.OverrideSettings,
	}
	if c.sendSettings(ctx, settings, *plan, nil, diags) {
		written = c.readBack(ctx, *plan, written, diags)
	}

	plan.answered(written)
}

// changedFrom reports whether a known planned setting changes it from state, or, without a state, whether
// it is set at all.
func changedFrom(planned types.Bool, state *repositoryModel, stated func(*repositoryModel) types.Bool) bool {
	if planned.IsNull() || planned.IsUnknown() {
		return false
	}

	return state == nil || !planned.Equal(stated(state))
}

// readBack reads the repository after a write until it answers as configured, and warns when it does
// not. It returns the last answer, or written when no read answered.
func (c repositoryCalls) readBack(ctx context.Context, plan repositoryModel, written repositoryRead, diags *diag.Diagnostics) repositoryRead {
	workspace, uuid := plan.Workspace.ValueString(), plan.UUID.ValueString()
	read, readDiags := verifyWriteOr(
		ctx,
		c.data.verify,
		plan.Verify,
		fmt.Sprintf("repository %s", cmp.Or(plan.Slug.ValueString(), plan.Name.ValueString())),
		written,
		func(ctx context.Context) (repositoryRead, error) {
			return c.read(ctx, workspace, uuid)
		},
		func(read repositoryRead) checks {
			repository := read.repository
			var c checks
			c.addString("name", plan.Name, repository.Name)
			c.addString("slug", plan.Slug, repository.Slug)
			c.addString("project_key", plan.ProjectKey, repository.Project.Key)
			c.addBool("is_private", plan.IsPrivate, repository.IsPrivate)
			c.addString("description", plan.Description, repository.Description)
			c.addString("website", plan.Website, repository.Website)
			c.addString("fork_policy", plan.ForkPolicy, repository.ForkPolicy)
			c.addString("language", plan.Language, repository.Language)
			c.addBool("pipelines_enabled", plan.PipelinesEnabled, read.pipelines)
			c.addBool("inherit_branching_model", plan.InheritBranchingModel, read.overrides.BranchingModel)
			c.addBool("inherit_default_merge_strategy", plan.InheritDefaultMergeStrategy, read.overrides.DefaultMergeStrategy)
			return c
		},
	)
	diags.Append(readDiags...)

	return read
}

// answered sets what the plan leaves unknown from Bitbucket's answer. Without one nothing is unknown:
// an update that sends nothing to the repository itself keeps its name, and so its slug.
func (m *repositoryModel) answered(read repositoryRead) {
	repository := read.repository
	if repository == nil {
		return
	}

	m.Slug = knownOr(m.Slug, repository.Slug)
	m.ProjectKey = knownOr(m.ProjectKey, repository.Project.Key)
	m.ForkPolicy = knownOr(m.ForkPolicy, repository.ForkPolicy)
	m.Language = knownOr(m.Language, repository.Language)
	m.InheritBranchingModel = knownBoolOr(m.InheritBranchingModel, read.overrides.BranchingModel)
	m.InheritDefaultMergeStrategy = knownBoolOr(m.InheritDefaultMergeStrategy, read.overrides.DefaultMergeStrategy)
	m.UUID = knownOr(m.UUID, repository.UUID)
	m.CloneHTTPS = knownOr(m.CloneHTTPS, cloneLink(repository, "https"))
	m.CloneSSH = knownOr(m.CloneSSH, cloneLink(repository, "ssh"))
	m.EnforcedSignedCommits = knownBoolOr(m.EnforcedSignedCommits, repository.EnforcedSignedCommits)
}

// cloneLink returns the repository's clone address of protocol, "https" or "ssh", or "" without one.
func cloneLink(repository *models.Repository, protocol string) string {
	for _, link := range repository.Links.Clone {
		if link.Name == protocol {
			return link.Href
		}
	}

	return ""
}

// projectKeyOf names the project of key, nil when the configuration leaves it to Bitbucket.
func projectKeyOf(key types.String) *models.ProjectKey {
	if key.IsNull() || key.IsUnknown() {
		return nil
	}

	return &models.ProjectKey{Key: key.ValueString()}
}

// updateError is the error of a repository's update, which says what Bitbucket still takes when it refused
// the name of a repository at a slug its name does not make.
func updateError(state repositoryModel, err error, credential string) diag.Diagnostic {
	summary := fmt.Sprintf("Cannot update repository %s", state.Slug.ValueString())
	name, slug := state.Name.ValueString(), state.Slug.ValueString()
	made := models.RepositorySlug(name)
	if made == slug || !repositoryNameRefused(err) {
		return callError(summary, err, credential)
	}

	// A slug no name makes cannot be kept: every rename moves the repository.
	keep := ""
	if models.RepositorySlug(slug) == slug {
		keep = fmt.Sprintf(" To keep the slug, rename the repository to %q in Bitbucket's web interface and set name to it.", slug)
	}

	return diag.NewErrorDiagnostic(summary, fmt.Sprintf(
		"%s\n\nBitbucket refuses every change to a repository at a slug its name does not make, as %q makes %s, "+
			"other than a rename to a name whose slug is free, which moves the repository there.%s",
		err, name, made, keep,
	))
}

// repositoryNameRefused reports whether err is Bitbucket's refusal of a repository's name.
func repositoryNameRefused(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && len(apiErr.Fields["name"]) > 0
}

// repositorySlugTaken reports whether err is Bitbucket's refusal of a slug the workspace has.
func repositorySlugTaken(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest &&
		strings.Contains(apiErr.Message, "with this Slug and Owner already exists")
}

// droppedArgument is an argument of DrFaust92's that Bitbucket no longer takes: it is accepted, does
// nothing and warns, so a configuration written for DrFaust92 keeps working.
func droppedArgument(gone string) schema.Attribute {
	return schema.BoolAttribute{
		MarkdownDescription: fmt.Sprintf("%s Accepted for configurations written for DrFaust92/bitbucket, it does nothing; a later "+
			"major version removes it.", gone),
		Optional:           true,
		DeprecationMessage: fmt.Sprintf("%s The argument does nothing; remove it.", gone),
	}
}

// inheritAttribute is one of the project's settings a repository can follow.
func inheritAttribute(setting string) schema.Attribute {
	return schema.BoolAttribute{
		MarkdownDescription: fmt.Sprintf("Whether the repository follows its project's %s rather than its own. Left out, it "+
			"stays as Bitbucket has it: a new repository follows it.", setting),
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
	}
}

// repositoryConversion converts DrFaust92's bitbucket_repository: owner becomes workspace, and avatar
// stays null, as DrFaust92's link block holds the address Bitbucket answers, never a picture that was sent.
func repositoryConversion() drfaust92Conversion[repositoryModel] {
	return drfaust92Conversion[repositoryModel]{
		typeName:     repositoryType,
		identifiedBy: []string{"workspace", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (repositoryModel, diag.Diagnostics) {
			return repositoryModel{
				Workspace:   old.WorkspaceAt("owner"),
				Name:        old.StringAt("name"),
				Slug:        old.StringAt("slug"),
				ProjectKey:  old.StringAt("project_key"),
				IsPrivate:   old.BoolAt("is_private"),
				Description: types.StringValue(old.StringAt("description").ValueString()),
				Website:     types.StringValue(old.StringAt("website").ValueString()),
				// Bitbucket's own default, for a repository whose create left it out.
				ForkPolicy: types.StringValue(cmp.Or(old.StringAt("fork_policy").ValueString(), models.ForkPolicyAllowForks)),
				Language:   old.TextAt("language"),
				// DrFaust92 keeps false for an argument never set, which the configuration then leaves out.
				HasIssues:                   trueOrNull(old.BoolAt("has_issues")),
				HasWiki:                     trueOrNull(old.BoolAt("has_wiki")),
				SCM:                         types.StringValue("git"),
				PipelinesEnabled:            old.BoolAt("pipelines_enabled"),
				InheritBranchingModel:       old.BoolAt("inherit_branching_model"),
				InheritDefaultMergeStrategy: old.BoolAt("inherit_default_merge_strategy"),
				Avatar:                      types.StringNull(),
				UUID:                        old.StringAt("uuid"),
				CloneHTTPS:                  old.StringAt("clone_https"),
				CloneSSH:                    old.StringAt("clone_ssh"),
				resourceSettings:            noSettings(ctx),
			}, nil
		},
	}
}

// trueOrNull returns true for true, and null otherwise.
func trueOrNull(value types.Bool) types.Bool {
	if value.ValueBool() {
		return value
	}

	return types.BoolNull()
}
