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
	"github.com/hashicorp/terraform-plugin-framework/diag"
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

// projectType is the resource's type, the same as DrFaust92's.
const projectType = "bitbucket_project"

// projectKey is the keys Bitbucket takes: a letter, then ASCII letters, digits and underscores.
var projectKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// projectKeyRule is the rule of a project's key, as the errors that refuse one say it.
const projectKeyRule = "must start with a letter and hold only ASCII letters, digits and underscores"

// projectModel is bitbucket_project's arguments and attributes.
type projectModel struct {
	// Workspace is the workspace the project is in.
	Workspace types.String `tfsdk:"workspace"`
	// Key names the project in its workspace and in addresses.
	Key types.String `tfsdk:"key"`
	// Name is the project's name.
	Name types.String `tfsdk:"name"`
	// Description is the project's description, "" for none.
	Description types.String `tfsdk:"description"`
	// IsPrivate says only the workspace's members may see the project.
	IsPrivate types.Bool `tfsdk:"is_private"`
	// Avatar is the picture the configuration sends, which Bitbucket never answers as sent.
	Avatar types.String `tfsdk:"avatar"`
	// UUID is the project's UUID, in braces.
	UUID types.String `tfsdk:"uuid"`
	// HasPubliclyVisibleRepos says anyone may see one of the project's repositories.
	HasPubliclyVisibleRepos types.Bool `tfsdk:"has_publicly_visible_repos"`
	// EnforcedSignedCommits says the project enforces signed commits, which only a Premium plan turns on.
	EnforcedSignedCommits types.Bool `tfsdk:"enforced_signed_commits"`
	// resourceSettings are the project's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*projectResource)(nil)

// projectResource is bitbucket_project.
type projectResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newProjectResource is bitbucket_project.
func newProjectResource() resource.Resource {
	return &projectResource{}
}

// projectImportID is the project's import id: its workspace and its key, the API's path.
func projectImportID() importID {
	return importID{
		resourceType: projectType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "key"},
		},
	}
}

func (r *projectResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = projectType
}

func (r *projectResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A project: a group of a workspace's repositories. " +
			"A refresh that does not find the project by its key looks for its UUID among the workspace's projects, so a key " +
			"changed outside Terraform shows in the plan. " +
			"An API token needs the scopes `read:project:bitbucket` and `admin:project:bitbucket`.",
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace": workspaceAttribute(),
			"key": schema.StringAttribute{
				MarkdownDescription: "The project's key, which names it in addresses: a letter, then ASCII letters, digits and " +
					"underscores. Keys are case-sensitive, so `WEB` and `web` are two projects. Changing it renames the project, " +
					"which keeps its UUID and its repositories.",
				Required:   true,
				Validators: []validator.String{stringvalidator.RegexMatches(projectKey, projectKeyRule)},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The project's name. No two projects of a workspace have the same name, though the same name " +
					"in other capitals is another one.",
				Required:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "The project's description, empty by default.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(""),
			},
			"is_private": schema.BoolAttribute{
				MarkdownDescription: "Whether only the workspace's members may see the project. True by default. Bitbucket refuses " +
					"to make a project private while it holds a public repository.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"avatar": avatarAttribute("The project's picture: a PNG, JPEG or GIF image, as its address, which Bitbucket " +
				"downloads, or as a data URL, such as `data:image/png;base64,...`."),
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The project's UUID, in braces, which a change of `key` keeps.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"has_publicly_visible_repos": schema.BoolAttribute{
				MarkdownDescription: "Whether anyone may see one of the project's repositories.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"enforced_signed_commits": schema.BoolAttribute{
				MarkdownDescription: "Whether the project enforces signed commits, a setting only a Premium plan can turn on.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		}),
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out.
func (r *projectResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectModel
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

	workspace, key := plan.Workspace.ValueString(), plan.Key.ValueString()
	created, err := r.data.client.Projects.Create(ctx, workspace, models.ProjectRequest{
		Key:         key,
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
		IsPrivate:   plan.IsPrivate.ValueBool(),
		Links:       avatarLinks(plan.Avatar),
	})
	switch {
	case projectKeyTaken(err):
		resp.Diagnostics.Append(projectImportID().alreadyThere(fmt.Sprintf("project %s", key), workspace, key))
		return
	case err != nil:
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot create project %s", key), err, r.data.credential))
		return
	}

	plan.answered(r.readBack(ctx, plan, created, &resp.Diagnostics))
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project, err := r.find(ctx, state)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "project", map[string]any{
			"workspace": state.Workspace.ValueString(),
			"key":       state.Key.ValueString(),
			"uuid":      state.UUID.ValueString(),
			"error":     err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read project %s", state.Key.ValueString()), err, r.data.credential))
		return
	}

	state.Key = types.StringValue(project.Key)
	state.Name = types.StringValue(project.Name)
	state.Description = types.StringValue(project.Description)
	state.IsPrivate = types.BoolValue(project.IsPrivate)
	state.answered(project)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !only {
		ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
		defer cancel()
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		written, ok := r.sendUpdate(ctx, plan, state, &resp.Diagnostics)
		if !ok {
			return
		}

		plan.answered(r.readBack(ctx, plan, written, &resp.Diagnostics))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	settings, diags := r.data.verify.overriddenBy(ctx, state.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := r.data.withTimeout(ctx, "delete", state.Timeouts.Delete)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The state's key can name another project by now, when a destroy runs without a refresh.
	project, err := r.find(ctx, state)
	if errors.Is(err, client.ErrNotFound) {
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot delete project %s", state.Key.ValueString()), err, r.data.credential))
		return
	}

	workspace, key := state.Workspace.ValueString(), project.Key

	// Bitbucket can refuse the delete as non-empty for a moment after the delete of the project's last
	// repository, which Terraform sends first.
	verifyErr := client.Verify(
		ctx,
		func(context.Context) (bool, error) {
			err = r.data.client.Projects.Delete(ctx, workspace, key)
			if projectNotEmpty(err) {
				// Not wrapped, so Verify tries again.
				return false, fmt.Errorf("the project still holds a repository: %s", err.Error())
			}

			return true, nil
		},
		client.WithInterval(settings.interval),
		client.WithMaxAttempts(settings.maxAttempts),
	)
	if err == nil {
		err = verifyErr
	}
	if err != nil && !errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot delete project %s", key), err, r.data.credential))
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectImportID().importState(ctx, req, resp)
}

func (r *projectResource) MoveState(context.Context) []resource.StateMover {
	return projectConversion().movers()
}

func (r *projectResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return projectConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *projectResource) importForm() importID {
	return projectImportID()
}

// sendUpdate sends the update to the key the state holds, once it has checked that the key still names
// the project: Bitbucket creates a project at a key it does not have. It returns the project as the
// update answers it.
func (r *projectResource) sendUpdate(ctx context.Context, plan, state projectModel, diags *diag.Diagnostics) (*models.Project, bool) {
	workspace, key := state.Workspace.ValueString(), state.Key.ValueString()
	summary := fmt.Sprintf("Cannot update project %s", key)

	current, err := r.data.client.Projects.Get(ctx, workspace, key)
	switch {
	case errors.Is(err, client.ErrNotFound) || err == nil && !strings.EqualFold(current.UUID, state.UUID.ValueString()):
		diags.AddError(summary, fmt.Sprintf(
			"The key %s no longer names the project in the state, whose UUID is %s: its key was changed outside "+
				"Terraform. A refresh finds it by its UUID; plan again without -refresh=false.",
			key, state.UUID.ValueString(),
		))
		return nil, false
	case err != nil:
		diags.Append(callError(summary, err, r.data.credential))
		return nil, false
	}

	update := models.ProjectUpdate{
		Name:        new(plan.Name.ValueString()),
		Description: new(plan.Description.ValueString()),
		IsPrivate:   new(plan.IsPrivate.ValueBool()),
	}
	if !plan.Key.Equal(state.Key) {
		update.Key = new(plan.Key.ValueString())
	}
	update.Links = avatarChange(plan.Avatar, state.Avatar)

	written, err := r.data.client.Projects.Update(ctx, workspace, key, update)
	if err != nil {
		diags.Append(callError(summary, err, r.data.credential))
		return nil, false
	}

	return written, true
}

// readBack reads the project after a write until it answers as configured, and warns when it does not.
// It returns the last answer, or written when no read answered.
func (r *projectResource) readBack(ctx context.Context, plan projectModel, written *models.Project, diags *diag.Diagnostics) *models.Project {
	workspace, key := plan.Workspace.ValueString(), plan.Key.ValueString()
	project, readDiags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		fmt.Sprintf("project %s", key),
		written,
		func(ctx context.Context) (*models.Project, error) {
			return r.data.client.Projects.Get(ctx, workspace, key)
		},
		func(project *models.Project) checks {
			var c checks
			c.addString("key", plan.Key, project.Key)
			c.addString("name", plan.Name, project.Name)
			c.addString("description", plan.Description, project.Description)
			c.addBool("is_private", plan.IsPrivate, project.IsPrivate)
			return c
		},
	)
	diags.Append(readDiags...)

	return project
}

// find reads the project by its key, or else looks for its UUID among the workspace's projects, as a
// key changed outside Terraform no longer names it, or names another project. A project found by
// neither is an error matching client.ErrNotFound.
func (r *projectResource) find(ctx context.Context, state projectModel) (*models.Project, error) {
	workspace, key, uuid := state.Workspace.ValueString(), state.Key.ValueString(), state.UUID.ValueString()
	project, err := r.data.client.Projects.Get(ctx, workspace, key)
	switch {
	case state.UUID.IsNull(), err == nil && strings.EqualFold(project.UUID, uuid):
		return project, err
	case err != nil && !errors.Is(err, client.ErrNotFound):
		return nil, err
	}

	projects, err := r.data.client.Workspaces.ListProjects(ctx, workspace)
	if err != nil {
		return nil, err
	}

	i := slices.IndexFunc(projects, func(project models.Project) bool { return strings.EqualFold(project.UUID, uuid) })
	if i < 0 {
		return nil, fmt.Errorf("%w: the key %s names no project of the UUID %s, and no other key does", client.ErrNotFound, key, uuid)
	}

	return &projects[i], nil
}

// answered sets what only Bitbucket gives: the UUID, whether a repository of the project is public,
// and whether the project enforces signed commits.
func (m *projectModel) answered(project *models.Project) {
	m.UUID = types.StringValue(project.UUID)
	m.HasPubliclyVisibleRepos = types.BoolValue(project.HasPubliclyVisibleRepos)
	m.EnforcedSignedCommits = types.BoolValue(project.EnforcedSignedCommits)
}

// projectKeyTaken reports whether err is Bitbucket's refusal of a key the workspace has.
func projectKeyTaken(err error) bool {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		return false
	}

	return slices.ContainsFunc(apiErr.Fields["__all__"], func(message string) bool {
		return strings.Contains(message, "and Key already exists")
	})
}

// projectNotEmpty reports whether err is Bitbucket's refusal to delete a project that holds a repository.
func projectNotEmpty(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden && apiErr.Message == "Non-empty project deletion forbidden"
}

// projectConversion converts DrFaust92's bitbucket_project: owner becomes workspace, and avatar stays
// null, as DrFaust92's link block holds the address Bitbucket answers, never a picture that was sent.
func projectConversion() drfaust92Conversion[projectModel] {
	return drfaust92Conversion[projectModel]{
		typeName:     projectType,
		identifiedBy: []string{"workspace", "key"},
		convert: func(ctx context.Context, old drfaust92State) (projectModel, diag.Diagnostics) {
			return projectModel{
				Workspace: old.WorkspaceAt("owner"),
				Key:       old.StringAt("key"),
				Name:      old.StringAt("name"),
				// Bitbucket answers a description never set as null, which means the same as "".
				Description:             types.StringValue(old.StringAt("description").ValueString()),
				IsPrivate:               old.BoolAt("is_private"),
				Avatar:                  types.StringNull(),
				UUID:                    old.StringAt("uuid"),
				HasPubliclyVisibleRepos: old.BoolAt("has_publicly_visible_repos"),
				resourceSettings:        noSettings(ctx),
			}, nil
		},
	}
}
