package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// commitFileType is the resource's type, the same as DrFaust92's.
const commitFileType = "bitbucket_commit_file"

// commitAuthor is the author Bitbucket takes: a name, a space, and anything in angle brackets.
var commitAuthor = regexp.MustCompile(`^[^<>]*[^<>\s][^<>]* <[^<>]+>$`)

// commitFileModel is bitbucket_commit_file's arguments and attributes.
type commitFileModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the file is in.
	Repository types.String `tfsdk:"repository"`
	// Branch is the branch the file is committed to.
	Branch types.String `tfsdk:"branch"`
	// Path is the file's path in the repository.
	Path types.String `tfsdk:"path"`
	// Content is the file's content.
	Content types.String `tfsdk:"content"`
	// CommitMessage is the message of the commits the resource makes.
	CommitMessage types.String `tfsdk:"commit_message"`
	// CommitAuthor is the author of the commits the resource makes, as "Name <email>".
	CommitAuthor types.String `tfsdk:"commit_author"`
	// CommitSHA is the hash of the last commit the resource made.
	CommitSHA types.String `tfsdk:"commit_sha"`
	// resourceSettings are the file's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*commitFileResource)(nil)

// commitFileResource is bitbucket_commit_file.
type commitFileResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newCommitFileResource is bitbucket_commit_file.
func newCommitFileResource() resource.Resource {
	return &commitFileResource{}
}

// commitFileImportID is the file's import id. A branch's name can hold slashes, as a path can, so
// the import takes the branch the repository has where the id's form puts only the first part.
func commitFileImportID() importID {
	return importID{
		resourceType: commitFileType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			{attribute: "branch"},
			{attribute: "path", rest: true},
		},
	}
}

func (r *commitFileResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = commitFileType
}

func (r *commitFileResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A file committed to a branch of a repository. The create commits the file, making the branch " +
			"from the main branch's head when the repository lacks it, or the main branch itself with a repository's first " +
			"commit, and fails for a file the branch has already. A new " +
			"`content` is committed again, unless the branch's file holds it already; a change made outside Terraform " +
			"shows in the next plan, as the provider reads the file on the branch. Removing the resource leaves the file " +
			"in the repository: the provider commits nothing then. The files of one branch are committed one at a time, " +
			"as Bitbucket refuses a commit while another to its branch is in progress. An API token needs the scopes " +
			"`read:repository:bitbucket` and `write:repository:bitbucket`.",
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace":  workspaceAttribute(),
			"repository": repositoryAttribute(),
			"branch": schema.StringAttribute{
				MarkdownDescription: "The branch the file is committed to. Changing it commits the file to the new branch, " +
					"and leaves it on the old one. Name a branch that `bitbucket_branch` makes by its `name` attribute, so " +
					"the branch is made first. A branch restriction of the kind `push` refuses the commit unless its " +
					"`users` hold the credential's account; a `depends_on` on the restriction has an apply change it first. " +
					"An OAuth consumer's account cannot be one of them: with a consumer, commit the file before the restriction is made.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"path": schema.StringAttribute{
				MarkdownDescription: "The file's path in the repository, such as `docs/README.md`: no leading or trailing " +
					"slash, no two slashes in a row, and no `.` or `..` part. Changing it commits a new file, and leaves the old one.",
				Required:      true,
				Validators:    []validator.String{filePathRules{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"content": schema.StringAttribute{
				MarkdownDescription: "The file's content, committed byte for byte. The state keeps it in clear text, as it does " +
					"what the branch holds after a change outside Terraform: commit no secret with this resource.",
				Required: true,
			},
			"commit_message": schema.StringAttribute{
				MarkdownDescription: "The message of the commits the resource makes. Left out, Bitbucket writes " +
					"`Edited with Bitbucket`. A change alone commits nothing.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"commit_author": schema.StringAttribute{
				MarkdownDescription: "The author of the commits the resource makes, as `Name <email>`. Left out, the " +
					"commits are the credential's account's. A change alone commits nothing.",
				Optional: true,
				Validators: []validator.String{stringvalidator.RegexMatches(
					commitAuthor,
					`must have the form "Name <email>", which Bitbucket requires`,
				)},
			},
			"commit_sha": schema.StringAttribute{
				MarkdownDescription: "The hash of the last commit the resource made. An import leaves it empty.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		}),
	}
}

// ModifyPlan plans commit_sha as unknown when the content changes, which commits it again.
func (r *commitFileResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)

	// A create or a destroy has no content change to plan.
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state commitFileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.Content.Equal(state.Content) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("commit_sha"), types.StringUnknown())...)
	}
}

func (r *commitFileResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (r *commitFileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan commitFileModel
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

	workspace, repository, branch, filePath := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.Branch.ValueString(), plan.Path.ValueString()
	_, err := r.readFile(ctx, workspace, repository, branch, filePath, "")
	switch {
	case err == nil:
		resp.Diagnostics.Append(commitFileImportID().alreadyThere(plan.name(), workspace, repository, branch, filePath))
		return
	case !errors.Is(err, client.ErrNotFound):
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read %s", plan.name()), err, r.data.credential))
		return
	}

	// The commit goes out again while it answers 404, as a repository can straight after its create.
	sha, err := callAgain(ctx, settings, plan.name(), func() (string, error) {
		return r.commit(ctx, plan)
	})
	if err != nil {
		resp.Diagnostics.Append(repositoryCallError(fmt.Sprintf("Cannot commit %s", plan.name()), workspace, repository, err, settings, r.data.credential))
		return
	}

	plan.CommitSHA = types.StringValue(sha)
	r.readBack(ctx, plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *commitFileResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state commitFileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	file, err := r.readFile(ctx, state.Workspace.ValueString(), state.Repository.ValueString(), state.Branch.ValueString(), state.Path.ValueString(), state.tag())
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "file", map[string]any{
			"workspace":  state.Workspace.ValueString(),
			"repository": state.Repository.ValueString(),
			"branch":     state.Branch.ValueString(),
			"path":       state.Path.ValueString(),
			"error":      err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read %s", state.name()), err, r.data.credential))
		return
	}

	if !file.NotModified {
		state.Content = types.StringValue(string(file.Content))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *commitFileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state commitFileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	plan.CommitSHA = state.CommitSHA
	if !only {
		ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
		defer cancel()
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		committed, ok := r.commitChange(ctx, plan, &resp.Diagnostics)
		if !ok {
			return
		}
		if committed != "" {
			plan.CommitSHA = types.StringValue(committed)
			r.readBack(ctx, plan, &resp.Diagnostics)
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Delete leaves the file in the repository: removing the resource commits nothing.
func (r *commitFileResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state commitFileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Info(ctx, "left the file in the repository, as the resource commits nothing on its removal", map[string]any{
		"repository": state.Repository.ValueString(),
		"branch":     state.Branch.ValueString(),
		"path":       state.Path.ValueString(),
	})
}

// ImportState takes workspace/repository/branch/path. The branch is the first leading part of the rest
// that is a branch of the repository; git refuses a branch a next to a/b, so at most one part can be.
func (r *commitFileResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	form := commitFileImportID()

	values, err := form.parse(req.ID)
	if err != nil {
		resp.Diagnostics.Append(form.invalid(err.Error()))
		return
	}

	workspace, repository, rest := values[0], values[1], values[2]+"/"+values[3]
	branch, filePath, failure := r.splitBranch(ctx, workspace, repository, rest)
	if failure != nil {
		resp.Diagnostics.Append(failure)
		return
	}

	for attribute, value := range map[string]string{"workspace": workspace, "repository": repository, "branch": branch, "path": filePath} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attribute), value)...)
	}
}

// MoveState moves DrFaust92's bitbucket_commit_file through a moved block.
func (r *commitFileResource) MoveState(context.Context) []resource.StateMover {
	return commitFileConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_commit_file after a provider switch.
func (r *commitFileResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return commitFileConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *commitFileResource) importForm() importID {
	return commitFileImportID()
}

// splitBranch splits rest into the branch the repository has and the path that follows it. Its error
// blames the import id only for what Bitbucket does not have.
func (r *commitFileResource) splitBranch(ctx context.Context, workspace, repository, rest string) (string, string, diag.Diagnostic) {
	for i := range len(rest) {
		if rest[i] != '/' {
			continue
		}

		branch, filePath := rest[:i], rest[i+1:]

		_, err := r.data.client.Refs.GetBranch(ctx, workspace, repository, branch)
		switch {
		case err == nil:
			return branch, filePath, nil
		case !errors.Is(err, client.ErrNotFound):
			return "", "", callError(fmt.Sprintf("Cannot read branch %s", branch), err, r.data.credential)
		}
	}

	form := commitFileImportID()
	importID := form.of(workspace, repository, rest)

	_, err := r.data.client.Repositories.Get(ctx, workspace, repository)
	switch {
	case errors.Is(err, client.ErrNotFound):
		return "", "", form.invalid(fmt.Sprintf("%q: workspace %s has no repository %s", importID, workspace, repository))
	case err != nil:
		return "", "", callError(fmt.Sprintf("Cannot read repository %s", repository), err, r.data.credential)
	}

	return "", "", form.invalid(fmt.Sprintf("%q: repository %s has no branch that the start of %s names", importID, repository, rest))
}

// readFile reads the file at filePath on branch by the branch's name, sending ifNoneMatch, or at the
// branch's head commit when the name holds a slash: Bitbucket cuts a revision at its first slash.
func (r *commitFileResource) readFile(ctx context.Context, workspace, repository, branch, filePath, ifNoneMatch string) (*models.File, error) {
	revision := branch
	if strings.Contains(branch, "/") {
		head, err := r.data.client.Refs.GetBranch(ctx, workspace, repository, branch)
		if err != nil {
			return nil, err
		}
		if head.Target == nil {
			return nil, fmt.Errorf("bitbucket answered branch %s without its head commit", branch)
		}

		revision, ifNoneMatch = head.Target.Hash, ""
	}

	return r.data.client.Source.GetFile(ctx, workspace, repository, revision, filePath, ifNoneMatch)
}

// commit commits the planned content once no other commit to the branch is in progress, and returns the
// commit's hash.
func (r *commitFileResource) commit(ctx context.Context, plan commitFileModel) (string, error) {
	unlock, err := r.data.commits.lock(ctx, branchKey{
		workspace:  plan.Workspace.ValueString(),
		repository: plan.Repository.ValueString(),
		branch:     plan.Branch.ValueString(),
	})
	if err != nil {
		return "", err
	}
	defer unlock()

	return r.data.client.Source.CommitFiles(ctx, plan.Workspace.ValueString(), plan.Repository.ValueString(), models.CommitFiles{
		Author:  plan.CommitAuthor.ValueString(),
		Branch:  plan.Branch.ValueString(),
		Files:   map[string]string{plan.Path.ValueString(): plan.Content.ValueString()},
		Message: plan.CommitMessage.ValueString(),
	})
}

// commitChange commits the planned content unless the branch's file holds it already, which Bitbucket
// would commit again as an empty commit. It returns the new commit's hash, empty when it committed
// nothing, and whether the update went well.
func (r *commitFileResource) commitChange(ctx context.Context, plan commitFileModel, diags *diag.Diagnostics) (string, bool) {
	file, err := r.readFile(ctx, plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.Branch.ValueString(), plan.Path.ValueString(), plan.tag())
	switch {
	case err == nil && (file.NotModified || string(file.Content) == plan.Content.ValueString()):
		return "", true
	case err != nil && !errors.Is(err, client.ErrNotFound):
		diags.Append(callError(fmt.Sprintf("Cannot read %s", plan.name()), err, r.data.credential))
		return "", false
	}

	sha, err := r.commit(ctx, plan)
	if err != nil {
		diags.Append(callError(fmt.Sprintf("Cannot commit %s", plan.name()), err, r.data.credential))
		return "", false
	}

	return sha, true
}

// readBack reads the file after a commit until it holds the planned content, and warns when it does not.
func (r *commitFileResource) readBack(ctx context.Context, plan commitFileModel, diags *diag.Diagnostics) {
	workspace, repository, branch, filePath := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.Branch.ValueString(), plan.Path.ValueString()
	_, _, readDiags := verifyWrite(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		func(ctx context.Context) (*models.File, error) {
			return r.readFile(ctx, workspace, repository, branch, filePath, "")
		},
		func(file *models.File) checks {
			var c checks
			c.addContent("content", plan.Content, file.Content)
			return c
		},
	)
	diags.Append(readDiags...)
}

// name names the file in messages: "file docs/README.md on branch main".
func (m commitFileModel) name() string {
	return fmt.Sprintf("file %s on branch %s", m.Path.ValueString(), m.Branch.ValueString())
}

// tag returns the entity tag of the content, which Bitbucket answers 304 to while the file on the branch
// holds it, or nothing when the content is not known.
func (m commitFileModel) tag() string {
	if m.Content.IsNull() || m.Content.IsUnknown() {
		return ""
	}

	return models.FileETag([]byte(m.Content.ValueString()))
}

// filePathRules refuses a path Bitbucket refuses or commits at another path: one ending in a slash, which
// it answers 500 for, or one starting with a slash or holding two in a row, a `.` or a `..` part.
type filePathRules struct{}

func (filePathRules) Description(context.Context) string {
	return "a file's path without a leading or trailing slash, two slashes in a row, or a . or .. part"
}

func (v filePathRules) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (filePathRules) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	value := req.ConfigValue.ValueString()
	var problem string
	switch {
	case value == "":
		problem = "is empty"
	case strings.HasSuffix(value, "/"):
		problem = "ends in a slash, which Bitbucket refuses"
	case strings.HasPrefix(value, "/"):
		problem = "starts with a slash, which Bitbucket drops"
	case strings.Contains(value, "//"):
		problem = "holds two slashes in a row, which Bitbucket makes one"
	default:
		for part := range strings.SplitSeq(value, "/") {
			if part == "." || part == ".." {
				problem = "holds a . or .. part, which a git repository's paths have none of"
			}
		}
	}

	if problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid path", fmt.Sprintf("%s is %q: it %s.", req.Path, value, problem))
	}
}

// commitFileConversion converts DrFaust92's bitbucket_commit_file: repo_slug becomes repository and
// filename path.
func commitFileConversion() drfaust92Conversion[commitFileModel] {
	return drfaust92Conversion[commitFileModel]{
		typeName:     commitFileType,
		identifiedBy: []string{"workspace", "repository", "branch", "path"},
		convert: func(ctx context.Context, old drfaust92State) (commitFileModel, diag.Diagnostics) {
			path := old.StringAt("filename")
			if !path.IsNull() {
				// Bitbucket drops a leading slash, which path refuses.
				path = types.StringValue(strings.TrimPrefix(path.ValueString(), "/"))
			}

			return commitFileModel{
				Workspace:        old.WorkspaceAt("workspace"),
				Repository:       old.StringAt("repo_slug"),
				Branch:           old.StringAt("branch"),
				Path:             path,
				Content:          old.TextAt("content"),
				CommitMessage:    old.StringAt("commit_message"),
				CommitAuthor:     old.StringAt("commit_author"),
				CommitSHA:        old.StringAt("commit_sha"),
				resourceSettings: noSettings(ctx),
			}, nil
		},
	}
}
