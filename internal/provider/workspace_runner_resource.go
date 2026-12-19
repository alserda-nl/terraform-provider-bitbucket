package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// workspaceRunnerType is the resource's type.
const workspaceRunnerType = "bitbucket_workspace_runner"

// A runner's limits, as Bitbucket's refusals state them; Bitbucket counts the name in UTF-16 units.
const (
	runnerNameLength   = 50
	runnerCustomLabels = 10
)

// selfHostedLabel is the label Bitbucket gives every runner.
const selfHostedLabel = "self.hosted"

// runnerImportOnly says why this provider cannot create a runner, for its error and its documentation.
const runnerImportOnly = "This provider only imports runners: Bitbucket gives a runner's OAuth client secret only " +
	"once, in its answer to the runner's create, a runner process needs that secret to register, and this provider " +
	"keeps no secret in state."

// workspaceRunnerModel is bitbucket_workspace_runner's arguments and attributes.
type workspaceRunnerModel struct {
	// Workspace is the workspace the runner is in.
	Workspace types.String `tfsdk:"workspace"`
	// Name is the runner's name, which another runner may share.
	Name types.String `tfsdk:"name"`
	// Labels are the runner's labels, self.hosted and its platform label included.
	Labels types.Set `tfsdk:"labels"`
	// UUID is the runner's UUID, in braces.
	UUID types.String `tfsdk:"uuid"`
	// OAuthClientID is the ID of the OAuth client a runner process registers with.
	OAuthClientID types.String `tfsdk:"oauth_client_id"`
	// resourceSettings are the runner's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithImportState
	resource.ResourceWithModifyPlan
} = (*workspaceRunnerResource)(nil)

// workspaceRunnerResource is bitbucket_workspace_runner.
type workspaceRunnerResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newWorkspaceRunnerResource is bitbucket_workspace_runner.
func newWorkspaceRunnerResource() resource.Resource {
	return &workspaceRunnerResource{}
}

// workspaceRunnerImportID is the runner's import id.
func workspaceRunnerImportID() importID {
	return importID{
		resourceType: workspaceRunnerType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "uuid", uuid: true},
		},
	}
}

// runnerPlatforms are the platform labels, of which Bitbucket gives a runner exactly one.
func runnerPlatforms() []string {
	return []string{"linux", "linux.shell", "linux.arm64", "windows", "macos"}
}

func (r *workspaceRunnerResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = workspaceRunnerType
}

func (r *workspaceRunnerResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := withSettings(ctx, runnerAttributes())
	// The provider creates no runner, so its timeouts leave create out.
	attributes["timeouts"] = timeoutsAttribute(ctx, false)

	resp.Schema = schema.Schema{
		MarkdownDescription: fmt.Sprintf("A workspace's self-hosted runner, which runs pipeline steps on its owner's own "+
			"machine. %s Create the runner in Bitbucket and import it; this provider then changes its name and labels, and "+
			"deletes it with the resource. Two runners may share a name. An API token needs the scopes "+
			"`read:runner:bitbucket` and `write:runner:bitbucket`.", runnerImportOnly),
		Version:    schemaVersion,
		Attributes: attributes,
	}
}

// runnerAttributes are the runner's own attributes, without the settings every resource has.
func runnerAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"workspace": schema.StringAttribute{
			MarkdownDescription: "The workspace's slug, as in bitbucket.org/acme, or its UUID in braces. A change asks " +
				"for a new runner, which this provider cannot create.",
			Required:      true,
			Validators:    []validator.String{lowercaseSlug{}},
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"name": schema.StringAttribute{
			MarkdownDescription: fmt.Sprintf("The runner's name, 1 to %d characters as Bitbucket counts them: in UTF-16 "+
				"code units, so a character beyond U+FFFF, as most emoji are, counts as two.", runnerNameLength),
			Required:   true,
			Validators: []validator.String{runnerName{}},
		},
		"labels": schema.SetAttribute{
			MarkdownDescription: fmt.Sprintf("The runner's whole set of labels: `%s`, one platform label of %s, and at "+
				"most %d custom labels of lowercase letters, digits and dots. Bitbucket adds `%[1]s` to a runner without "+
				"it, and `linux` to one without a platform label, so the set names both.",
				selfHostedLabel, codeList(runnerPlatforms()), runnerCustomLabels),
			ElementType: types.StringType,
			Required:    true,
			Validators:  []validator.Set{runnerLabels{}},
		},
		"uuid": schema.StringAttribute{
			MarkdownDescription: "The runner's UUID in braces, which its import id ends in.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"oauth_client_id": schema.StringAttribute{
			MarkdownDescription: "The ID of the OAuth client a runner process registers with. Its secret is not in the " +
				"state: Bitbucket gives it only once, when the runner is created.",
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
	}
}

func (r *workspaceRunnerResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan refuses a plan that creates a runner, and one whose workspace may differ from the state's,
// which replaces it.
func (r *workspaceRunnerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var planned types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("workspace"), &planned)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.State.Raw.IsNull() {
		resp.Diagnostics.Append(createRefusal(planned))
		return
	}

	var stated types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("workspace"), &stated)...)
	if resp.Diagnostics.HasError() {
		return
	}

	switch {
	case planned.IsUnknown():
		resp.Diagnostics.AddAttributeError(
			path.Root("workspace"),
			"Cannot plan a runner whose workspace is known only after apply",
			fmt.Sprintf(
				"A runner stays in the workspace it was imported from, %s, so its workspace must be known when "+
					"Terraform plans.",
				stated.ValueString(),
			),
		)
	case !planned.Equal(stated):
		resp.Diagnostics.Append(moveRefusal(stated))
	}
}

// Create refuses as ModifyPlan does, for a plan that reached the apply all the same.
func (r *workspaceRunnerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var workspace types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("workspace"), &workspace)...)
	resp.Diagnostics.Append(createRefusal(workspace))
}

func (r *workspaceRunnerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceRunnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, uuid := state.Workspace.ValueString(), state.UUID.ValueString()
	runner, err := r.data.client.Pipelines.GetWorkspaceRunner(ctx, workspace, uuid)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "runner", map[string]any{
			"workspace": workspace,
			"uuid":      uuid,
			"error":     err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read runner %s", uuid), err, r.data.credential))
		return
	}

	labels, diags := types.SetValueFrom(ctx, types.StringType, nonNil(runner.Labels))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	state.Name = types.StringValue(runner.Name)
	state.Labels = labels
	state.UUID = types.StringValue(runner.UUID)
	state.OAuthClientID = types.StringValue(runner.OAuthClient.ID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update sends the name and the whole set of labels, as an update without labels drops the custom ones.
func (r *workspaceRunnerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan workspaceRunnerModel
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

	ctx, cancel, diags := withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := r.data.client.Pipelines.UpdateWorkspaceRunner(ctx, plan.Workspace.ValueString(), plan.UUID.ValueString(), plan.request())
	if err != nil {
		// The state names the runner as Bitbucket still has it, which a rename would not.
		var state workspaceRunnerModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update the %s", state.name()), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(r.readBack(ctx, plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *workspaceRunnerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workspaceRunnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete the %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.Pipelines.DeleteWorkspaceRunner(ctx, state.Workspace.ValueString(), state.UUID.ValueString())
	})...)
}

func (r *workspaceRunnerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceRunnerImportID().importState(ctx, req, resp)
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *workspaceRunnerResource) importForm() importID {
	return workspaceRunnerImportID()
}

// readBack reads the runner back after an update until it holds what was sent, as Bitbucket can answer
// an update with the runner as it was.
func (r *workspaceRunnerResource) readBack(ctx context.Context, plan workspaceRunnerModel) diag.Diagnostics {
	workspace, uuid := plan.Workspace.ValueString(), plan.UUID.ValueString()

	_, _, diags := verifyWrite(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		func(ctx context.Context) (*models.PipelineRunner, error) {
			return r.data.client.Pipelines.GetWorkspaceRunner(ctx, workspace, uuid)
		},
		func(runner *models.PipelineRunner) checks {
			var c checks
			c.addString("name", plan.Name, runner.Name)
			c.addString("labels", types.StringValue(strings.Join(sorted(setStrings(plan.Labels)), ", ")), strings.Join(sorted(runner.Labels), ", "))

			return c
		},
	)

	return diags
}

// request is what an update of the runner sends.
func (m workspaceRunnerModel) request() models.PipelineRunnerRequest {
	return models.PipelineRunnerRequest{
		Name:   m.Name.ValueString(),
		Labels: sorted(setStrings(m.Labels)),
	}
}

// name names the runner in messages: "runner build-1".
func (m workspaceRunnerModel) name() string {
	return fmt.Sprintf("runner %s", m.Name.ValueString())
}

// createRefusal is the error of a plan that creates a runner: why this provider cannot, and how to
// import one made in Bitbucket, in workspace when it is known.
func createRefusal(workspace types.String) diag.Diagnostic {
	objectID := workspaceRunnerImportID().of(cmp.Or(workspace.ValueString(), "<workspace>"), "{<runner UUID>}")

	return diag.NewErrorDiagnostic(
		"Cannot create a runner",
		fmt.Sprintf(
			"%s\n\nCreate the runner in Bitbucket and import it by its workspace and UUID:\n\n"+
				"  terraform import '%s.<name>' %s\n\nor with an import block in the configuration; or, to manage no "+
				"runner here, remove the resource from the configuration.",
			runnerImportOnly,
			workspaceRunnerType,
			shellQuoted(objectID),
		),
	)
}

// moveRefusal is the error of a plan that changes the workspace of a runner in stated, which would take
// a new runner.
func moveRefusal(stated types.String) diag.Diagnostic {
	return diag.NewAttributeErrorDiagnostic(
		path.Root("workspace"),
		"Cannot change a runner's workspace",
		fmt.Sprintf(
			"A runner stays in the workspace it was imported from, %s, written as in its import id. This provider "+
				"only imports runners, so a runner of another workspace is created there in Bitbucket and imported. "+
				"Let go of this one first: take it out of the state with a `removed` block or `terraform state rm`, "+
				"which keeps it in Bitbucket, or remove its resource from the configuration and apply, which deletes it.",
			stated.ValueString(),
		),
	)
}

// runnerName refuses a name Bitbucket refuses: an empty one, or one over 50 UTF-16 code units, which is
// how Bitbucket counts characters.
type runnerName struct{}

func (runnerName) Description(context.Context) string {
	return fmt.Sprintf("1 to %d UTF-16 code units", runnerNameLength)
}

func (v runnerName) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (runnerName) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	length := len(utf16.Encode([]rune(req.ConfigValue.ValueString())))
	switch {
	case length == 0:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid runner name", fmt.Sprintf("%s is empty; Bitbucket refuses an empty name.", req.Path))
	case length > runnerNameLength:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid runner name", fmt.Sprintf(
			"%s is %d characters long as Bitbucket counts, in UTF-16 code units, where most emoji count as two; "+
				"Bitbucket takes at most %d.",
			req.Path,
			length,
			runnerNameLength,
		))
	}
}

// runnerLabels refuses labels Bitbucket would refuse or complete: a set without self.hosted, without
// exactly one platform label, with a custom label of other characters, or with too many.
type runnerLabels struct{}

func (runnerLabels) Description(context.Context) string {
	return fmt.Sprintf("%s, one platform label and at most %d custom labels of lowercase letters, digits and dots", selfHostedLabel, runnerCustomLabels)
}

func (v runnerLabels) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (runnerLabels) ValidateSet(ctx context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	var labels []types.String
	resp.Diagnostics.Append(req.ConfigValue.ElementsAs(ctx, &labels, false)...)
	if resp.Diagnostics.HasError() || slices.ContainsFunc(labels, types.String.IsUnknown) {
		return
	}

	var platforms, custom, refused []string
	selfHosted := false
	for _, label := range labels {
		switch value := label.ValueString(); {
		case value == selfHostedLabel:
			selfHosted = true
		case slices.Contains(runnerPlatforms(), value):
			platforms = append(platforms, value)
		case isCustomLabel(value):
			custom = append(custom, value)
		default:
			refused = append(refused, value)
		}
	}

	for _, problem := range labelProblems(selfHosted, sorted(platforms), len(custom), sorted(refused)) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid runner labels", fmt.Sprintf("%s %s", req.Path, problem))
	}
}

// labelProblems says what is wrong with a runner's labels, each as the rest of a sentence that starts
// with the attribute's path.
func labelProblems(selfHosted bool, platforms []string, custom int, refused []string) []string {
	var problems []string
	if !selfHosted {
		problems = append(problems, fmt.Sprintf(
			"does not hold %s, which Bitbucket adds to every runner, so the set would differ from Bitbucket's after every write.",
			selfHostedLabel,
		))
	}

	switch {
	case len(platforms) == 0:
		problems = append(problems, fmt.Sprintf(
			"holds no platform label, which Bitbucket would add; it needs one of %s.", orList(runnerPlatforms()),
		))
	case len(platforms) > 1:
		problems = append(problems, fmt.Sprintf(
			"holds the platform labels %s; Bitbucket takes one of %s.", strings.Join(platforms, " and "), orList(runnerPlatforms()),
		))
	}

	if len(refused) > 0 {
		problems = append(problems, fmt.Sprintf(
			"holds %s; a custom label has only lowercase letters, digits and dots.", strings.Join(quoted(refused), ", "),
		))
	}

	if custom > runnerCustomLabels {
		problems = append(problems, fmt.Sprintf(
			"holds %d custom labels; Bitbucket takes at most %d besides %s and the platform label.", custom, runnerCustomLabels, selfHostedLabel,
		))
	}

	return problems
}

// isCustomLabel reports whether label has only lowercase letters, digits and dots, and at least one.
func isCustomLabel(label string) bool {
	if label == "" {
		return false
	}

	for _, char := range label {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '.' {
			return false
		}
	}

	return true
}

// quoted returns each of values in Go's double quotes.
func quoted(values []string) []string {
	quotedValues := make([]string, len(values))
	for i, value := range values {
		quotedValues[i] = fmt.Sprintf("%q", value)
	}

	return quotedValues
}
