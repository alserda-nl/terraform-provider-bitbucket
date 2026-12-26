package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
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

// userSSHKeyType is the resource's type, which renames DrFaust92's bitbucket_ssh_key.
const userSSHKeyType = "bitbucket_user_ssh_key"

// sshKeyNoun names an SSH key in messages.
const sshKeyNoun = "SSH key"

// sshKeyTaken is Bitbucket's refusal of a key an account has, whatever its comment.
const sshKeyTaken = "Someone has already added that SSH key."

// expiryFraction is the fraction of a second in an expiry, of which Bitbucket keeps six digits.
var expiryFraction = regexp.MustCompile(`\.(\d+)`)

// userSSHKeyModel is bitbucket_user_ssh_key's arguments and attributes.
type userSSHKeyModel struct {
	// User is the UUID, in braces, of the account that holds the key.
	User types.String `tfsdk:"user"`
	// Key is the public key as configured: its type, its base64 and a comment if any.
	Key types.String `tfsdk:"key"`
	// Label is the key's label in Bitbucket.
	Label types.String `tfsdk:"label"`
	// Comment is the comment Bitbucket keeps apart from the key.
	Comment types.String `tfsdk:"comment"`
	// ExpiresOn is when the key expires: as configured, or as Bitbucket answers it.
	ExpiresOn types.String `tfsdk:"expires_on"`
	// Fingerprint is the key's SHA-256 fingerprint.
	Fingerprint types.String `tfsdk:"fingerprint"`
	// LastUsed is when the key was last used, null for never.
	LastUsed types.String `tfsdk:"last_used"`
	// UUID is the key's UUID, in braces.
	UUID types.String `tfsdk:"uuid"`
	// resourceSettings are the key's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithImportState
	resource.ResourceWithModifyPlan
	resource.ResourceWithMoveState
} = (*userSSHKeyResource)(nil)

// userSSHKeyResource is bitbucket_user_ssh_key.
type userSSHKeyResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newUserSSHKeyResource is bitbucket_user_ssh_key.
func newUserSSHKeyResource() resource.Resource {
	return &userSSHKeyResource{}
}

// userSSHKeyImportID is the key's import id, DrFaust92's form too.
func userSSHKeyImportID() importID {
	return importID{
		resourceType: userSSHKeyType,
		parts: []importPart{
			{attribute: "user", uuid: true},
			{attribute: "uuid", uuid: true},
		},
	}
}

func (r *userSSHKeyResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = userSSHKeyType
}

func (r *userSSHKeyResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An SSH key of an account, which reaches every repository the account can reach. Bitbucket " +
			"lets an API token manage only the SSH keys of its own account, and an OAuth consumer none: with one the plan " +
			"fails. It compares keys without their comment and refuses a key that an account holds, or a repository as " +
			"a deploy key. " +
			"An API token needs the scopes `read:ssh-key:bitbucket`, `write:ssh-key:bitbucket` and `delete:ssh-key:bitbucket`.",
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"user": schema.StringAttribute{
				MarkdownDescription: "The UUID, in braces and in lowercase, of the account that holds the key, as Bitbucket answers " +
					"it: the `uuid` of `data.bitbucket_current_user`. Changing it makes a new key.",
				Required:      true,
				Validators:    []validator.String{accountUUID()},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"key": schema.StringAttribute{
				MarkdownDescription: "The public key as an OpenSSH `.pub` file holds it: its type, its base64 and a comment if " +
					"any, which Bitbucket keeps apart, in `comment`. An RSA key needs at least 2048 bits. A new key makes a new " +
					"SSH key; a new comment alone changes nothing in Bitbucket. After an import it is the key without its comment.",
				Required:      true,
				Validators:    []validator.String{rsaKeyLength{what: sshKeyNoun}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(newKeyReplaces, newSSHKeyReplaces, newSSHKeyReplaces)},
			},
			"label": schema.StringAttribute{
				MarkdownDescription: "The key's label. Changing it changes the key in place, and Bitbucket then empties `comment`.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"comment": schema.StringAttribute{
				MarkdownDescription: "The comment the key was added with, which Bitbucket keeps apart from it; empty for none, " +
					"and after a change of `label`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"expires_on": expiresOnAttribute(),
			"fingerprint": schema.StringAttribute{
				MarkdownDescription: "The key's SHA-256 fingerprint in base64 without padding, as Bitbucket answers it.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"last_used": schema.StringAttribute{
				MarkdownDescription: "When the key was last used, in UTC, as the last refresh read it; null for never.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The key's UUID, in braces, which its import id ends in.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		}),
	}
}

// expiresOnAttribute is the key's expiry, which Bitbucket sets only when it adds the key.
func expiresOnAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "When the key expires: an RFC 3339 date and time, such as `2027-01-31T12:00:00+01:00`, with " +
			"at most six digits after the second, or a date, such as `2027-01-31`, which stands for its midnight in UTC. " +
			"Left out, a new key never expires and an existing key keeps the expiry Bitbucket has. Bitbucket answers the " +
			"time in UTC, and the state keeps it as configured while it names the same time. A new expiry must lie in the " +
			"future and makes a new key, as Bitbucket changes no expiry; the old key goes first, as Bitbucket refuses a key " +
			"an account holds, so `create_before_destroy` fails on it. An expired key stays, as Bitbucket keeps it.",
		Optional:   true,
		Computed:   true,
		Validators: []validator.String{expiryForm{}},
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.UseStateForUnknown(),
			stringplanmodifier.RequiresReplaceIf(newExpiryReplaces, newExpiryReplacesDescription, newExpiryReplacesDescription),
		},
	}
}

// newSSHKeyReplaces says when a change of key replaces the SSH key.
const newSSHKeyReplaces = "A new key makes a new SSH key; a new comment alone does not."

// newExpiryReplacesDescription says when a change of expiry replaces the SSH key.
const newExpiryReplacesDescription = "An expiry of another time makes a new SSH key, as Bitbucket changes no expiry."

// newExpiryReplaces replaces the key when the planned expiry names another time than the state's.
func newExpiryReplaces(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = !sameExpiry(req.PlanValue, req.StateValue)
}

func (r *userSSHKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan refuses what Bitbucket refuses: a key that an OAuth consumer adds, and a new expiry in the
// past. It plans the comment of a key whose label changes as unknown, as Bitbucket empties it.
func (r *userSSHKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan userSSHKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	state, diags := stateOf[userSSHKeyModel](ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if state == nil && r.data.oauthConsumer {
		resp.Diagnostics.Append(r.data.refuseOAuthConsumer(
			"Cannot add an SSH key with an OAuth consumer",
			"add, change or remove an account's SSH keys",
			"Set the resource's provider to a provider block that logs in with an API token of the key's account",
		))
	}

	newExpiry := state == nil || !sameExpiry(plan.ExpiresOn, state.ExpiresOn)
	if expiry, known := expiryOf(plan.ExpiresOn); known && newExpiry && !expiry.After(time.Now()) {
		resp.Diagnostics.AddAttributeError(path.Root("expires_on"), "Expiry in the past", fmt.Sprintf(
			"expires_on is %s, which has passed; Bitbucket refuses a key whose expiry lies in the past.", plan.ExpiresOn.ValueString(),
		))
	}

	if state != nil && !plan.Label.Equal(state.Label) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("comment"), types.StringUnknown())...)
	}
}

func (r *userSSHKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan userSSHKeyModel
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

	request := models.SSHKeyRequest{Key: plan.Key.ValueString(), Label: plan.Label.ValueString()}
	if expiry, known := expiryOf(plan.ExpiresOn); known {
		request.ExpiresOn = &expiry
	}

	created, err := r.data.client.SSH.CreateKey(ctx, plan.User.ValueString(), request)
	if isSSHKeyTaken(err) {
		resp.Diagnostics.Append(r.alreadyThere(ctx, settings, plan, err))
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot add the %s", plan.name()), err, r.data.credential))
		return
	}

	plan.answered(created)
	resp.Diagnostics.Append(r.readBack(ctx, plan, created)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *userSSHKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state userSSHKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	user, uuid := state.User.ValueString(), state.UUID.ValueString()
	key, err := r.data.client.SSH.GetKey(ctx, user, uuid)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, sshKeyNoun, map[string]any{
			"user":  user,
			"uuid":  uuid,
			"error": err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read SSH key %s", uuid), err, r.data.credential))
		return
	}

	// DrFaust92's state can name the account by its account ID, which reads back as the owner's UUID.
	if !bracedUUID.MatchString(user) && key.Owner.UUID != "" {
		state.User = types.StringValue(key.Owner.UUID)
	}

	// The configured key stays while Bitbucket holds it, as Bitbucket answers it without its comment.
	if withoutComment(state.Key.ValueString()) != key.Key {
		state.Key = types.StringValue(key.Key)
	}
	state.Label = nullIfEmpty(key.Label)
	state.Comment = types.StringValue(key.Comment)
	state.ExpiresOn = keptExpiry(state.ExpiresOn, key.ExpiresOn)
	state.Fingerprint = types.StringValue(key.Fingerprint)
	state.LastUsed = answeredTime(key.LastUsed)
	state.UUID = types.StringValue(key.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update sends a new label, the one argument Bitbucket changes, which empties the key's comment. A new
// comment of the key and the settings, which Bitbucket does not hold, update in place too.
func (r *userSSHKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state userSSHKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.Label.Equal(state.Label) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		return
	}

	ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.data.client.SSH.UpdateKey(ctx, plan.User.ValueString(), plan.UUID.ValueString(), models.SSHKeyUpdate{Label: plan.Label.ValueString()})
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update the %s", plan.name()), err, r.data.credential))
		return
	}

	plan.Comment = types.StringValue(updated.Comment)
	resp.Diagnostics.Append(r.readBack(ctx, plan, updated)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *userSSHKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state userSSHKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete the %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.SSH.DeleteKey(ctx, state.User.ValueString(), state.UUID.ValueString())
	})...)
}

func (r *userSSHKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	userSSHKeyImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_ssh_key; there is no UpgradeState, as DrFaust92 has no type of
// this name.
func (r *userSSHKeyResource) MoveState(context.Context) []resource.StateMover {
	return userSSHKeyConversion().movers()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *userSSHKeyResource) importForm() importID {
	return userSSHKeyImportID()
}

// alreadyThere is the error of a create Bitbucket refused for a key: it names the key's import id once
// the account's list shows the key, which it can leave out for a moment after the key's create, and
// otherwise Bitbucket's refusal, as for a key another account holds.
func (r *userSSHKeyResource) alreadyThere(ctx context.Context, settings verifySettings, plan userSSHKeyModel, refusal error) diag.Diagnostic {
	user, wanted := plan.User.ValueString(), withoutComment(plan.Key.ValueString())

	held, err := callAgain(ctx, settings, plan.name(), func() (*models.SSHKey, error) {
		keys, err := r.data.client.SSH.ListKeys(ctx, user)
		if err != nil {
			return nil, err
		}

		index := slices.IndexFunc(keys, func(key models.SSHKey) bool { return key.Key == wanted })
		if index < 0 {
			return nil, fmt.Errorf("%w: account %s lists no such key", client.ErrNotFound, user)
		}

		return &keys[index], nil
	})
	if err != nil {
		return callError(fmt.Sprintf("Cannot add the %s", plan.name()), refusal, r.data.credential)
	}

	return userSSHKeyImportID().alreadyThere(plan.name(), user, held.UUID)
}

// readBack reads the key back after a write until it holds what was sent.
func (r *userSSHKeyResource) readBack(ctx context.Context, plan userSSHKeyModel, written *models.SSHKey) diag.Diagnostics {
	user, uuid := plan.User.ValueString(), plan.UUID.ValueString()

	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		written,
		func(ctx context.Context) (*models.SSHKey, error) {
			return r.data.client.SSH.GetKey(ctx, user, uuid)
		},
		func(key *models.SSHKey) checks {
			var c checks
			c.addString("key", types.StringValue(withoutComment(plan.Key.ValueString())), key.Key)
			c.addString("label", types.StringValue(plan.Label.ValueString()), key.Label)

			return c
		},
	)

	return diags
}

// answered sets what a create's plan leaves unknown from Bitbucket's answer.
func (m *userSSHKeyModel) answered(key *models.SSHKey) {
	m.Comment = types.StringValue(key.Comment)
	m.Fingerprint = types.StringValue(key.Fingerprint)
	m.LastUsed = answeredTime(key.LastUsed)
	m.UUID = types.StringValue(key.UUID)
	if m.ExpiresOn.IsUnknown() {
		m.ExpiresOn = answeredTime(key.ExpiresOn)
	}
}

// name names the key in messages by its label, or by its UUID while it has none: "SSH key laptop".
func (m userSSHKeyModel) name() string {
	switch {
	case m.Label.ValueString() != "":
		return fmt.Sprintf("SSH key %s", m.Label.ValueString())
	case m.UUID.ValueString() != "":
		return fmt.Sprintf("SSH key %s", m.UUID.ValueString())
	default:
		return sshKeyNoun
	}
}

// isSSHKeyTaken reports whether err is Bitbucket's refusal of a key an account has.
func isSSHKeyTaken(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && slices.Contains(apiErr.Fields["key"], sshKeyTaken)
}

// expiryOf returns the time an expiry names, a date standing for its midnight in UTC, and whether it is
// a known one that reads as either.
func expiryOf(expiry types.String) (time.Time, bool) {
	if expiry.IsNull() || expiry.IsUnknown() {
		return time.Time{}, false
	}

	parsed, err := time.Parse(time.RFC3339Nano, expiry.ValueString())
	if err != nil {
		parsed, err = time.Parse(time.DateOnly, expiry.ValueString())
	}

	return parsed, err == nil
}

// sameExpiry reports whether two expiries name the same time, or are both null or unknown alike.
func sameExpiry(one, other types.String) bool {
	oneTime, oneKnown := expiryOf(one)
	otherTime, otherKnown := expiryOf(other)
	if !oneKnown || !otherKnown {
		return one.Equal(other)
	}

	return oneTime.Equal(otherTime)
}

// keptExpiry returns the state's expiry while it names the time Bitbucket answers, else the answer's.
func keptExpiry(stated types.String, answered *time.Time) types.String {
	if expiry, known := expiryOf(stated); known && answered != nil && expiry.Equal(*answered) {
		return stated
	}

	return answeredTime(answered)
}

// answeredTime returns a time Bitbucket answered in RFC 3339 and UTC, null for none.
func answeredTime(answered *time.Time) types.String {
	if answered == nil {
		return types.StringNull()
	}

	return types.StringValue(answered.UTC().Format(time.RFC3339Nano))
}

// expiryForm refuses an expiry that is neither an RFC 3339 date and time nor a date, and one more
// precise than the microsecond Bitbucket keeps.
type expiryForm struct{}

func (expiryForm) Description(context.Context) string {
	return "an RFC 3339 date and time, with at most six digits after the second, or a date"
}

func (v expiryForm) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v expiryForm) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	value := req.ConfigValue.ValueString()
	if _, known := expiryOf(req.ConfigValue); !known {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid expiry", fmt.Sprintf("%s is %q; it must be %s.", req.Path, value, v.Description(ctx)))
		return
	}

	if fraction := expiryFraction.FindStringSubmatch(value); fraction != nil && len(fraction[1]) > 6 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid expiry", fmt.Sprintf(
			"%s is %q; Bitbucket keeps an expiry to the microsecond, so it takes at most six digits after the second.", req.Path, value,
		))
	}
}

// userSSHKeyConversion converts DrFaust92's bitbucket_ssh_key, whose key keeps the comment DrFaust92
// kept, which the read leaves as it is; 2.57.0 adds the expiry, fingerprint and last use.
func userSSHKeyConversion() drfaust92Conversion[userSSHKeyModel] {
	return drfaust92Conversion[userSSHKeyModel]{
		typeName:     "bitbucket_ssh_key",
		identifiedBy: []string{"user", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (userSSHKeyModel, diag.Diagnostics) {
			return userSSHKeyModel{
				User:             old.StringAt("user"),
				Key:              old.StringAt("key"),
				Label:            old.StringAt("label"),
				Comment:          old.TextAt("comment"),
				ExpiresOn:        old.StringAt("expires_on"),
				Fingerprint:      old.StringAt("fingerprint"),
				LastUsed:         old.StringAt("last_used"),
				UUID:             old.StringAt("uuid"),
				resourceSettings: noSettings(ctx),
			}, nil
		},
	}
}
