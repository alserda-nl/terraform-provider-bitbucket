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

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// variableKey is the keys the provider takes: ASCII letters, digits and underscores, not starting with
// a digit.
var variableKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// variableFields are the attributes every variable resource has; its model embeds them next to its
// parents' attributes.
type variableFields struct {
	// Key is the variable's name in a build.
	Key types.String `tfsdk:"key"`
	// Value is the value as the state keeps it; null when value_wo sets it.
	Value types.String `tfsdk:"value"`
	// ValueWO is the value as a write-only argument, in the configuration only.
	ValueWO types.String `tfsdk:"value_wo"`
	// ValueWOVersion sends value_wo again whenever it changes.
	ValueWOVersion types.Int64 `tfsdk:"value_wo_version"`
	// Secured hides the value from Bitbucket's answers and from build logs.
	Secured types.Bool `tfsdk:"secured"`
	// UUID is the variable's UUID, in braces.
	UUID types.String `tfsdk:"uuid"`
	// resourceSettings are the variable's verify and timeouts.
	resourceSettings
}

// variableModel is a variable resource's model, whose methods its pointer has.
type variableModel interface {
	// variable returns the variable's own attributes.
	variable() *variableFields
	// parents returns the values of the path parameters before the variable's UUID, in the API's order.
	parents() []string
}

// variableKind is what one variable resource has of its own: its type, its parents and its calls.
type variableKind struct {
	// typeName is the resource's type, the same as DrFaust92's.
	typeName string
	// what names the kind in messages, such as "workspace variable".
	what string
	// description is the resource's description in the documentation.
	description string
	// parentAttributes are the schema's attributes for the parents.
	parentAttributes map[string]schema.Attribute
	// importID is the resource's import id, its last part the UUID or else the key.
	importID importID
	// waitsForParent says a create is tried again after a 404, as a repository's variables answer 404
	// for a few seconds after the repository's create.
	waitsForParent bool
	// create, read, update, remove and list are the client's calls for the kind.
	create func(context.Context, *client.Client, []string, models.PipelineVariableRequest) (*models.PipelineVariable, error)
	// read is nil for a deployment variable, which has no read call: its parent's list finds it.
	read   func(context.Context, *client.Client, []string, string) (*models.PipelineVariable, error)
	update func(context.Context, *client.Client, []string, string, models.PipelineVariableRequest) (*models.PipelineVariable, error)
	remove func(context.Context, *client.Client, []string, string) error
	list   func(context.Context, *client.Client, []string) ([]models.PipelineVariable, error)
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithConfigValidators
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*variableResource[workspaceVariableModel, *workspaceVariableModel])(nil)

// variableResource is a variable resource: the model M, whose pointer P implements variableModel, and
// its kind.
type variableResource[M any, P interface {
	*M
	variableModel
}] struct {
	// kind is what the resource has of its own.
	kind variableKind
	// conversion converts DrFaust92's state of the resource.
	conversion drfaust92Conversion[M]
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

func (r *variableResource[M, P]) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.kind.typeName
}

func (r *variableResource[M, P]) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := variableAttributes()
	maps.Copy(attributes, r.kind.parentAttributes)

	resp.Schema = schema.Schema{
		MarkdownDescription: r.kind.description,
		Version:             schemaVersion,
		Attributes:          withSettings(ctx, attributes),
	}
}

func (r *variableResource[M, P]) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("value"), path.MatchRoot("value_wo")),
	}
}

func (r *variableResource[M, P]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (r *variableResource[M, P]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	model := P(&plan)
	value := sentValue(ctx, req.Config, model.variable(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	settings, diags := r.data.verify.overriddenBy(ctx, model.variable().Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := withTimeout(ctx, "create", model.variable().Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, ok := r.sendCreate(ctx, model, value, settings, &resp.Diagnostics)
	if !ok {
		return
	}

	model.variable().UUID = types.StringValue(created.UUID)
	r.readBack(ctx, model, value, &resp.Diagnostics)

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *variableResource[M, P]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	fields := model.variable()
	settings, diags := r.data.verify.overriddenBy(ctx, fields.Verify)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	variable, err := r.find(ctx, model, settings)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, r.kind.what, map[string]any{
			"parents": r.parentNames(model),
			"key":     fields.Key.ValueString(),
			"uuid":    fields.UUID.ValueString(),
			"error":   err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read %s", r.name(fields)), err, r.data.credential))
		return
	}

	fields.Key = types.StringValue(variable.Key)
	fields.Secured = types.BoolValue(variable.Secured)
	fields.UUID = types.StringValue(variable.UUID)
	// A secured value is never answered, and a write-only one never goes in the state.
	if !variable.Secured && fields.ValueWOVersion.IsNull() {
		fields.Value = types.StringValue(variable.Value)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *variableResource[M, P]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !only {
		model := P(&plan)
		fields := model.variable()
		value := sentValue(ctx, req.Config, fields, &resp.Diagnostics)
		ctx, cancel, diags := withTimeout(ctx, "update", fields.Timeouts.Update)
		defer cancel()
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		_, err := r.kind.update(ctx, r.data.client, model.parents(), fields.UUID.ValueString(), request(fields, value))
		if err != nil {
			resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update %s", r.name(fields)), err, r.data.credential))
			return
		}

		r.readBack(ctx, model, value, &resp.Diagnostics)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *variableResource[M, P]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	fields := model.variable()
	ctx, cancel, diags := withTimeout(ctx, "delete", fields.Timeouts.Delete)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.kind.remove(ctx, r.data.client, model.parents(), fields.UUID.ValueString())
	if err != nil && !errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot delete %s", r.name(fields)), err, r.data.credential))
	}
}

func (r *variableResource[M, P]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.kind.importID.importState(ctx, req, resp)
}

func (r *variableResource[M, P]) MoveState(context.Context) []resource.StateMover {
	return r.conversion.movers()
}

func (r *variableResource[M, P]) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return r.conversion.upgraders()
}

// sendCreate sends the create and reports whether Bitbucket made the variable. A kind that waits for
// its parent sends it again at settings' interval while it answers 404, as a new repository's
// variables can for a few seconds. A key the parent has already is an error with its import id.
func (r *variableResource[M, P]) sendCreate(ctx context.Context, model P, value string, settings verifySettings, diags *diag.Diagnostics) (*models.PipelineVariable, bool) {
	fields := model.variable()
	send := func() (*models.PipelineVariable, error) {
		return r.kind.create(ctx, r.data.client, model.parents(), request(fields, value))
	}

	var created *models.PipelineVariable
	var err error
	if r.kind.waitsForParent {
		created, err = callAgain(ctx, settings, r.name(fields), send)
	} else {
		created, err = send()
	}

	var apiErr *client.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict:
		diags.Append(r.kind.importID.alreadyThere(r.name(fields), append(model.parents(), fields.Key.ValueString())...))
		return nil, false
	case errors.Is(err, client.ErrNotFound):
		detail := fmt.Sprintf("Bitbucket does not find the %s, which does not exist or does not show yet: %v.", r.parentNames(model), err)
		if r.kind.waitsForParent {
			detail += fmt.Sprintf(" The create went out up to %d times, every %s; `verify` sets how long it waits for a parent "+
				"made moments before.", settings.maxAttempts, settings.interval)
		}
		diags.AddError(fmt.Sprintf("Cannot create %s", r.name(fields)), detail)
		return nil, false
	case err != nil:
		diags.Append(callError(fmt.Sprintf("Cannot create %s", r.name(fields)), err, r.data.credential))
		return nil, false
	}

	return created, true
}

// readBack reads the variable after a write until it answers as written, and warns when it does not:
// the key, secured, and the value while it is not secured, as Bitbucket never answers a secured one.
func (r *variableResource[M, P]) readBack(ctx context.Context, model P, value string, diags *diag.Diagnostics) {
	fields := model.variable()
	valueAttribute := "value"
	if fields.Value.IsNull() {
		valueAttribute = "value_wo"
	}

	_, _, readDiags := verifyWrite(
		ctx,
		r.data.verify,
		fields.Verify,
		r.name(fields),
		func(ctx context.Context) (*models.PipelineVariable, error) {
			return r.readByUUID(ctx, model)
		},
		func(variable *models.PipelineVariable) checks {
			return writtenChecks(fields, valueAttribute, value, variable)
		},
	)
	diags.Append(readDiags...)
}

// writtenChecks are what a read after a write compares: the key, secured, and the value sent while the
// variable is plain, as Bitbucket never answers a secured one, under valueAttribute, value or value_wo.
func writtenChecks(fields *variableFields, valueAttribute, value string, variable *models.PipelineVariable) checks {
	var c checks
	c.addString("key", fields.Key, variable.Key)
	c.addBool("secured", fields.Secured, variable.Secured)
	if !fields.Secured.ValueBool() {
		c.addSensitiveString(valueAttribute, types.StringValue(value), variable.Value)
	}

	return c
}

// find reads the variable by its UUID, or by its key after an import by key, which leaves the UUID
// null: Bitbucket's keys are unique in a parent and case-sensitive. A list can leave out a variable for
// a few seconds, even one it showed, so a variable found by listing is looked for again when it is
// missing: by its UUID a second time, by its key as often as the verify settings allow.
func (r *variableResource[M, P]) find(ctx context.Context, model P, settings verifySettings) (*models.PipelineVariable, error) {
	fields := model.variable()

	switch {
	case fields.UUID.IsNull():
		return callAgain(ctx, settings, r.name(fields), func() (*models.PipelineVariable, error) {
			variables, err := r.kind.list(ctx, r.data.client, model.parents())
			if err != nil {
				return nil, err
			}

			return withKey(variables, fields.Key.ValueString())
		})
	case r.kind.read == nil:
		listTwice := verifySettings{interval: settings.interval, maxAttempts: 2}
		return callAgain(ctx, listTwice, r.name(fields), func() (*models.PipelineVariable, error) {
			return r.readByUUID(ctx, model)
		})
	default:
		return r.readByUUID(ctx, model)
	}
}

// readByUUID reads the variable by its UUID, through the kind's read call, or else in its parent's list.
func (r *variableResource[M, P]) readByUUID(ctx context.Context, model P) (*models.PipelineVariable, error) {
	uuid := model.variable().UUID.ValueString()
	if r.kind.read != nil {
		return r.kind.read(ctx, r.data.client, model.parents(), uuid)
	}

	variables, err := r.kind.list(ctx, r.data.client, model.parents())
	if err != nil {
		return nil, err
	}

	return withUUID(variables, uuid)
}

// callAgain calls call again at settings' interval, as often as they allow, while it answers 404,
// and returns the last call's answer. call keeps its own context, so the client's own retries of a
// 429 or a 5xx stay on; an object every call missed is an error matching client.ErrNotFound.
func callAgain[T any](ctx context.Context, settings verifySettings, what string, call func() (T, error)) (T, error) {
	var answer, none T
	var lastErr error
	calls := 0
	err := client.Verify(
		ctx,
		func(context.Context) (bool, error) {
			calls++
			answer, lastErr = call()
			if errors.Is(lastErr, client.ErrNotFound) {
				return false, lastErr
			}

			return true, nil
		},
		client.WithInterval(settings.interval),
		client.WithMaxAttempts(settings.maxAttempts),
	)

	if calls > 1 {
		tflog.Debug(ctx, "bitbucket calls again after a 404", map[string]any{
			"object": what,
			"calls":  calls,
			"found":  lastErr == nil,
		})
	}
	switch {
	case err != nil && ctx.Err() != nil:
		// The context ended while the calls waited: that says nothing about whether the object exists.
		return none, fmt.Errorf("%w; the last of %d calls answered: %v", context.Cause(ctx), calls, lastErr)
	case err != nil && lastErr == nil:
		return none, err
	}

	return answer, lastErr
}

// repositoryCallError returns the error of a call into a repository that callAgain repeated: a 404 at
// every call says the repository does not exist or does not show yet.
func repositoryCallError(summary, workspace, repository string, err error, settings verifySettings, credential string) diag.Diagnostic {
	if !errors.Is(err, client.ErrNotFound) {
		return callError(summary, err, credential)
	}

	return diag.NewErrorDiagnostic(summary, fmt.Sprintf(
		"Bitbucket does not find the workspace %s, repository %s, which does not exist or does not show yet: %v. It was asked "+
			"up to %d times, every %s; `verify` sets how long it waits for a repository made moments before.",
		workspace, repository, err, settings.maxAttempts, settings.interval,
	))
}

// name names the variable in messages: "repository variable DEPLOY_TOKEN".
func (r *variableResource[M, P]) name(fields *variableFields) string {
	return fmt.Sprintf("%s %s", r.kind.what, fields.Key.ValueString())
}

// request is what a write of fields sends, with value from value or value_wo.
func request(fields *variableFields, value string) models.PipelineVariableRequest {
	return models.PipelineVariableRequest{
		Key:     fields.Key.ValueString(),
		Value:   value,
		Secured: fields.Secured.ValueBool(),
	}
}

// sentValue returns the value a write sends: value from the plan, or else value_wo from the
// configuration, as Terraform leaves a write-only argument out of the plan.
func sentValue(ctx context.Context, config tfsdk.Config, fields *variableFields, diags *diag.Diagnostics) string {
	if !fields.Value.IsNull() {
		return fields.Value.ValueString()
	}

	var valueWO types.String
	diags.Append(config.GetAttribute(ctx, path.Root("value_wo"), &valueWO)...)

	return valueWO.ValueString()
}

// withUUID returns the variable with uuid from a list, as the read of a deployment variable, which
// Bitbucket has no call for, finds it.
func withUUID(variables []models.PipelineVariable, uuid string) (*models.PipelineVariable, error) {
	return found(variables, "UUID "+uuid, func(variable models.PipelineVariable) bool { return variable.UUID == uuid })
}

// withKey returns the variable with key from a list, as an import by key finds it.
func withKey(variables []models.PipelineVariable, key string) (*models.PipelineVariable, error) {
	return found(variables, "key "+key, func(variable models.PipelineVariable) bool { return variable.Key == key })
}

// found returns the variable of a list that matches, or an error matching client.ErrNotFound that
// names what was looked for.
func found(variables []models.PipelineVariable, what string, match func(models.PipelineVariable) bool) (*models.PipelineVariable, error) {
	if i := slices.IndexFunc(variables, match); i >= 0 {
		return &variables[i], nil
	}

	return nil, fmt.Errorf("%w: no variable has the %s", client.ErrNotFound, what)
}

// variableIDPart is a variable's own part of its import id: its UUID in braces, or else its key.
func variableIDPart() importPart {
	return importPart{attribute: "uuid", uuid: true, otherwise: "key", otherwiseForm: variableKey, otherwiseRule: keyRule}
}

// keyRule is the rule of a variable's key, as the errors that refuse one say it.
const keyRule = "must hold only ASCII letters, digits and underscores, and not start with a digit"

// parentNames names the variable's parents with their attributes: workspace acme, repository website.
func (r *variableResource[M, P]) parentNames(model P) string {
	values := model.parents()
	names := make([]string, len(values))
	for i, value := range values {
		names[i] = r.kind.importID.parts[i].attribute + " " + value
	}

	return strings.Join(names, ", ")
}

// variableAttributes are the attributes every variable resource has, its parents' left out.
func variableAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"key": schema.StringAttribute{
			MarkdownDescription: "The variable's name in a build, which the provider takes in ASCII letters, digits and " +
				"underscores, not starting with a digit. Keys are case-sensitive, so `TOKEN` and `token` are two variables. " +
				"Changing it renames the variable.",
			Required: true,
			Validators: []validator.String{
				stringvalidator.RegexMatches(variableKey, keyRule),
			},
		},
		"value": schema.StringAttribute{
			MarkdownDescription: "The variable's value, which the state keeps. Set this or `value_wo`. Bitbucket never answers a " +
				"secured value, so a change to one made outside Terraform does not show in a plan.",
			Optional:   true,
			Sensitive:  true,
			Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"value_wo": schema.StringAttribute{
			MarkdownDescription: "The variable's value as a write-only argument, which Terraform keeps out of the plan and the " +
				"state, so it takes an ephemeral value such as one from Vault; it needs Terraform 1.11 or later. Set this or " +
				"`value`. The provider sends it with the create and with every update, which a change of `value_wo_version` " +
				"makes, and compares it with Bitbucket's only in the reads right after a write that sends it: a change made " +
				"outside Terraform does not show in a plan, and the next update overwrites it.",
			Optional:   true,
			Sensitive:  true,
			WriteOnly:  true,
			Validators: []validator.String{stringvalidator.LengthAtLeast(1), stringvalidator.AlsoRequires(path.MatchRoot("value_wo_version"))},
		},
		"value_wo_version": schema.Int64Attribute{
			MarkdownDescription: "A number to change, such as raise by one, whenever `value_wo` should be sent again. Required with `value_wo`.",
			Optional:            true,
			Validators:          []validator.Int64{int64validator.AlsoRequires(path.MatchRoot("value_wo"))},
		},
		"secured": schema.BoolAttribute{
			MarkdownDescription: "Whether Bitbucket hides the value: it never answers it, and masks it in build logs. False by " +
				"default. Making a secured variable plain sends the configured value along with it.",
			Optional: true,
			Computed: true,
			Default:  booldefault.StaticBool(false),
		},
		"uuid": schema.StringAttribute{
			MarkdownDescription: "The variable's UUID, in braces.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
	}
}

// drfaust92Variable returns the attributes every variable resource has from a DrFaust92 entry. The
// value carries over as DrFaust92 kept it, the configured value, as Bitbucket never answers a
// secured one; a write-only value's version carries over, so the read keeps the value out of state.
func drfaust92Variable(ctx context.Context, old drfaust92State) variableFields {
	return variableFields{
		Key:              old.StringAt("key"),
		Value:            old.StringAt("value"),
		ValueWO:          types.StringNull(),
		ValueWOVersion:   old.Int64At("value_wo_version"),
		Secured:          old.BoolAt("secured"),
		UUID:             old.StringAt("uuid"),
		resourceSettings: noSettings(ctx),
	}
}
