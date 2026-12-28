package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// branchRestrictionType is the resource's type, the same as DrFaust92's.
const branchRestrictionType = "bitbucket_branch_restriction"

// The kinds of branch restriction whose value counts something, and its bounds.
const (
	countedKindMinimum = 1
	countedKindMaximum = 1000
	commitsBehindKind  = "require_commits_behind"
	commitsBehindLimit = 250
)

// restrictionKinds are the kinds of branch restriction Bitbucket takes.
//
//nolint:gochecknoglobals // a fixed table of Bitbucket's
var restrictionKinds = []string{
	"allow_auto_merge_when_builds_pass",
	"delete",
	"enforce_merge_checks",
	"force",
	"push",
	"require_all_comments_resolved",
	"require_all_dependencies_merged",
	"require_approvals_to_merge",
	commitsBehindKind,
	"require_default_reviewer_approvals_to_merge",
	"require_no_changes_requested",
	"require_passing_builds_to_merge",
	"require_review_group_approvals_to_merge",
	"require_tasks_to_be_completed",
	"reset_pullrequest_approvals_on_change",
	"reset_pullrequest_changes_requested_on_change",
	"restrict_merges",
	"smart_reset_pullrequest_approvals",
}

// countedKinds are the kinds whose value is a count from countedKindMinimum to countedKindMaximum.
//
//nolint:gochecknoglobals // a fixed table of Bitbucket's
var countedKinds = []string{"require_approvals_to_merge", "require_default_reviewer_approvals_to_merge", "require_passing_builds_to_merge"}

// exceptingKinds are the kinds that take users and groups to except.
//
//nolint:gochecknoglobals // a fixed table of Bitbucket's
var exceptingKinds = []string{"push", "restrict_merges"}

// restrictionBranchTypes are the branch types a restriction can match.
//
//nolint:gochecknoglobals // a fixed table of Bitbucket's
var restrictionBranchTypes = []string{"development", "production", models.BranchTypeBugfix, models.BranchTypeFeature, models.BranchTypeHotfix, models.BranchTypeRelease}

// duplicateRestriction finds the id in Bitbucket's 409 for an existing restriction: "... (id=42001001)".
var duplicateRestriction = regexp.MustCompile(`\(id=([0-9]+)\)`)

// branchRestrictionModel is bitbucket_branch_restriction's arguments and attributes.
type branchRestrictionModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the restriction is in.
	Repository types.String `tfsdk:"repository"`
	// Kind is what the restriction restricts.
	Kind types.String `tfsdk:"kind"`
	// BranchMatchKind is glob or branching_model.
	BranchMatchKind types.String `tfsdk:"branch_match_kind"`
	// Pattern is the glob the branches match, with glob.
	Pattern types.String `tfsdk:"pattern"`
	// BranchType is the branch type the branches are of, with branching_model.
	BranchType types.String `tfsdk:"branch_type"`
	// Value is the number a counting kind takes.
	Value types.Int64 `tfsdk:"value"`
	// Users are the UUIDs of the accounts a push or restrict_merges restriction excepts.
	Users types.Set `tfsdk:"users"`
	// Groups are the slugs of the groups a push or restrict_merges restriction excepts.
	Groups types.Set `tfsdk:"groups"`
	// PipelinesSourceBranches are the branches whose pipelines a push restriction lets push.
	PipelinesSourceBranches types.Set `tfsdk:"pipelines_source_branches"`
	// ID is Bitbucket's number for the restriction.
	ID types.Int64 `tfsdk:"id"`
	// resourceSettings are the model's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithValidateConfig
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*branchRestrictionResource)(nil)

// branchRestrictionResource is bitbucket_branch_restriction.
type branchRestrictionResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newBranchRestrictionResource is bitbucket_branch_restriction.
func newBranchRestrictionResource() resource.Resource {
	return &branchRestrictionResource{}
}

// branchRestrictionImportID is the restriction's import id, DrFaust92's form too.
func branchRestrictionImportID() importID {
	return importID{
		resourceType: branchRestrictionType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			{attribute: "id", number: true},
		},
	}
}

func (r *branchRestrictionResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = branchRestrictionType
}

func (r *branchRestrictionResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := restrictionRuleAttributes()
	maps.Copy(attributes, restrictionMatchAttributes())
	attributes["workspace"] = workspaceAttribute()
	attributes["repository"] = repositoryAttribute()
	attributes["id"] = schema.Int64Attribute{
		MarkdownDescription: "Bitbucket's number for the restriction, which its import id ends in.",
		Computed:            true,
		PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "A branch restriction: a rule on the branches a pattern or a branch type matches, such as who may " +
			"push to them or how many approvals a pull request into them needs. Every write sends the whole restriction, so " +
			"`users`, `groups` and `pipelines_source_branches` left out are emptied. A `push` restriction binds commits made " +
			"through the API too, a `bitbucket_commit_file`'s included, unless it excepts the credential's account. An API " +
			"token needs the scope `admin:repository:bitbucket`, to read a restriction too.",
		Version:    schemaVersion,
		Attributes: withSettings(ctx, attributes),
	}
}

// restrictionMatchAttributes are the attributes that say which branches a restriction matches.
func restrictionMatchAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"branch_match_kind": schema.StringAttribute{
			MarkdownDescription: "How the restriction matches branches: `glob`, by `pattern`, the default, or " +
				"`branching_model`, by `branch_type`.",
			Optional:   true,
			Computed:   true,
			Default:    stringdefault.StaticString(models.BranchMatchKindGlob),
			Validators: []validator.String{stringvalidator.OneOf(models.BranchMatchKindGlob, models.BranchMatchKindBranchingModel)},
		},
		"pattern": schema.StringAttribute{
			MarkdownDescription: "The glob the branches' names match, such as `release/*`, with `glob`. Case matters.",
			Optional:            true,
		},
		"branch_type": schema.StringAttribute{
			MarkdownDescription: fmt.Sprintf("With `branching_model`, the branches of the repository's branching model the "+
				"restriction matches: %s; `development` and `production` are the model's development and production branches, "+
				"the others its branch types. A restriction on a type the model has switched off applies to no branch.",
				codeList(restrictionBranchTypes)),
			Optional:   true,
			Validators: []validator.String{stringvalidator.OneOf(restrictionBranchTypes...)},
		},
	}
}

// restrictionRuleAttributes are the attributes for what a restriction restricts and whom it excepts.
func restrictionRuleAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"kind": schema.StringAttribute{
			MarkdownDescription: fmt.Sprintf("What the restriction restricts: %s. Changing it replaces the restriction, as "+
				"Bitbucket refuses to change a kind; add `lifecycle { create_before_destroy = true }` to keep the branches "+
				"protected during the replace. On the Free plan "+
				"Bitbucket refuses `enforce_merge_checks`, `reset_pullrequest_approvals_on_change` and "+
				"`smart_reset_pullrequest_approvals`.", codeList(restrictionKinds)),
			Required:      true,
			Validators:    []validator.String{stringvalidator.OneOf(restrictionKinds...)},
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"value": schema.Int64Attribute{
			MarkdownDescription: fmt.Sprintf("The count the kind takes: from %d to %d approvals or passing builds for %s, "+
				"from 0 to %d commits for `%s`; no other kind takes one.",
				countedKindMinimum, countedKindMaximum, codeList(countedKinds), commitsBehindLimit, commitsBehindKind),
			Optional: true,
		},
		"users": schema.SetAttribute{
			MarkdownDescription: fmt.Sprintf("The UUIDs, in braces and lowercase, of the accounts a %s restriction excepts. "+
				"Bitbucket ignores an account ID, so a restriction would except nobody, and refuses an OAuth consumer's "+
				"account with `bots do not have access`. A configuration written for DrFaust92/bitbucket must name its "+
				"accounts by UUID too.", codeList(exceptingKinds)),
			Optional:    true,
			ElementType: types.StringType,
			Validators:  []validator.Set{setvalidator.ValueStringsAre(accountUUID())},
		},
		"groups": schema.SetAttribute{
			MarkdownDescription: fmt.Sprintf("The slugs of the groups a %s restriction excepts; in a workspace administered "+
				"at admin.atlassian.com, a group's slug is its UUID without braces. Bitbucket refuses a group that may not "+
				"write to the repository: give it write or admin first with `bitbucket_repository_group_permission` or "+
				"`bitbucket_project_group_permission`, and take the slug from that resource, so Terraform grants the "+
				"permission first. Deleting the group's permission on the repository takes the group out of the "+
				"restriction, which the next plan shows as a change.", codeList(exceptingKinds)),
			Optional:    true,
			ElementType: types.StringType,
		},
		"pipelines_source_branches": schema.SetAttribute{
			MarkdownDescription: "The source branch names a `push` restriction takes, which Atlassian's API reference " +
				"describes as allowed to push back to the restricted branch with pipelines. Bitbucket refuses a name git " +
				"refuses, a pattern such as `release/*` included.",
			Optional:    true,
			ElementType: types.StringType,
			Validators:  []validator.Set{setvalidator.ValueStringsAre(branchName{source: true})},
		},
	}
}

func (r *branchRestrictionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out.
func (r *branchRestrictionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
}

// ValidateConfig refuses at plan time what Bitbucket refuses at apply.
func (r *branchRestrictionResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config branchRestrictionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, problem := range config.problems() {
		resp.Diagnostics.AddAttributeError(path.Root(problem.attribute), "Invalid branch restriction", problem.text)
	}
}

func (r *branchRestrictionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan branchRestrictionModel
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

	workspace, repository := plan.Workspace.ValueString(), plan.Repository.ValueString()
	what := fmt.Sprintf("branch restriction %s", plan.describe())
	request := plan.request()

	// The create goes out again while it answers 404, as a repository can straight after its create.
	created, err := callAgain(ctx, settings, what, func() (*models.BranchRestriction, error) {
		created, err := r.data.client.BranchRestrictions.Create(ctx, workspace, repository, request)
		return created, withoutUnknownUser(err)
	})
	if id, found := existingRestriction(err); found {
		resp.Diagnostics.Append(branchRestrictionImportID().alreadyThere(what, workspace, repository, id))
		return
	}
	if err != nil {
		resp.Diagnostics.Append(repositoryCallError(fmt.Sprintf("Cannot create the %s", what), workspace, repository, err, settings, r.data.credential))
		return
	}

	plan.ID = types.Int64Value(int64(created.ID))
	resp.Diagnostics.Append(r.readBack(ctx, plan, created)...)
	resp.Diagnostics.Append(r.switchedOffWarning(ctx, plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *branchRestrictionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state branchRestrictionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository, id := state.Workspace.ValueString(), state.Repository.ValueString(), int(state.ID.ValueInt64())
	restriction, err := r.data.client.BranchRestrictions.Get(ctx, workspace, repository, id)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "branch restriction", map[string]any{"workspace": workspace, "repository": repository, "id": id, "error": err.Error()})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read %s", state.name()), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(state.answered(ctx, restriction)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *branchRestrictionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan branchRestrictionModel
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

	ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository, id := plan.Workspace.ValueString(), plan.Repository.ValueString(), int(plan.ID.ValueInt64())
	updated, err := r.data.client.BranchRestrictions.Update(ctx, workspace, repository, id, plan.request())
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update %s", plan.name()), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(r.readBack(ctx, plan, updated)...)
	resp.Diagnostics.Append(r.switchedOffWarning(ctx, plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *branchRestrictionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state branchRestrictionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.BranchRestrictions.Delete(ctx, state.Workspace.ValueString(), state.Repository.ValueString(), int(state.ID.ValueInt64()))
	})...)
}

func (r *branchRestrictionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	branchRestrictionImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_branch_restriction through a moved block.
func (r *branchRestrictionResource) MoveState(context.Context) []resource.StateMover {
	return branchRestrictionConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_branch_restriction after a provider switch.
func (r *branchRestrictionResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return branchRestrictionConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *branchRestrictionResource) importForm() importID {
	return branchRestrictionImportID()
}

// readBack reads the restriction back after a write until it holds what was sent.
func (r *branchRestrictionResource) readBack(ctx context.Context, plan branchRestrictionModel, written *models.BranchRestriction) diag.Diagnostics {
	workspace, repository, id := plan.Workspace.ValueString(), plan.Repository.ValueString(), int(plan.ID.ValueInt64())
	sent := plan.request()

	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		written,
		func(ctx context.Context) (*models.BranchRestriction, error) {
			return r.data.client.BranchRestrictions.Get(ctx, workspace, repository, id)
		},
		func(restriction *models.BranchRestriction) checks {
			var c checks
			c.addString("branch_match_kind", types.StringValue(sent.BranchMatchKind), restriction.BranchMatchKind)
			c.addString("pattern", types.StringValue(sent.Pattern), restriction.Pattern)
			c.addString("branch_type", types.StringValue(sent.BranchType), restriction.BranchType)
			c.addString("users", types.StringValue(strings.Join(sorted(setStrings(plan.Users)), ", ")), strings.Join(answeredUsers(restriction), ", "))
			c.addString("groups", types.StringValue(strings.Join(sorted(setStrings(plan.Groups)), ", ")), strings.Join(answeredGroups(restriction), ", "))
			c.addString("pipelines_source_branches", types.StringValue(strings.Join(sorted(sent.PipelinesSourceBranches), ", ")),
				strings.Join(sorted(restriction.PipelinesSourceBranches), ", "))

			return c
		},
	)

	return diags
}

// switchedOffWarning warns of a restriction on a branch type the repository's branching model has
// switched off, which Bitbucket accepts and applies to no branch. A failed read of the model warns
// nothing: the restriction is made either way.
func (r *branchRestrictionResource) switchedOffWarning(ctx context.Context, plan branchRestrictionModel) diag.Diagnostics {
	branchType := plan.BranchType.ValueString()
	if plan.BranchMatchKind.ValueString() != models.BranchMatchKindBranchingModel || branchType == "development" {
		return nil
	}

	model, err := r.data.client.BranchingModel.GetSettings(ctx, plan.Workspace.ValueString(), plan.Repository.ValueString())
	if err != nil {
		tflog.Debug(ctx, "the branching model did not answer", map[string]any{"error": err.Error()})
		return nil
	}

	on := valueOr(model.Production.Enabled, false)
	if branchType != "production" {
		all := withDefaultBranchTypes(model.BranchTypes)
		i := slices.IndexFunc(all, func(t models.BranchType) bool { return t.Kind == branchType })
		on = i < 0 || all[i].Enabled
	}
	if on {
		return nil
	}

	var diags diag.Diagnostics
	diags.AddAttributeWarning(path.Root("branch_type"), "Branch type switched off", fmt.Sprintf(
		"The branching model of repository %s has %s switched off, so the restriction applies to no branch until the "+
			"model switches it on.", plan.Repository.ValueString(), branchType,
	))

	return diags
}

// describe names the restriction by its kind and what it matches: "push on main".
// name names the restriction in messages: "branch restriction 42 (push on main)", or by its number
// alone while its kind is unknown, as in the read after an import.
func (m branchRestrictionModel) name() string {
	if m.Kind.IsNull() {
		return fmt.Sprintf("branch restriction %d", m.ID.ValueInt64())
	}

	return fmt.Sprintf("branch restriction %d (%s)", m.ID.ValueInt64(), m.describe())
}

func (m branchRestrictionModel) describe() string {
	if m.BranchMatchKind.ValueString() == models.BranchMatchKindBranchingModel {
		return fmt.Sprintf("%s on the %s branches", m.Kind.ValueString(), m.BranchType.ValueString())
	}

	return fmt.Sprintf("%s on %s", m.Kind.ValueString(), m.Pattern.ValueString())
}

// request is the whole restriction as a write sends it.
func (m branchRestrictionModel) request() models.BranchRestrictionRequest {
	request := models.BranchRestrictionRequest{
		BranchMatchKind: m.BranchMatchKind.ValueString(),
		BranchType:      m.BranchType.ValueString(),
		Kind:            m.Kind.ValueString(),
		Pattern:         m.Pattern.ValueString(),
	}
	if !m.Value.IsNull() {
		request.Value = new(int(m.Value.ValueInt64()))
	}
	for _, user := range setStrings(m.Users) {
		request.Users = append(request.Users, models.AccountUUID{UUID: user})
	}
	for _, group := range setStrings(m.Groups) {
		request.Groups = append(request.Groups, models.GroupSlug{Slug: group})
	}
	request.PipelinesSourceBranches = setStrings(m.PipelinesSourceBranches)

	return request
}

// answered sets the attributes from Bitbucket's answer, keeping users, groups and
// pipelines_source_branches null while the configuration leaves them out and Bitbucket answers none.
func (m *branchRestrictionModel) answered(ctx context.Context, restriction *models.BranchRestriction) diag.Diagnostics {
	m.ID = types.Int64Value(int64(restriction.ID))
	m.Kind = types.StringValue(restriction.Kind)
	m.BranchMatchKind = types.StringValue(restriction.BranchMatchKind)
	m.Pattern = nullIfEmpty(restriction.Pattern)
	m.BranchType = nullIfEmpty(restriction.BranchType)
	m.Value = types.Int64Null()
	if restriction.Value != nil {
		m.Value = types.Int64Value(int64(*restriction.Value))
	}

	var diags, setDiags diag.Diagnostics
	m.Users, setDiags = answeredSet(ctx, m.Users, answeredUsers(restriction))
	diags.Append(setDiags...)
	m.Groups, setDiags = answeredSet(ctx, m.Groups, answeredGroups(restriction))
	diags.Append(setDiags...)
	m.PipelinesSourceBranches, setDiags = answeredSet(ctx, m.PipelinesSourceBranches, restriction.PipelinesSourceBranches)
	diags.Append(setDiags...)

	return diags
}

// restrictionProblem is an argument Bitbucket would refuse.
type restrictionProblem struct {
	// attribute is the argument.
	attribute string
	// text says what Bitbucket would refuse.
	text string
}

// problems returns what Bitbucket would refuse of the restriction, for the arguments Terraform knows.
func (m branchRestrictionModel) problems() []restrictionProblem {
	if m.Kind.IsUnknown() || m.BranchMatchKind.IsUnknown() {
		return nil
	}

	kind := m.Kind.ValueString()
	problems := m.matchProblems()
	if problem := m.valueProblem(); problem != "" {
		problems = append(problems, restrictionProblem{attribute: "value", text: problem})
	}
	if !slices.Contains(exceptingKinds, kind) && hasElements(m.Users) {
		problems = append(problems, exceptingProblem("users", kind))
	}
	if !slices.Contains(exceptingKinds, kind) && hasElements(m.Groups) {
		problems = append(problems, exceptingProblem("groups", kind))
	}
	if kind != "push" && hasElements(m.PipelinesSourceBranches) {
		problems = append(problems, restrictionProblem{attribute: "pipelines_source_branches", text: fmt.Sprintf(
			"Bitbucket takes pipelines_source_branches only on push, not on %s.", kind)})
	}

	return problems
}

// exceptingProblem is the refusal of attribute, users or groups, on a kind that excepts nobody.
func exceptingProblem(attribute, kind string) restrictionProblem {
	return restrictionProblem{
		attribute: attribute,
		text:      fmt.Sprintf("Bitbucket takes %s only on %s, not on %s.", attribute, strings.Join(exceptingKinds, " and "), kind),
	}
}

// matchProblems returns what Bitbucket would refuse of how the restriction matches branches.
func (m branchRestrictionModel) matchProblems() []restrictionProblem {
	pattern, branchType := m.Pattern, m.BranchType
	if m.BranchMatchKind.ValueString() == models.BranchMatchKindBranchingModel {
		var problems []restrictionProblem
		if branchType.IsNull() {
			problems = append(problems, restrictionProblem{attribute: "branch_type", text: "branch_match_kind branching_model needs branch_type."})
		}
		if !pattern.IsNull() && !pattern.IsUnknown() {
			problems = append(problems, restrictionProblem{attribute: "pattern", text: "branch_match_kind branching_model matches by branch_type: leave pattern out."})
		}

		return problems
	}

	var problems []restrictionProblem
	switch {
	case pattern.IsNull():
		problems = append(problems, restrictionProblem{attribute: "pattern", text: "branch_match_kind glob, the default, needs pattern."})
	case !pattern.IsUnknown() && strings.TrimSpace(pattern.ValueString()) != pattern.ValueString():
		problems = append(problems, restrictionProblem{attribute: "pattern", text: fmt.Sprintf(
			"The pattern %q has spaces around it, which Bitbucket removes.", pattern.ValueString())})
	case !pattern.IsUnknown() && pattern.ValueString() == "":
		problems = append(problems, restrictionProblem{attribute: "pattern", text: "The pattern is empty, which Bitbucket refuses."})
	}
	if !branchType.IsNull() && !branchType.IsUnknown() {
		problems = append(problems, restrictionProblem{attribute: "branch_type", text: "Bitbucket takes branch_type only with branch_match_kind branching_model."})
	}

	return problems
}

// valueProblem says what Bitbucket would refuse of the value for the kind, or nothing.
func (m branchRestrictionModel) valueProblem() string {
	if m.Value.IsUnknown() {
		return ""
	}

	kind, value := m.Kind.ValueString(), m.Value
	if !takesValue(kind) {
		if !value.IsNull() {
			return fmt.Sprintf("%s takes no value.", kind)
		}

		return ""
	}

	minimum, maximum := countedKindMinimum, countedKindMaximum
	if kind == commitsBehindKind {
		minimum, maximum = 0, commitsBehindLimit
	}

	switch {
	case value.IsNull():
		return fmt.Sprintf("%s takes a value, from %d to %d.", kind, minimum, maximum)
	case value.ValueInt64() < int64(minimum) || value.ValueInt64() > int64(maximum):
		return fmt.Sprintf("%s takes a value from %d to %d, not %d.", kind, minimum, maximum, value.ValueInt64())
	}

	return ""
}

// takesValue reports whether a restriction of kind takes a value: approvals, builds or commits.
func takesValue(kind string) bool {
	return kind == commitsBehindKind || slices.Contains(countedKinds, kind)
}

// existingRestriction returns the id Bitbucket's 409 names for a restriction that exists.
func existingRestriction(err error) (string, bool) {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		return "", false
	}

	found := duplicateRestriction.FindStringSubmatch(apiErr.Message)
	if found == nil {
		return "", false
	}

	return found[1], true
}

// unknownUser is the 404 for a user Bitbucket does not know, kept apart from client.ErrNotFound so
// callAgain does not call again.
type unknownUser struct {
	// err is Bitbucket's answer.
	err error
}

func (e unknownUser) Error() string {
	return e.err.Error()
}

// withoutUnknownUser returns err, as unknownUser when it is the 404 for a user Bitbucket does not know.
func withoutUnknownUser(err error) error {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound && strings.HasPrefix(apiErr.Message, "user not found") {
		return unknownUser{err: err}
	}

	return err
}

// answeredUsers returns the UUIDs of the users a restriction excepts, sorted.
func answeredUsers(restriction *models.BranchRestriction) []string {
	users := make([]string, 0, len(restriction.Users))
	for _, user := range restriction.Users {
		users = append(users, user.UUID)
	}

	return sorted(users)
}

// answeredGroups returns the slugs of the groups a restriction excepts, sorted.
func answeredGroups(restriction *models.BranchRestriction) []string {
	groups := make([]string, 0, len(restriction.Groups))
	for _, group := range restriction.Groups {
		groups = append(groups, group.Slug)
	}

	return sorted(groups)
}

// sorted returns a sorted copy of values.
func sorted(values []string) []string {
	return slices.Sorted(slices.Values(values))
}

// setStrings returns the strings of a set, nil for a null or unknown one.
func setStrings(set types.Set) []string {
	var values []string
	for _, element := range set.Elements() {
		if value, ok := element.(types.String); ok {
			values = append(values, value.ValueString())
		}
	}

	return values
}

// hasElements reports whether a known set has elements.
func hasElements(set types.Set) bool {
	return !set.IsNull() && !set.IsUnknown() && len(set.Elements()) > 0
}

// answeredSet returns the answered strings as a set, null while held is null and the answer is empty.
func answeredSet(ctx context.Context, held types.Set, answered []string) (types.Set, diag.Diagnostics) {
	if held.IsNull() && len(answered) == 0 {
		return types.SetNull(types.StringType), nil
	}

	return types.SetValueFrom(ctx, types.StringType, nonNil(answered))
}

// nullIfEmpty returns value, null when it is empty.
func nullIfEmpty(value string) types.String {
	if value == "" {
		return types.StringNull()
	}

	return types.StringValue(value)
}

// branchRestrictionConversion converts DrFaust92's bitbucket_branch_restriction: owner becomes
// workspace, the id a number, and each groups block its slug, as Bitbucket ignores a group's owner.
func branchRestrictionConversion() drfaust92Conversion[branchRestrictionModel] {
	return drfaust92Conversion[branchRestrictionModel]{
		typeName:     branchRestrictionType,
		identifiedBy: []string{"workspace", "repository", "id"},
		convert: func(ctx context.Context, old drfaust92State) (branchRestrictionModel, diag.Diagnostics) {
			users, diags := old.StringSetAt("users")
			groups, groupDiags := old.BlockStringSetAt("groups", "slug")
			diags.Append(groupDiags...)

			// DrFaust92 writes 0 for a kind that takes no value.
			value := old.Int64At("value")
			if !takesValue(old.StringAt("kind").ValueString()) {
				value = types.Int64Null()
			}

			return branchRestrictionModel{
				Workspace:               old.WorkspaceAt("owner"),
				Repository:              old.StringAt("repository"),
				Kind:                    old.StringAt("kind"),
				BranchMatchKind:         old.StringAt("branch_match_kind"),
				Pattern:                 old.StringAt("pattern"),
				BranchType:              old.StringAt("branch_type"),
				Value:                   value,
				Users:                   users,
				Groups:                  groups,
				PipelinesSourceBranches: types.SetNull(types.StringType),
				ID:                      old.NumberAt("id"),
				resourceSettings:        noSettings(ctx),
			}, diags
		},
	}
}
