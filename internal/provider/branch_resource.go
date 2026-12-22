package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// branchType is the resource's type, which DrFaust92 lacks.
const branchType = "bitbucket_branch"

// The longest branch name Bitbucket makes, in characters, and its longest part and last part, in bytes:
// it answers 500 for a longer one.
const (
	branchNameLimit     = 244
	branchPartLimit     = 255
	branchLastPartLimit = 250
)

// lackingCounted is the most lacking commits a refused delete counts; past it, it says "more than".
const lackingCounted = 100

// branchModel is bitbucket_branch's arguments and attributes.
type branchModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the branch is in.
	Repository types.String `tfsdk:"repository"`
	// Name is the branch's name.
	Name types.String `tfsdk:"name"`
	// Target is what the create made the branch at: a branch's name, a ref or a commit's hash.
	Target types.String `tfsdk:"target"`
	// Head is the hash of the branch's head commit.
	Head types.String `tfsdk:"head"`
	// DefaultMergeStrategy is the merge strategy a pull request from the branch takes by default.
	DefaultMergeStrategy types.String `tfsdk:"default_merge_strategy"`
	// MergeStrategies are the merge strategies a pull request from the branch can take.
	MergeStrategies types.List `tfsdk:"merge_strategies"`
	// SyncStrategies are the ways the branch can be brought up to date with its pull request's target.
	SyncStrategies types.List `tfsdk:"sync_strategies"`
	// resourceSettings are the branch's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
} = (*branchResource)(nil)

// branchResource is bitbucket_branch.
type branchResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newBranchResource is bitbucket_branch.
func newBranchResource() resource.Resource {
	return &branchResource{}
}

// branchImportID is the branch's import id: its workspace, its repository and its name, slashes and all.
func branchImportID() importID {
	return importID{
		resourceType: branchType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			{attribute: "name", rest: true},
		},
	}
}

func (r *branchResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = branchType
}

func (r *branchResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A branch of a repository, made at `target`. A repository without a commit has no branch to make " +
			"one at: commit a file first, with `bitbucket_commit_file`. Removing the resource deletes the branch only when " +
			"the repository's main branch holds every commit of it, and otherwise fails, so no commit is lost; a branch merged " +
			"by squash keeps commits of its own, so it counts as unmerged. Bitbucket also " +
			"refuses to delete the main branch, and a branch a restriction of the kind `delete` protects. An API token needs the " +
			"scopes `read:repository:bitbucket` and `write:repository:bitbucket`.",
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace":  workspaceAttribute(),
			"repository": repositoryAttribute(),
			"name": schema.StringAttribute{
				MarkdownDescription: fmt.Sprintf("The branch's name, at most %d characters, with each part between slashes at "+
					"most %d bytes and the last at most %d, by git's rules for a branch's name: no space, control character "+
					"or `@{` and none of `~ ^ : ? * [ \\`, no two dots in a row, no part that starts with a dot or ends in "+
					"`.lock`, no leading dash, no leading, trailing or doubled slash, no trailing dot, and not `HEAD`. A leading "+
					"`refs/heads/` is part of the name. Changing it makes a new branch.",
					branchNameLimit, branchPartLimit, branchLastPartLimit),
				Required:      true,
				Validators:    []validator.String{branchName{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"target": schema.StringAttribute{
				MarkdownDescription: "What the create makes the branch at: a branch's name, a ref such as `refs/heads/main`, or " +
					"a commit's hash. Left out, the create makes the branch at the main branch. It is used only by the create and " +
					"never compared, as the branch moves on with every commit; a change of it changes nothing in Bitbucket.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"head": schema.StringAttribute{
				MarkdownDescription: "The hash of the branch's head commit.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"default_merge_strategy": schema.StringAttribute{
				MarkdownDescription: "The merge strategy a pull request from the branch takes by default.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"merge_strategies": schema.ListAttribute{
				MarkdownDescription: "The merge strategies Bitbucket lists for pull requests into the branch.",
				ElementType:         types.StringType,
				Computed:            true,
				PlanModifiers:       []planmodifier.List{listplanmodifier.UseStateForUnknown()},
			},
			"sync_strategies": schema.ListAttribute{
				MarkdownDescription: "The sync strategies Bitbucket lists for the branch.",
				ElementType:         types.StringType,
				Computed:            true,
				PlanModifiers:       []planmodifier.List{listplanmodifier.UseStateForUnknown()},
			},
		}),
	}
}

func (r *branchResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out.
func (r *branchResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
}

func (r *branchResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan branchModel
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

	workspace, repository, name := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.Name.ValueString()
	what := fmt.Sprintf("branch %s", name)

	// The calls go out again while they answer 404, as a repository can straight after its create.
	target, err := r.target(ctx, settings, plan)
	if err != nil {
		resp.Diagnostics.Append(repositoryCallError(fmt.Sprintf("Cannot read the main branch of repository %s", repository), workspace, repository, err, settings, r.data.credential))
		return
	}

	created, err := callAgain(ctx, settings, what, func() (*models.Branch, error) {
		return r.data.client.Refs.CreateBranch(ctx, workspace, repository, models.BranchRequest{
			Name:   name,
			Target: models.BranchTarget{Hash: target},
		})
	})
	switch {
	case branchExists(err):
		resp.Diagnostics.Append(branchImportID().alreadyThere(what, workspace, repository, name))
		return
	case err != nil:
		resp.Diagnostics.Append(repositoryCallError(fmt.Sprintf("Cannot create %s", what), workspace, repository, err, settings, r.data.credential))
		return
	}

	read, readDiags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		what,
		created,
		func(ctx context.Context) (*models.Branch, error) {
			return r.data.client.Refs.GetBranch(ctx, workspace, repository, name)
		},
		func(*models.Branch) checks {
			return nil
		},
	)
	resp.Diagnostics.Append(readDiags...)
	resp.Diagnostics.Append(plan.answered(ctx, read)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// target returns what the create makes the branch at: the configured target, or else the repository's
// main branch, read again while the repository answers 404.
func (r *branchResource) target(ctx context.Context, settings verifySettings, plan branchModel) (string, error) {
	if !plan.Target.IsNull() {
		return plan.Target.ValueString(), nil
	}

	held, err := callAgain(ctx, settings, fmt.Sprintf("branch %s", plan.Name.ValueString()), func() (*models.Repository, error) {
		return r.data.client.Repositories.Get(ctx, plan.Workspace.ValueString(), plan.Repository.ValueString())
	})
	if err != nil {
		return "", err
	}

	return held.MainBranch.Name, nil
}

func (r *branchResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state branchModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	branch, err := r.data.client.Refs.GetBranch(ctx, state.Workspace.ValueString(), state.Repository.ValueString(), state.Name.ValueString())
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "branch", map[string]any{
			"workspace":  state.Workspace.ValueString(),
			"repository": state.Repository.ValueString(),
			"branch":     state.Name.ValueString(),
			"error":      err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read branch %s", state.Name.ValueString()), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(state.answered(ctx, branch)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update saves the plan: every argument but target replaces the branch, and only the create uses target.
func (r *branchResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan branchModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Delete deletes the branch once the main branch holds every commit of it, which an empty list of the
// branch's commits that the main branch lacks shows.
func (r *branchResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state branchModel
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

	workspace, repository, name := state.Workspace.ValueString(), state.Repository.ValueString(), state.Name.ValueString()
	summary := fmt.Sprintf("Cannot delete branch %s", name)

	gone, guardDiags := r.mergedIntoMain(ctx, workspace, repository, name, summary)
	resp.Diagnostics.Append(guardDiags...)
	if gone || resp.Diagnostics.HasError() {
		return
	}

	err := r.data.client.Refs.DeleteBranch(ctx, workspace, repository, name)
	var apiErr *client.APIError
	switch {
	case err == nil, errors.Is(err, client.ErrNotFound):
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusInternalServerError:
		resp.Diagnostics.AddError(summary, fmt.Sprintf(
			"Bitbucket answered 500, as it does for a branch that a branch restriction of the kind delete protects: %v.\n"+
				"Remove the restriction, or take the branch out of the state with a `removed` block or `terraform state rm` to "+
				"leave it in the repository.",
			err,
		))
	default:
		resp.Diagnostics.Append(callError(summary, err, r.data.credential))
	}
}

// mergedIntoMain returns an error unless the repository's main branch holds every commit of branch
// name; gone reports a branch or repository Bitbucket no longer has.
func (r *branchResource) mergedIntoMain(ctx context.Context, workspace, repository, name, summary string) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	held, err := r.data.client.Repositories.Get(ctx, workspace, repository)
	if errors.Is(err, client.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		diags.Append(callError(summary, err, r.data.credential))
		return false, diags
	}

	mainBranch := held.MainBranch.Name
	if mainBranch == "" {
		diags.AddError(summary, fmt.Sprintf(
			"Bitbucket answered repository %s without its main branch, so the destroy cannot tell whether the main branch "+
				"holds the branch's commits.", repository,
		))
		return false, diags
	}

	branch, err := r.data.client.Refs.GetBranch(ctx, workspace, repository, name)
	if errors.Is(err, client.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		diags.Append(callError(summary, err, r.data.credential))
		return false, diags
	}
	if branch.Target == nil {
		diags.AddError(summary, fmt.Sprintf("Bitbucket answered branch %s without its head commit.", name))
		return false, diags
	}

	// By the head commit's hash: git takes a tag before a branch of the same name.
	lacking, err := r.data.client.Commits.List(ctx, workspace, repository, branch.Target.Hash, []string{mainBranch}, client.WithLimit(lackingCounted+1))
	if err != nil {
		diags.Append(callError(summary, err, r.data.credential))
		return false, diags
	}
	if len(lacking) > 0 {
		diags.Append(commitsLacking(summary, mainBranch, len(lacking)))
	}

	return false, diags
}

func (r *branchResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	branchImportID().importState(ctx, req, resp)
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *branchResource) importForm() importID {
	return branchImportID()
}

// commitsLacking is the error of a delete the main branch lacks commits for, which counts them up to
// lackingCounted.
func commitsLacking(summary, mainBranch string, lacking int) diag.Diagnostic {
	counted := fmt.Sprint(lacking)
	if lacking > lackingCounted {
		counted = fmt.Sprintf("more than %d", lackingCounted)
	}

	return diag.NewErrorDiagnostic(summary, fmt.Sprintf(
		"The main branch, %s, lacks %s of its commits, which deleting the branch would lose. Merge them into %s, or delete "+
			"the branch outside Terraform, and destroy again; to leave the branch in the repository, take it out of the state "+
			"instead, with a `removed` block or `terraform state rm`.",
		mainBranch, counted, mainBranch,
	))
}

// answered sets the attributes Bitbucket holds from its answer.
func (m *branchModel) answered(ctx context.Context, branch *models.Branch) diag.Diagnostics {
	m.Head = types.StringNull()
	if branch.Target != nil {
		m.Head = types.StringValue(branch.Target.Hash)
	}
	m.DefaultMergeStrategy = types.StringValue(branch.DefaultMergeStrategy)

	var diags diag.Diagnostics
	m.MergeStrategies, diags = types.ListValueFrom(ctx, types.StringType, nonNil(branch.MergeStrategies))
	syncStrategies, syncDiags := types.ListValueFrom(ctx, types.StringType, nonNil(branch.SyncStrategies))
	diags.Append(syncDiags...)
	m.SyncStrategies = syncStrategies

	return diags
}

// nonNil returns values, or an empty list when it is nil, so the state holds an empty list, not null.
func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}

	return values
}

// branchExists reports whether err is Bitbucket's refusal of a branch the repository has.
func branchExists(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && apiErr.Key == "BRANCH_ALREADY_EXISTS"
}

// branchName refuses a name Bitbucket refuses for a branch. With source, it checks a pipelines source
// branch, which Bitbucket checks by git's rules alone.
type branchName struct {
	// source checks a pipelines source branch.
	source bool
}

func (v branchName) Description(context.Context) string {
	if v.source {
		return "a branch's name by git's rules"
	}

	return fmt.Sprintf("a branch's name by git's rules, at most %d characters", branchNameLimit)
}

func (v branchName) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v branchName) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	name := req.ConfigValue.ValueString()
	problemOf := branchNameProblem
	if v.source {
		problemOf = gitNameProblem
	}
	if problem := problemOf(name); problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid branch name", fmt.Sprintf("%s is %q: it %s.", req.Path, name, problem))
	}
}

// branchNameProblem says what git or Bitbucket refuses in a branch's name, or nothing.
func branchNameProblem(name string) string {
	switch {
	case utf8.RuneCountInString(name) > branchNameLimit:
		return fmt.Sprintf("has %d characters, and Bitbucket makes branches of at most %d", utf8.RuneCountInString(name), branchNameLimit)
	case name == "HEAD":
		return "is HEAD, which git keeps for the current commit"
	}

	parts := strings.Split(name, "/")
	for _, part := range parts {
		if len(part) > branchPartLimit {
			return fmt.Sprintf("has a part of %d bytes, and Bitbucket makes branches whose parts have at most %d", len(part), branchPartLimit)
		}
	}
	if last := parts[len(parts)-1]; len(last) > branchLastPartLimit {
		return fmt.Sprintf("ends in a part of %d bytes, and Bitbucket makes branches whose last part has at most %d", len(last), branchLastPartLimit)
	}

	return gitNameProblem(name)
}

// gitNameProblem says what git refuses in a branch's name, or nothing.
func gitNameProblem(name string) string {
	switch {
	case name == "":
		return "is empty"
	case strings.ContainsAny(name, " ~^:?*[\\"):
		return `holds a space or any of ~ ^ : ? * [ \, which git refuses in a branch's name`
	case strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == '\x7f' }):
		return "holds a control character, which git refuses in a branch's name"
	case strings.Contains(name, ".."):
		return "holds two dots in a row, which git refuses in a branch's name"
	case strings.Contains(name, "@{"):
		return "holds @{, which git refuses in a branch's name"
	case strings.HasPrefix(name, "-"):
		return "starts with a dash, which git refuses for a branch's name"
	case strings.HasSuffix(name, "/"):
		return "ends in a slash, which git refuses for a branch's name"
	case strings.HasSuffix(name, "."):
		return "ends in a dot, which git refuses for a branch's name"
	}

	for part := range strings.SplitSeq(name, "/") {
		switch {
		case part == "":
			return "holds two slashes in a row or starts with one, which git refuses in a branch's name"
		case strings.HasPrefix(part, "."):
			return "has a part that starts with a dot, which git refuses in a branch's name"
		case strings.HasSuffix(part, ".lock"):
			return "has a part that ends in .lock, which git refuses in a branch's name"
		}
	}

	return ""
}
