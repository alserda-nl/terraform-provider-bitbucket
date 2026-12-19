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

// webhookType is the resource's type.
const webhookType = "bitbucket_webhook"

// longestWebhookSecret is the most bytes in UTF-8 Bitbucket takes in a webhook's secret.
const longestWebhookSecret = 128

// unknownWebhookEvent is Bitbucket's refusal of an event it does not know, which names neither the event
// nor a field.
const unknownWebhookEvent = "Not a valid hook"

// webhookModel is bitbucket_webhook's arguments and attributes.
type webhookModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the webhook belongs to.
	Repository types.String `tfsdk:"repository"`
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

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithConfigValidators
	resource.ResourceWithImportState
	resource.ResourceWithModifyPlan
	resource.ResourceWithMoveState
} = (*webhookResource)(nil)

// webhookResource is bitbucket_webhook.
type webhookResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newWebhookResource is bitbucket_webhook.
func newWebhookResource() resource.Resource {
	return &webhookResource{}
}

// webhookImportID is the webhook's import id, DrFaust92's form too.
func webhookImportID() importID {
	return importID{
		resourceType: webhookType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			{attribute: "uuid", uuid: true},
		},
	}
}

// secretWO is a webhook's secret as a write-only argument.
func secretWO() writeOnly {
	return writeOnly{name: "secret_wo"}
}

func (r *webhookResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = webhookType
}

func (r *webhookResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := webhookSettingAttributes()
	maps.Copy(attributes, webhookSecretAttributes())
	attributes["workspace"] = workspaceAttribute()
	attributes["repository"] = repositoryAttribute()
	attributes["uuid"] = schema.StringAttribute{
		MarkdownDescription: "The webhook's UUID, in braces, which its import id ends in.",
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "A webhook of one repository: Bitbucket sends a request to its URL for each of its events. " +
			"The same URL and events twice make two webhooks. An API token needs the scopes `read:webhook:bitbucket`, " +
			"`write:webhook:bitbucket` and `delete:webhook:bitbucket`.",
		Version:    schemaVersion,
		Attributes: withSettings(ctx, attributes),
	}
}

func (r *webhookResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.Conflicting(path.MatchRoot("secret"), path.MatchRoot("secret_wo")),
	}
}

func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans secret_set: true when the write sends a secret, false when it removes one, and
// otherwise what Bitbucket answered, which a new webhook starts at false.
func (r *webhookResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	state, diags := stateOf[webhookModel](ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// What the write does to the secret shows only once both arguments are known.
	if plan.Secret.IsUnknown() || plan.SecretWOVersion.IsUnknown() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("secret_set"), types.BoolUnknown())...)
		return
	}

	planned := types.BoolValue(false)
	switch secretWriteOf(plan, state) {
	case sendSecret:
		planned = types.BoolValue(true)
	case keepSecret:
		if state != nil {
			planned = state.SecretSet
		}
	case removeSecret:
	}

	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("secret_set"), planned)...)
}

func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	secret := r.sentSecret(ctx, req.Config, plan, nil, &resp.Diagnostics)
	settings, diags := r.data.verify.overriddenBy(ctx, plan.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := withTimeout(ctx, "create", plan.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository, request := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.request(secret)

	// The create goes out again while it answers 404, as a repository can straight after its create.
	var lost bool
	created, err := callAgain(ctx, settings, plan.name(), func() (*models.WebhookSubscription, error) {
		webhook, err := r.data.client.Webhooks.CreateRepositoryWebhook(ctx, workspace, repository, request)
		lost = answerLost(err)

		return webhook, err
	})
	if err != nil {
		resp.Diagnostics.Append(r.createError(plan, err, lost, settings))
		return
	}

	plan.UUID = types.StringValue(created.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(r.readBack(ctx, plan, created)...)
}

func (r *webhookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository, uuid := state.Workspace.ValueString(), state.Repository.ValueString(), state.UUID.ValueString()
	webhook, err := r.data.client.Webhooks.GetRepositoryWebhook(ctx, workspace, repository, uuid)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "webhook", map[string]any{
			"workspace":  workspace,
			"repository": repository,
			"uuid":       uuid,
			"error":      err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read webhook %s", uuid), err, r.data.credential))
		return
	}

	events, diags := types.SetValueFrom(ctx, types.StringType, nonNil(webhook.Events))
	resp.Diagnostics.Append(diags...)
	state.URL = types.StringValue(webhook.URL)
	state.Description = types.StringValue(webhook.Description)
	state.Events = events
	state.Active = types.BoolValue(webhook.Active)
	state.SkipCertVerification = types.BoolValue(webhook.SkipCertVerification)
	state.HistoryEnabled = types.BoolValue(webhook.HistoryEnabled)
	state.SecretSet = types.BoolValue(webhook.SecretSet)
	state.UUID = types.StringValue(webhook.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update sends the whole webhook, as Bitbucket's update is not partial, with the secret as
// secretWriteOf says.
func (r *webhookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state webhookModel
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

	secret := r.sentSecret(ctx, req.Config, plan, &state, &resp.Diagnostics)
	ctx, cancel, diags := withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.data.client.Webhooks.UpdateRepositoryWebhook(
		ctx,
		plan.Workspace.ValueString(),
		plan.Repository.ValueString(),
		plan.UUID.ValueString(),
		plan.request(secret),
	)
	if err != nil {
		resp.Diagnostics.Append(withUnknownEvent(callError(fmt.Sprintf("Cannot update the %s", plan.name()), err, r.data.credential), err, plan))
		return
	}

	resp.Diagnostics.Append(r.readBack(ctx, plan, updated)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *webhookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete the %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.Webhooks.DeleteRepositoryWebhook(ctx, state.Workspace.ValueString(), state.Repository.ValueString(), state.UUID.ValueString())
	})...)
}

func (r *webhookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	webhookImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_hook; there is no UpgradeState, as DrFaust92 has no type of this
// name.
func (r *webhookResource) MoveState(context.Context) []resource.StateMover {
	return webhookConversion().movers()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *webhookResource) importForm() importID {
	return webhookImportID()
}

// sentSecret returns the secret a write of plan sends after state, nil for none: secret, or else
// secret_wo from the configuration, as the plan leaves it out, or an empty one to remove it.
func (r *webhookResource) sentSecret(ctx context.Context, config tfsdk.Config, plan webhookModel, state *webhookModel, diags *diag.Diagnostics) *string {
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

// createError is the error of a failed create. Its answer lost, Bitbucket may have made the webhook,
// and the next apply would make another.
func (r *webhookResource) createError(plan webhookModel, err error, lost bool, settings verifySettings) diag.Diagnostic {
	summary := fmt.Sprintf("Cannot create the %s", plan.name())
	if lost {
		return diag.NewErrorDiagnostic(summary, fmt.Sprintf(
			"The create's answer was lost: %v.\n\nBitbucket may have made the webhook all the same: look among the webhooks "+
				"of repository %s/%s, and delete it there or import it before the next apply makes another.",
			err, plan.Workspace.ValueString(), plan.Repository.ValueString(),
		))
	}

	refusal := repositoryCallError(summary, plan.Workspace.ValueString(), plan.Repository.ValueString(), err, settings, r.data.credential)

	return withUnknownEvent(refusal, err, plan)
}

// readBack reads the webhook back after a write until it holds what was sent.
func (r *webhookResource) readBack(ctx context.Context, plan webhookModel, written *models.WebhookSubscription) diag.Diagnostics {
	workspace, repository, uuid := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.UUID.ValueString()

	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		written,
		func(ctx context.Context) (*models.WebhookSubscription, error) {
			return r.data.client.Webhooks.GetRepositoryWebhook(ctx, workspace, repository, uuid)
		},
		func(webhook *models.WebhookSubscription) checks {
			var c checks
			c.addString("url", plan.URL, webhook.URL)
			c.addString("description", plan.Description, webhook.Description)
			c.addString("events", types.StringValue(strings.Join(sorted(setStrings(plan.Events)), ", ")), strings.Join(sorted(webhook.Events), ", "))
			c.addBool("active", plan.Active, webhook.Active)
			c.addBool("skip_cert_verification", plan.SkipCertVerification, webhook.SkipCertVerification)
			c.addBool("history_enabled", plan.HistoryEnabled, webhook.HistoryEnabled)
			c.addBool("secret_set", plan.SecretSet, webhook.SecretSet)

			return c
		},
	)

	return diags
}

// request is what a write of the webhook sends, with secret, nil for none.
func (m webhookModel) request(secret *string) models.WebhookSubscriptionRequest {
	return models.WebhookSubscriptionRequest{
		Active:               m.Active.ValueBool(),
		Description:          m.Description.ValueString(),
		Events:               sorted(setStrings(m.Events)),
		HistoryEnabled:       m.HistoryEnabled.ValueBool(),
		Secret:               secret,
		SkipCertVerification: m.SkipCertVerification.ValueBool(),
		URL:                  m.URL.ValueString(),
	}
}

// name names the webhook in messages by its title, or by its UUID while it has none: "webhook Deploys".
func (m webhookModel) name() string {
	switch {
	case m.Description.ValueString() != "":
		return fmt.Sprintf("webhook %s", m.Description.ValueString())
	case !m.UUID.IsNull() && !m.UUID.IsUnknown():
		return fmt.Sprintf("webhook %s", m.UUID.ValueString())
	default:
		return "webhook"
	}
}

// webhookSettingAttributes are where a webhook sends its requests, for which events, and how.
func webhookSettingAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"url": schema.StringAttribute{
			MarkdownDescription: "Where Bitbucket sends the requests, over `https` or `http`. Bitbucket refuses an address " +
				"that is not publicly routable.",
			Required: true,
		},
		"description": schema.StringAttribute{
			MarkdownDescription: "The webhook's title in Bitbucket. Empty by default.",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString(""),
		},
		"events": schema.SetAttribute{
			MarkdownDescription: "The events Bitbucket sends a request for, at least one, such as `repo:push`. Bitbucket " +
				"refuses an event it does not know, and one only a workspace's webhooks take, such as `repo:created`.",
			ElementType: types.StringType,
			Required:    true,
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
func secretWriteOf(plan webhookModel, state *webhookModel) secretWrite {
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
func withUnknownEvent(refusal diag.Diagnostic, err error, plan webhookModel) diag.Diagnostic {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || apiErr.Message != unknownWebhookEvent {
		return refusal
	}

	return diag.NewErrorDiagnostic(refusal.Summary(), fmt.Sprintf(
		"%s\n\nBitbucket gives this answer when one of the events is not one it knows: %s.",
		refusal.Detail(), strings.Join(sorted(setStrings(plan.Events)), ", "),
	))
}

// webhookConversion converts DrFaust92's bitbucket_hook: owner becomes workspace, and its id, which the
// UUID holds, is dropped.
func webhookConversion() drfaust92Conversion[webhookModel] {
	return drfaust92Conversion[webhookModel]{
		typeName:     "bitbucket_hook",
		identifiedBy: []string{"workspace", "repository", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (webhookModel, diag.Diagnostics) {
			events, diags := old.StringSetAt("events")

			return webhookModel{
				Workspace:            old.WorkspaceAt("owner"),
				Repository:           old.StringAt("repository"),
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
		},
	}
}
