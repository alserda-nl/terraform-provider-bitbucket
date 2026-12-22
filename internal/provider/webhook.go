package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// longestWebhookSecret is the most bytes in UTF-8 Bitbucket takes in a webhook's secret.
const longestWebhookSecret = 128

// unknownWebhookEvent is Bitbucket's refusal of an event it does not know, which names neither the event
// nor a field.
const unknownWebhookEvent = "Not a valid hook"

// webhookFields are the attributes every webhook resource has; its model embeds them next to those
// naming its repository or workspace.
type webhookFields struct {
	// URL is where Bitbucket sends the requests.
	URL types.String `tfsdk:"url"`
	// Description is the webhook's title in Bitbucket.
	Description types.String `tfsdk:"description"`
	// Events are the events Bitbucket sends a request for.
	Events types.Set `tfsdk:"events"`
	// Active says whether Bitbucket sends the requests.
	Active types.Bool `tfsdk:"active"`
	// SkipCertVerification says whether Bitbucket sends them without checking the URL's certificate.
	SkipCertVerification types.Bool `tfsdk:"skip_cert_verification"`
	// HistoryEnabled says whether Bitbucket keeps the requests for viewing.
	HistoryEnabled types.Bool `tfsdk:"history_enabled"`
	// Secret is the secret as the state keeps it; null when secret_wo sets it.
	Secret types.String `tfsdk:"secret"`
	// SecretWO is the secret as a write-only argument, in the configuration only.
	SecretWO types.String `tfsdk:"secret_wo"`
	// SecretWOVersion sends secret_wo again whenever it changes.
	SecretWOVersion types.Int64 `tfsdk:"secret_wo_version"`
	// SecretSet says whether the webhook has a secret, as Bitbucket answers it.
	SecretSet types.Bool `tfsdk:"secret_set"`
	// UUID is the webhook's UUID, in braces.
	UUID types.String `tfsdk:"uuid"`
	// resourceSettings are the webhook's verify and timeouts.
	resourceSettings
}

// webhookModel is a webhook resource's model, whose methods its pointer has.
type webhookModel interface {
	// webhook returns the webhook's own attributes.
	webhook() *webhookFields
	// parents returns the values of the path parameters before the webhook's UUID, in the API's order.
	parents() []string
}

// webhookKind is what one webhook resource has of its own: its type, its parents and its calls.
type webhookKind struct {
	// typeName is the resource's type.
	typeName string
	// what names the kind in messages, such as "workspace webhook".
	what string
	// description is the resource's description in the documentation.
	description string
	// events is the events attribute's description in the documentation.
	events string
	// parentAttributes are the schema's attributes for the parents.
	parentAttributes map[string]schema.Attribute
	// importID is the resource's import id, its last part the UUID.
	importID importID
	// waitsForParent says a create is sent again after a 404, as a new repository's webhooks answer
	// 404 for a few seconds after the repository's create.
	waitsForParent bool
	// create, read, update and remove are the client's calls for the kind.
	create func(context.Context, *client.Client, []string, models.WebhookSubscriptionRequest) (*models.WebhookSubscription, error)
	read   func(context.Context, *client.Client, []string, string) (*models.WebhookSubscription, error)
	update func(context.Context, *client.Client, []string, string, models.WebhookSubscriptionRequest) (*models.WebhookSubscription, error)
	remove func(context.Context, *client.Client, []string, string) error
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithConfigValidators
	resource.ResourceWithImportState
	resource.ResourceWithModifyPlan
	resource.ResourceWithMoveState
} = (*webhookResource[repositoryWebhookModel, *repositoryWebhookModel])(nil)

// webhookResource is a webhook resource: the model M, whose pointer P implements webhookModel, and its
// kind. It has no UpgradeState, as DrFaust92 names its webhook types otherwise.
type webhookResource[M any, P interface {
	*M
	webhookModel
}] struct {
	// kind is what the resource has of its own.
	kind webhookKind
	// conversion converts DrFaust92's state of the resource.
	conversion drfaust92Conversion[M]
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// secretWO is a webhook's secret as a write-only argument.
func secretWO() writeOnly {
	return writeOnly{name: "secret_wo"}
}

func (r *webhookResource[M, P]) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.kind.typeName
}

func (r *webhookResource[M, P]) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := webhookSettingAttributes(r.kind.events)
	maps.Copy(attributes, webhookSecretAttributes())
	maps.Copy(attributes, r.kind.parentAttributes)
	attributes["uuid"] = schema.StringAttribute{
		MarkdownDescription: "The webhook's UUID, in braces, which its import id ends in.",
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: r.kind.description,
		Version:             schemaVersion,
		Attributes:          withSettings(ctx, attributes),
	}
}

func (r *webhookResource[M, P]) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.Conflicting(path.MatchRoot("secret"), path.MatchRoot("secret_wo")),
	}
}

func (r *webhookResource[M, P]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans secret_set: true when the write sends a secret, false when it removes one, and
// otherwise what Bitbucket answered, which a new webhook starts at false.
func (r *webhookResource[M, P]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	state, diags := stateOf[M](ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	planned := P(&plan).webhook()
	var stated *webhookFields
	if state != nil {
		stated = P(state).webhook()
	}

	// What the write does to the secret shows only once both arguments are known.
	if planned.Secret.IsUnknown() || planned.SecretWOVersion.IsUnknown() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("secret_set"), types.BoolUnknown())...)
		return
	}

	secretSet := types.BoolValue(false)
	switch secretWriteOf(*planned, stated) {
	case sendSecret:
		secretSet = types.BoolValue(true)
	case keepSecret:
		if stated != nil {
			secretSet = stated.SecretSet
		}
	case removeSecret:
	}

	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("secret_set"), secretSet)...)
}

func (r *webhookResource[M, P]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&plan)
	fields := model.webhook()
	secret := sentSecret(ctx, req.Config, *fields, nil, &resp.Diagnostics)
	settings, diags := r.data.verify.overriddenBy(ctx, fields.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := r.data.withTimeout(ctx, "create", fields.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	parents, request := model.parents(), fields.request(secret)
	var lost bool
	send := func() (*models.WebhookSubscription, error) {
		webhook, err := r.kind.create(ctx, r.data.client, parents, request)
		lost = answerLost(err)

		return webhook, err
	}

	var created *models.WebhookSubscription
	var err error
	if r.kind.waitsForParent {
		created, err = callAgain(ctx, settings, fields.name(r.kind.what), send)
	} else {
		created, err = send()
	}
	if err != nil {
		resp.Diagnostics.Append(r.createError(model, err, lost, settings))
		return
	}

	fields.UUID = types.StringValue(created.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(r.readBack(ctx, model, created)...)
}

func (r *webhookResource[M, P]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	fields := model.webhook()
	webhook, err := r.kind.read(ctx, r.data.client, model.parents(), fields.UUID.ValueString())
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, r.kind.what, map[string]any{
			"parents": r.kind.importID.named(model.parents()),
			"uuid":    fields.UUID.ValueString(),
			"error":   err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read %s %s", r.kind.what, fields.UUID.ValueString()), err, r.data.credential))
		return
	}

	events, diags := types.SetValueFrom(ctx, types.StringType, nonNil(webhook.Events))
	resp.Diagnostics.Append(diags...)
	fields.URL = types.StringValue(webhook.URL)
	fields.Description = types.StringValue(webhook.Description)
	fields.Events = events
	fields.Active = types.BoolValue(webhook.Active)
	fields.SkipCertVerification = types.BoolValue(webhook.SkipCertVerification)
	fields.HistoryEnabled = types.BoolValue(webhook.HistoryEnabled)
	fields.SecretSet = types.BoolValue(webhook.SecretSet)
	fields.UUID = types.StringValue(webhook.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update sends the whole webhook, as Bitbucket's update is not partial, with the secret as
// secretWriteOf says.
func (r *webhookResource[M, P]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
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
	fields := model.webhook()
	secret := sentSecret(ctx, req.Config, *fields, P(&state).webhook(), &resp.Diagnostics)
	ctx, cancel, diags := r.data.withTimeout(ctx, "update", fields.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.kind.update(ctx, r.data.client, model.parents(), fields.UUID.ValueString(), fields.request(secret))
	if err != nil {
		refusal := callError(fmt.Sprintf("Cannot update the %s", fields.name(r.kind.what)), err, r.data.credential)
		resp.Diagnostics.Append(withUnknownEvent(refusal, err, *fields))
		return
	}

	resp.Diagnostics.Append(r.readBack(ctx, model, updated)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *webhookResource[M, P]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	fields := model.webhook()
	summary := fmt.Sprintf("Cannot delete the %s", fields.name(r.kind.what))
	resp.Diagnostics.Append(r.data.deleteObject(ctx, fields.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.kind.remove(ctx, r.data.client, model.parents(), fields.UUID.ValueString())
	})...)
}

func (r *webhookResource[M, P]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.kind.importID.importState(ctx, req, resp)
}

func (r *webhookResource[M, P]) MoveState(context.Context) []resource.StateMover {
	return r.conversion.movers()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *webhookResource[M, P]) importForm() importID {
	return r.kind.importID
}

// createError is the error of a failed create. Its answer lost, Bitbucket may have made the webhook,
// and the next apply would make another.
func (r *webhookResource[M, P]) createError(model P, err error, lost bool, settings verifySettings) diag.Diagnostic {
	fields := model.webhook()
	summary := fmt.Sprintf("Cannot create the %s", fields.name(r.kind.what))
	if lost {
		return diag.NewErrorDiagnostic(summary, fmt.Sprintf(
			"The create's answer was lost: %v.\n\nBitbucket may have made the webhook all the same: look among the webhooks "+
				"of %s, and delete it there or import it before the next apply makes another.",
			err, r.ownerName(model),
		))
	}

	if !errors.Is(err, client.ErrNotFound) {
		return withUnknownEvent(callError(summary, err, r.data.credential), err, *fields)
	}

	detail := fmt.Sprintf("Bitbucket does not find the %s, which does not exist or does not show yet: %v.", r.kind.importID.named(model.parents()), err)
	if r.kind.waitsForParent {
		detail = fmt.Sprintf("%s The create went out up to %d times, every %s; `verify` sets how long it waits for a parent "+
			"made moments before.", detail, settings.maxAttempts, settings.interval)
	}

	return diag.NewErrorDiagnostic(summary, detail)
}

// readBack reads the webhook back after a write until it holds what was sent.
func (r *webhookResource[M, P]) readBack(ctx context.Context, model P, written *models.WebhookSubscription) diag.Diagnostics {
	fields := model.webhook()
	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		fields.Verify,
		fields.name(r.kind.what),
		written,
		func(ctx context.Context) (*models.WebhookSubscription, error) {
			return r.kind.read(ctx, r.data.client, model.parents(), fields.UUID.ValueString())
		},
		func(webhook *models.WebhookSubscription) checks {
			var c checks
			c.addString("url", fields.URL, webhook.URL)
			c.addString("description", fields.Description, webhook.Description)
			c.addString("events", types.StringValue(strings.Join(sorted(setStrings(fields.Events)), ", ")), strings.Join(sorted(webhook.Events), ", "))
			c.addBool("active", fields.Active, webhook.Active)
			c.addBool("skip_cert_verification", fields.SkipCertVerification, webhook.SkipCertVerification)
			c.addBool("history_enabled", fields.HistoryEnabled, webhook.HistoryEnabled)
			c.addBool("secret_set", fields.SecretSet, webhook.SecretSet)

			return c
		},
	)

	return diags
}

// ownerName names the repository or workspace the webhook belongs to: repository acme/website.
func (r *webhookResource[M, P]) ownerName(model P) string {
	parents := model.parents()

	return fmt.Sprintf("%s %s", r.kind.importID.parts[len(parents)-1].attribute, strings.Join(parents, "/"))
}

// sentSecret returns the secret a write of plan sends after state, nil for none: secret, or else
// secret_wo from the configuration, as the plan leaves it out, or an empty one to remove it.
func sentSecret(ctx context.Context, config tfsdk.Config, plan webhookFields, state *webhookFields, diags *diag.Diagnostics) *string {
	switch secretWriteOf(plan, state) {
	case sendSecret:
		secret := plan.Secret
		if secret.IsNull() {
			secret = secretWO().value(ctx, config, diags)
		}

		return secret.ValueStringPointer()
	case removeSecret:
		return new(string)
	case keepSecret:
	}

	return nil
}

// request is what a write of the webhook sends, with secret, nil for none.
func (f webhookFields) request(secret *string) models.WebhookSubscriptionRequest {
	return models.WebhookSubscriptionRequest{
		Active:               f.Active.ValueBool(),
		Description:          f.Description.ValueString(),
		Events:               sorted(setStrings(f.Events)),
		HistoryEnabled:       f.HistoryEnabled.ValueBool(),
		Secret:               secret,
		SkipCertVerification: f.SkipCertVerification.ValueBool(),
		URL:                  f.URL.ValueString(),
	}
}

// name names the webhook in messages as what, by its title or by its UUID while it has none:
// "webhook Deploys".
func (f webhookFields) name(what string) string {
	switch {
	case f.Description.ValueString() != "":
		return fmt.Sprintf("%s %s", what, f.Description.ValueString())
	case !f.UUID.IsNull() && !f.UUID.IsUnknown():
		return fmt.Sprintf("%s %s", what, f.UUID.ValueString())
	default:
		return what
	}
}

// webhookSettingAttributes are where a webhook sends its requests, for which events, and how; events
// describes the events attribute.
func webhookSettingAttributes(events string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"url": schema.StringAttribute{
			MarkdownDescription: "Where Bitbucket sends the requests, over `https` or `http`. Bitbucket refuses an address " +
				"that is not publicly routable, and a host without a DNS record, for an inactive webhook too: where the same " +
				"configuration makes that record, add a `depends_on` on it.",
			Required: true,
		},
		"description": schema.StringAttribute{
			MarkdownDescription: "The webhook's title in Bitbucket. Empty by default.",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString(""),
		},
		"events": schema.SetAttribute{
			MarkdownDescription: events,
			ElementType:         types.StringType,
			Required:            true,
			Validators: []validator.Set{
				setvalidator.SizeAtLeast(1),
				setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
			},
		},
		"active": schema.BoolAttribute{
			MarkdownDescription: "Whether Bitbucket sends the requests. True by default.",
			Optional:            true,
			Computed:            true,
			Default:             booldefault.StaticBool(true),
		},
		"skip_cert_verification": schema.BoolAttribute{
			MarkdownDescription: "Whether Bitbucket sends the requests without checking the URL's certificate. False by default.",
			Optional:            true,
			Computed:            true,
			Default:             booldefault.StaticBool(false),
		},
		"history_enabled": schema.BoolAttribute{
			MarkdownDescription: "Whether Bitbucket keeps the requests for viewing. False by default. Bitbucket can store " +
				"false instead without an error, as it does in a workspace on the Free plan: the apply then warns, and every " +
				"plan shows the change again.",
			Optional: true,
			Computed: true,
			Default:  booldefault.StaticBool(false),
		},
	}
}

// webhookSecretAttributes are the secret a webhook signs its requests with, in either form, and
// whether it has one.
func webhookSecretAttributes() map[string]schema.Attribute {
	attributes := map[string]schema.Attribute{
		"secret": schema.StringAttribute{
			MarkdownDescription: fmt.Sprintf("The secret the webhook signs its requests with, which the state keeps; at most "+
				"%d bytes in UTF-8. Set this, `secret_wo` or neither. The provider sends it with every write, so a secret "+
				"removed outside Terraform shows as a change of `secret_set`, and the next apply sends it again.", longestWebhookSecret),
			Optional:   true,
			Sensitive:  true,
			Validators: []validator.String{stringvalidator.LengthBetween(1, longestWebhookSecret)},
		},
		"secret_set": schema.BoolAttribute{
			MarkdownDescription: "Whether the webhook has a secret, as Bitbucket answers it. With neither `secret` nor " +
				"`secret_wo`, the provider sends no secret, so one set outside Terraform stays; a configuration that drops " +
				"its secret removes it once.",
			Computed: true,
		},
	}
	maps.Copy(attributes, secretWO().attributes(
		fmt.Sprintf("The secret as a write-only argument, which Terraform keeps out of the plan and the state, so it "+
			"takes an ephemeral value such as one from Vault; it needs Terraform 1.11 or later, and `terraform test` cannot "+
			"read it. At most %d bytes in UTF-8. Set this, `secret` or neither. The provider sends it with the create and "+
			"whenever `secret_wo_version` changes, and leaves it out of other updates, which keep the webhook's secret: a "+
			"secret changed outside Terraform shows only in `secret_set`, and raising the version overwrites it.", longestWebhookSecret),
		stringvalidator.LengthBetween(1, longestWebhookSecret),
	))

	return attributes
}

// secretWrite is what a write does to a webhook's secret.
type secretWrite int

// What a write does to a webhook's secret.
const (
	// keepSecret leaves the secret out of the body, so Bitbucket keeps the webhook's.
	keepSecret secretWrite = iota
	// sendSecret sends secret, or secret_wo.
	sendSecret
	// removeSecret sends an empty secret, which removes the webhook's.
	removeSecret
)

// secretWriteOf says what a write of plan does to the secret after state, nil for a create: secret
// goes with every write, and secret_wo with the create and a change of its version. A configuration
// that drops either removes the secret once.
func secretWriteOf(plan webhookFields, state *webhookFields) secretWrite {
	switch {
	case !plan.Secret.IsNull():
		return sendSecret
	case !plan.SecretWOVersion.IsNull() && (state == nil || !plan.SecretWOVersion.Equal(state.SecretWOVersion)):
		return sendSecret
	case !plan.SecretWOVersion.IsNull():
		return keepSecret
	case state != nil && (!state.Secret.IsNull() || !state.SecretWOVersion.IsNull()):
		return removeSecret
	default:
		return keepSecret
	}
}

// answerLost reports whether a create's answer was lost, so the webhook may exist: no answer arrived,
// or Bitbucket answered with a server error. A refusal, a failed login or an unsent call makes none.
func answerLost(err error) bool {
	if err == nil || errors.Is(err, client.ErrLogin) || errors.Is(err, client.ErrInvalidOption) {
		return false
	}

	var apiErr *client.APIError

	return !errors.As(err, &apiErr) || apiErr.StatusCode >= http.StatusInternalServerError
}

// withUnknownEvent adds to a refusal that names neither the event nor a field what Bitbucket refused:
// one of the events is not one it knows.
func withUnknownEvent(refusal diag.Diagnostic, err error, fields webhookFields) diag.Diagnostic {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || apiErr.Message != unknownWebhookEvent {
		return refusal
	}

	return diag.NewErrorDiagnostic(refusal.Summary(), fmt.Sprintf(
		"%s\n\nBitbucket gives this answer when one of the events is not one it knows: %s.",
		refusal.Detail(), strings.Join(sorted(setStrings(fields.Events)), ", "),
	))
}

// drfaust92Webhook converts the attributes DrFaust92's webhook types share, dropping its id, which the
// UUID holds.
func drfaust92Webhook(ctx context.Context, old drfaust92State) (webhookFields, diag.Diagnostics) {
	events, diags := old.StringSetAt("events")

	return webhookFields{
		URL:                  old.StringAt("url"),
		Description:          old.TextAt("description"),
		Events:               events,
		Active:               old.BoolAt("active"),
		SkipCertVerification: old.BoolAt("skip_cert_verification"),
		HistoryEnabled:       old.BoolAt("history_enabled"),
		Secret:               old.StringAt("secret"),
		SecretWO:             types.StringNull(),
		SecretWOVersion:      old.Int64At("secret_wo_version"),
		SecretSet:            old.BoolAt("secret_set"),
		UUID:                 old.StringAt("uuid"),
		resourceSettings:     noSettings(ctx),
	}, diags
}
