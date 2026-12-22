package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// schemaVersion is every resource's schema version. DrFaust92's releases up to 2.57.0 declare none, so
// their entries are at version 0, which goes through the resource's conversion.
const schemaVersion = 1

// terraform-plugin-framework-timeouts' own words on a timeout's format, and on a delete's timeout.
const (
	timeoutFormat = `A string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) ` +
		`consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are ` +
		`"s" (seconds), "m" (minutes), "h" (hours).`
	deleteTimeoutNote = `Setting a timeout for a Delete operation is only applicable if ` +
		`changes are saved into state before the destroy operation occurs.`
)

// resourceSettings are the two settings every resource has, which its model embeds: how it reads an
// object back after a write, and how long each operation may take. Bitbucket holds neither.
type resourceSettings struct {
	// Verify overrides the provider's verify for the resource: a verifyModel, or null.
	Verify types.Object `tfsdk:"verify"`
	// Timeouts bounds the resource's create, update and delete, each with its reads.
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

// withSettings returns a resource's attributes with the two of resourceSettings added:
//
//	Attributes: withSettings(ctx, map[string]schema.Attribute{"name": schema.StringAttribute{Required: true}})
func withSettings(ctx context.Context, attributes map[string]schema.Attribute) map[string]schema.Attribute {
	all := map[string]schema.Attribute{
		"verify":   resourceVerifyAttribute(),
		"timeouts": timeoutsAttribute(ctx, true),
	}
	maps.Copy(all, attributes)

	return all
}

// noSettings is both settings left out, for a state entry converted from DrFaust92's, which has
// neither. Their types come from the schema's attributes, so the two always match.
func noSettings(ctx context.Context) resourceSettings {
	return resourceSettings{
		Verify:   types.ObjectNull(resourceVerifyAttribute().GetType().(types.ObjectType).AttrTypes),
		Timeouts: timeouts.Value{Object: types.ObjectNull(timeoutsAttribute(ctx, true).GetType().(timeouts.Type).AttrTypes)},
	}
}

// settingsOnly reports whether an update changes nothing but verify and timeouts, which Bitbucket does
// not hold: the resource then saves the plan as its state and sends nothing. A computed value the plan
// does not know yet counts as a change, so one that never changes wants UseStateForUnknown.
func settingsOnly(ctx context.Context, req resource.UpdateRequest) (bool, diag.Diagnostics) {
	var plan, state types.Object
	diags := req.Plan.Get(ctx, &plan)
	diags.Append(req.State.Get(ctx, &state)...)

	planned, stored := plan.Attributes(), state.Attributes()
	for _, setting := range []string{"verify", "timeouts"} {
		delete(planned, setting)
		delete(stored, setting)
	}

	return !diags.HasError() && maps.EqualFunc(planned, stored, attr.Value.Equal), diags
}

// resourceVerifyAttribute is a resource's verify setting, which overrides the provider block's.
func resourceVerifyAttribute() schema.Attribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: fmt.Sprintf("%s It overrides the provider's `verify`; what it leaves out keeps the provider's.", verifyDescription),
		Optional:            true,
		Attributes: map[string]schema.Attribute{
			"interval": schema.StringAttribute{
				MarkdownDescription: intervalDescription(),
				Optional:            true,
				Validators:          intervalValidators(),
			},
			"max_attempts": schema.Int64Attribute{
				MarkdownDescription: maxAttemptsDescription(),
				Optional:            true,
				Validators:          maxAttemptsValidators(),
			},
		},
	}
}

// timeoutsAttribute is a resource's `timeouts = { create, update, delete }`, each more than 0, without
// create for a resource that creates nothing.
func timeoutsAttribute(ctx context.Context, create bool) schema.Attribute {
	byDefault := fmt.Sprintf(
		"%g minutes by default, or the provider's `rate_limit_timeout` when that is longer. %s",
		defaultTimeout.Minutes(),
		timeoutFormat,
	)
	attribute := timeouts.Attributes(ctx, timeouts.Opts{
		Create:            create,
		Update:            true,
		Delete:            true,
		CreateDescription: fmt.Sprintf("How long the create may take, its reads after the write included, %s", byDefault),
		UpdateDescription: fmt.Sprintf("How long an update may take, its reads after the write included, %s", byDefault),
		DeleteDescription: fmt.Sprintf("How long the delete may take, %s %s", byDefault, deleteTimeoutNote),
	}).(schema.SingleNestedAttribute)

	for name, nested := range attribute.Attributes {
		timeout := nested.(schema.StringAttribute)
		// The library's attributes share one Validators slice, so each appends to a copy of it.
		timeout.Validators = append(slices.Clone(timeout.Validators), positiveTimeout{})
		attribute.Attributes[name] = timeout
	}

	return attribute
}

// workspaceAttribute is the workspace a resource is in, which a change of replaces the object.
func workspaceAttribute() schema.Attribute {
	return workspaceAttributeWith("Changing it makes a new object.")
}

// workspaceAttributeWith is workspaceAttribute with what a change does described by note. planWorkspace
// plans it where the configuration leaves it out.
func workspaceAttributeWith(note string) schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf("%s %s", workspaceDescription, note),
		Optional:            true,
		Computed:            true,
		Validators:          []validator.String{lowercaseSlug{}},
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.UseStateForUnknown(),
			stringplanmodifier.RequiresReplace(),
		},
	}
}

// repositoryAttribute is the repository a resource is in, which a change of replaces the object.
func repositoryAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The repository's slug, as in bitbucket.org/acme/website. Changing it makes a new object.",
		Required:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// projectKeyAttribute is the key of the project a resource is of, which a change of replaces the object.
func projectKeyAttribute(description string) schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf("%s Changing it makes a new object.", description),
		Required:            true,
		Validators:          []validator.String{stringvalidator.RegexMatches(projectKey, projectKeyRule)},
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// accountUUID refuses an account named otherwise than by its UUID in braces, in lowercase, as Bitbucket
// answers it: an account ID or a username would read back as the UUID and show a change at every plan.
func accountUUID() validator.String {
	return stringvalidator.RegexMatches(
		lowercaseUUID,
		"must be an account's UUID in braces, in lowercase, as Bitbucket answers it, not its account ID or username",
	)
}

// avatarAttribute is a project's or a repository's picture, whose description starts with picture.
// Bitbucket never answers it as sent.
func avatarAttribute(picture string) schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf("%s The provider sends it with the create and whenever it changes, and never compares "+
			"it, as Bitbucket answers an address of its own instead: a picture changed outside Terraform does not show in a plan.", picture),
		Optional:   true,
		Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
	}
}

// avatarLinks are the links a write sends for avatar: none when the configuration has no avatar.
func avatarLinks(avatar types.String) *models.AvatarLinks {
	if avatar.IsNull() || avatar.IsUnknown() {
		return nil
	}

	return &models.AvatarLinks{Avatar: models.Link{Href: avatar.ValueString()}}
}

// stateOf returns the state as a model, nil before a create, when there is none.
func stateOf[T any](ctx context.Context, state tfsdk.State) (*T, diag.Diagnostics) {
	if state.Raw.IsNull() {
		return nil, nil
	}

	var model T
	diags := state.Get(ctx, &model)

	return &model, diags
}

// deleteObject runs remove within the delete's timeout and reports its error under summary, but a
// 404: the object is gone either way.
func (d *providerData) deleteObject(ctx context.Context, timeout timeoutOf, summary string, remove func(context.Context) error) diag.Diagnostics {
	ctx, cancel, diags := d.withTimeout(ctx, "delete", timeout)
	defer cancel()
	if diags.HasError() {
		return diags
	}

	if err := remove(ctx); err != nil && !errors.Is(err, client.ErrNotFound) {
		diags.Append(callError(summary, err, d.credential))
	}

	return diags
}

// removeMissing removes an object Bitbucket no longer has from the state, so the next plan creates it.
func removeMissing(ctx context.Context, resp *resource.ReadResponse, what string, fields map[string]any) {
	tflog.Warn(ctx, fmt.Sprintf("found no %s in Bitbucket; removing it from the state", what), fields)
	resp.State.RemoveResource(ctx)
}

// avatarChange returns the links an update sends for avatar: the picture when the plan changes it to
// one, and none when it keeps it or leaves it out.
func avatarChange(planned, stated types.String) *models.AvatarLinks {
	if planned.Equal(stated) {
		return nil
	}

	return avatarLinks(planned)
}

// hasCapitals reports whether a workspace is written with capitals, which Bitbucket never writes in its
// slug or its UUID.
func hasCapitals(workspace string) bool {
	return workspace != strings.ToLower(workspace)
}

// lowercaseSlug refuses a workspace written with capitals: Bitbucket's slugs are lowercase, its 1.0
// API refuses capitals, and the state would keep a case the import id or the API may not have.
type lowercaseSlug struct{}

func (lowercaseSlug) Description(context.Context) string {
	return "a slug, or a UUID in braces, in lowercase"
}

func (v lowercaseSlug) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (lowercaseSlug) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	value := req.ConfigValue.ValueString()
	if value == "" {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid workspace",
			fmt.Sprintf("%s is empty: it takes a workspace's slug, such as acme, or its UUID in braces.", req.Path),
		)
		return
	}
	if hasCapitals(value) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid workspace",
			fmt.Sprintf("%s is %q; a workspace's slug and UUID are lowercase, such as %q.", req.Path, value, strings.ToLower(value)),
		)
	}
}

// knownOr returns planned, or answered when the plan does not know the value yet.
func knownOr(planned types.String, answered string) types.String {
	if planned.IsUnknown() {
		return types.StringValue(answered)
	}

	return planned
}

// knownBoolOr returns planned, or answered when the plan does not know the value yet.
func knownBoolOr(planned types.Bool, answered bool) types.Bool {
	if planned.IsUnknown() {
		return types.BoolValue(answered)
	}

	return planned
}

// codeList lists values for a description: "`a`, `b` or `c`".
func codeList(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = fmt.Sprintf("`%s`", value)
	}

	return orList(quoted)
}

// orList lists values for a message: "a, b or c".
func orList(values []string) string {
	if len(values) < 2 {
		return strings.Join(values, "")
	}

	return fmt.Sprintf("%s or %s", strings.Join(values[:len(values)-1], ", "), values[len(values)-1])
}
