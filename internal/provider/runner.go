package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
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

// drfaust92RunnerType is DrFaust92's runner type, which holds a workspace's runners and a repository's.
const drfaust92RunnerType = "bitbucket_pipeline_runner"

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

// runnerFields are the attributes every runner resource has; its model embeds them next to those
// naming its workspace or repository.
type runnerFields struct {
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

// runnerModel is a runner resource's model, whose methods its pointer has.
type runnerModel interface {
	// runner returns the runner's own attributes.
	runner() *runnerFields
	// parents returns the values of the path parameters before the runner's UUID, in the API's order.
	parents() []string
}

// runnerKind is what one runner resource has of its own: its type, its parents and its calls.
type runnerKind struct {
	// typeName is the resource's type.
	typeName string
	// description is the resource's description in the documentation.
	description string
	// parentAttributes are the schema's attributes for the parents.
	parentAttributes map[string]schema.Attribute
	// importID is the resource's import id: the parents, then the runner's UUID.
	importID importID
	// read, update and remove are the client's calls for the kind.
	read   func(context.Context, *client.Client, []string, string) (*models.PipelineRunner, error)
	update func(context.Context, *client.Client, []string, string, models.PipelineRunnerRequest) (*models.PipelineRunner, error)
	remove func(context.Context, *client.Client, []string, string) error
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithImportState
	resource.ResourceWithModifyPlan
	resource.ResourceWithMoveState
} = (*runnerResource[workspacePipelineRunnerModel, *workspacePipelineRunnerModel])(nil)

// runnerResource is a runner resource: the model M, whose pointer P implements runnerModel, and its
// kind. It has no UpgradeState, as DrFaust92 has neither type: its runners move by a moved block.
type runnerResource[M any, P interface {
	*M
	runnerModel
}] struct {
	// kind is what the resource has of its own.
	kind runnerKind
	// conversion converts DrFaust92's state of a runner of the kind.
	conversion drfaust92Conversion[M]
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// runnerPlatforms are the platform labels, of which Bitbucket gives a runner exactly one.
func runnerPlatforms() []string {
	return []string{"linux", "linux.shell", "linux.arm64", "windows", "macos"}
}

func (r *runnerResource[M, P]) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.kind.typeName
}

func (r *runnerResource[M, P]) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := runnerAttributes()
	maps.Copy(attributes, r.kind.parentAttributes)
	attributes = withSettings(ctx, attributes)
	// The provider creates no runner, so its timeouts leave create out.
	attributes["timeouts"] = timeoutsAttribute(ctx, false)

	resp.Schema = schema.Schema{
		MarkdownDescription: r.kind.description,
		Version:             schemaVersion,
		Attributes:          attributes,
	}
}

// runnerDescription is the documentation's description of a runner resource: what, such as "A
// workspace's self-hosted runner", and what more there is to say of its kind.
func runnerDescription(what, more string) string {
	return fmt.Sprintf("%s, which runs pipeline steps on its owner's own machine. %s Create the runner in Bitbucket "+
		"and import it; this provider then changes its name and labels, and deletes it with the resource.%s Two "+
		"runners may share a name. An API token needs the scopes `read:runner:bitbucket` and `write:runner:bitbucket`.",
		what, runnerImportOnly, more)
}

// runnerParentAttribute is a runner's workspace or repository, described by what, whose change the
// provider refuses, as it would take a new runner.
func runnerParentAttribute(what string, validators ...validator.String) schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf("%s A change asks for a new runner, which this provider cannot create.", what),
		Required:            true,
		Validators:          validators,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// runnerAttributes are the runner's own attributes, without its parents and the settings every
// resource has.
func runnerAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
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

func (r *runnerResource[M, P]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan refuses a plan that creates a runner, and one whose workspace or repository may differ
// from the state's, which replaces it.
func (r *runnerResource[M, P]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	planned, diags := r.kind.parentValues(ctx, req.Plan.GetAttribute)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.State.Raw.IsNull() {
		resp.Diagnostics.Append(r.kind.createRefusal(planned))
		return
	}

	stated, diags := r.kind.parentValues(ctx, req.State.GetAttribute)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	for i, attribute := range r.kind.parentNames() {
		switch {
		case planned[i].IsUnknown():
			resp.Diagnostics.AddAttributeError(
				path.Root(attribute),
				fmt.Sprintf("Cannot plan a runner whose %s is known only after apply", attribute),
				fmt.Sprintf(
					"A runner stays in the %[1]s it was imported from, %[2]s, so its %[1]s must be known when Terraform plans.",
					attribute,
					stated[i].ValueString(),
				),
			)
		case !planned[i].Equal(stated[i]):
			resp.Diagnostics.Append(moveRefusal(attribute, stated[i]))
		}
	}
}

// Create refuses as ModifyPlan does, for a plan that reached the apply all the same.
func (r *runnerResource[M, P]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	planned, diags := r.kind.parentValues(ctx, req.Plan.GetAttribute)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(r.kind.createRefusal(planned))
}

func (r *runnerResource[M, P]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	fields := model.runner()
	runner, err := r.kind.read(ctx, r.data.client, model.parents(), fields.UUID.ValueString())
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "runner", map[string]any{
			"parents": r.kind.importID.named(model.parents()),
			"uuid":    fields.UUID.ValueString(),
			"error":   err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read runner %s", fields.UUID.ValueString()), err, r.data.credential))
		return
	}

	labels, diags := types.SetValueFrom(ctx, types.StringType, nonNil(runner.Labels))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	fields.Name = types.StringValue(runner.Name)
	fields.Labels = labels
	fields.UUID = types.StringValue(runner.UUID)
	fields.OAuthClientID = types.StringValue(runner.OAuthClient.ID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update sends the name and the whole set of labels, as an update without labels drops the custom ones.
func (r *runnerResource[M, P]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan M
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

	model := P(&plan)
	fields := model.runner()
	ctx, cancel, diags := withTimeout(ctx, "update", fields.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := r.kind.update(ctx, r.data.client, model.parents(), fields.UUID.ValueString(), fields.request())
	if err != nil {
		// The state names the runner as Bitbucket still has it, which a rename would not.
		var state M
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update the %s", P(&state).runner().name()), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(r.readBack(ctx, model)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *runnerResource[M, P]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	fields := model.runner()
	summary := fmt.Sprintf("Cannot delete the %s", fields.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, fields.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.kind.remove(ctx, r.data.client, model.parents(), fields.UUID.ValueString())
	})...)
}

func (r *runnerResource[M, P]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.kind.importID.importState(ctx, req, resp)
}

func (r *runnerResource[M, P]) MoveState(context.Context) []resource.StateMover {
	return r.conversion.movers()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *runnerResource[M, P]) importForm() importID {
	return r.kind.importID
}

// readBack reads the runner back after an update until it holds what was sent, as Bitbucket can answer
// an update with the runner as it was.
func (r *runnerResource[M, P]) readBack(ctx context.Context, model P) diag.Diagnostics {
	fields, parents := model.runner(), model.parents()
	uuid := fields.UUID.ValueString()

	_, _, diags := verifyWrite(
		ctx,
		r.data.verify,
		fields.Verify,
		fields.name(),
		func(ctx context.Context) (*models.PipelineRunner, error) {
			return r.kind.read(ctx, r.data.client, parents, uuid)
		},
		func(runner *models.PipelineRunner) checks {
			var c checks
			c.addString("name", fields.Name, runner.Name)
			c.addString("labels", types.StringValue(strings.Join(sorted(setStrings(fields.Labels)), ", ")), strings.Join(sorted(runner.Labels), ", "))

			return c
		},
	)

	return diags
}

// request is what an update of the runner sends.
func (f runnerFields) request() models.PipelineRunnerRequest {
	return models.PipelineRunnerRequest{
		Name:   f.Name.ValueString(),
		Labels: sorted(setStrings(f.Labels)),
	}
}

// name names the runner in messages: "runner build-1".
func (f runnerFields) name() string {
	return fmt.Sprintf("runner %s", f.Name.ValueString())
}

// parentNames are the attributes of the kind's parents, in the import id's order.
func (k runnerKind) parentNames() []string {
	names := make([]string, 0, len(k.importID.parts)-1)
	for _, part := range k.importID.parts[:len(k.importID.parts)-1] {
		names = append(names, part.attribute)
	}

	return names
}

// attributeGetter is a plan's or a state's GetAttribute.
type attributeGetter func(context.Context, path.Path, any) diag.Diagnostics

// parentValues returns the parents' values that get reads, in the import id's order.
func (k runnerKind) parentValues(ctx context.Context, get attributeGetter) ([]types.String, diag.Diagnostics) {
	var diags diag.Diagnostics
	names := k.parentNames()
	values := make([]types.String, len(names))
	for i, name := range names {
		diags.Append(get(ctx, path.Root(name), &values[i])...)
	}

	return values, diags
}

// createRefusal is the error of a plan that creates a runner: why this provider cannot, and how to
// import one made in Bitbucket, with the parents the plan knows.
func (k runnerKind) createRefusal(parents []types.String) diag.Diagnostic {
	names := k.parentNames()
	values := make([]string, 0, len(names)+1)
	for i, parent := range parents {
		values = append(values, cmp.Or(parent.ValueString(), fmt.Sprintf("<%s>", names[i])))
	}

	objectID := k.importID.of(append(values, "{<runner UUID>}")...)

	return diag.NewErrorDiagnostic(
		"Cannot create a runner",
		fmt.Sprintf(
			"%s\n\nCreate the runner in Bitbucket and import it by its %s and UUID:\n\n"+
				"  terraform import '%s.<name>' %s\n\nor with an import block in the configuration; or, to manage no "+
				"runner here, remove the resource from the configuration.",
			runnerImportOnly,
			strings.Join(names, ", "),
			k.typeName,
			shellQuoted(objectID),
		),
	)
}

// moveRefusal is the error of a plan that changes attribute, a runner's workspace or repository, from
// stated, which would take a new runner.
func moveRefusal(attribute string, stated types.String) diag.Diagnostic {
	return diag.NewAttributeErrorDiagnostic(
		path.Root(attribute),
		fmt.Sprintf("Cannot change a runner's %s", attribute),
		fmt.Sprintf(
			"A runner stays in the %[1]s it was imported from, %[2]s, written as in its import id. This provider "+
				"only imports runners, so a runner of another %[1]s is created there in Bitbucket and imported. "+
				"Let go of this one first: take it out of the state with a `removed` block or `terraform state rm`, "+
				"which keeps it in Bitbucket, or remove its resource from the configuration and apply, which deletes it.",
			attribute,
			stated.ValueString(),
		),
	)
}

// drfaust92Runner reads a runner's own attributes from DrFaust92's entry; the read that follows fills
// in what it leaves null.
func drfaust92Runner(ctx context.Context, old drfaust92State) (runnerFields, diag.Diagnostics) {
	labels, diags := old.StringSetAt("labels")

	return runnerFields{
		Name:             old.StringAt("name"),
		Labels:           labels,
		UUID:             old.StringAt("uuid"),
		OAuthClientID:    old.StringAt("oauth_client_id"),
		resourceSettings: noRunnerSettings(ctx),
	}, diags
}

// noRunnerSettings are noSettings with a runner's timeouts, which leave create out.
func noRunnerSettings(ctx context.Context) resourceSettings {
	settings := noSettings(ctx)
	settings.Timeouts = timeouts.Value{Object: types.ObjectNull(timeoutsAttribute(ctx, false).GetType().(timeouts.Type).AttrTypes)}

	return settings
}

// otherRunnerKind refuses to move DrFaust92's runner old into typeName: it is kind's runner, such as
// "a repository", which moves into other.
func otherRunnerKind(old drfaust92State, typeName, kind, other string) diag.Diagnostics {
	var diags diag.Diagnostics
	diags.AddError(
		fmt.Sprintf("Cannot move %s's runner into %s", kind, typeName),
		fmt.Sprintf("%s is %s's runner, which moves into %s.", old.entry(), kind, other),
	)

	return diags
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
