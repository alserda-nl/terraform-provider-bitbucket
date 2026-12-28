package provider

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/ssh"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// deployKeyType is the resource's type, the same as DrFaust92's.
const deployKeyType = "bitbucket_deploy_key"

// deployKeyNoun names a deploy key in messages.
const deployKeyNoun = "deploy key"

// smallestRSAKey is the fewest bits Bitbucket takes in an RSA key.
const smallestRSAKey = 2048

// keyTaken is Bitbucket's refusal of a key the repository has, whatever its comment.
const keyTaken = "Someone has already added that access key to this repository."

// deployKeyModel is bitbucket_deploy_key's arguments and attributes.
type deployKeyModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the key gives access to.
	Repository types.String `tfsdk:"repository"`
	// Key is the public key as configured: its type, its base64 and a comment if any.
	Key types.String `tfsdk:"key"`
	// Label is the key's label in Bitbucket.
	Label types.String `tfsdk:"label"`
	// Comment is the comment Bitbucket keeps apart from the key.
	Comment types.String `tfsdk:"comment"`
	// KeyID is Bitbucket's number for the key.
	KeyID types.Int64 `tfsdk:"key_id"`
	// resourceSettings are the key's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*deployKeyResource)(nil)

// deployKeyResource is bitbucket_deploy_key.
type deployKeyResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newDeployKeyResource is bitbucket_deploy_key.
func newDeployKeyResource() resource.Resource {
	return &deployKeyResource{}
}

// deployKeyImportID is the key's import id, DrFaust92's form too.
func deployKeyImportID() importID {
	return importID{
		resourceType: deployKeyType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			{attribute: "key_id", number: true},
		},
	}
}

func (r *deployKeyResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = deployKeyType
}

func (r *deployKeyResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An SSH key added to one repository. Bitbucket changes nothing of a deploy key, so a new key or " +
			"label makes a new one, and it compares keys without their comment: a repository takes a key once. " +
			"[Bitbucket's API documentation]" +
			"(https://developer.atlassian.com/cloud/bitbucket/rest/api-group-deployments/#api-repositories-workspace-repo-slug-deploy-keys-post) " +
			"warns that any change to an OAuth consumer invalidates the deploy keys added with it. An API token " +
			"needs the scopes `admin:repository:bitbucket`, `write:ssh-key:bitbucket` and `delete:ssh-key:bitbucket`.",
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace":  workspaceAttribute(),
			"repository": repositoryAttribute(),
			"key": schema.StringAttribute{
				MarkdownDescription: "The public key as an OpenSSH `.pub` file holds it: its type, its base64 and a comment if " +
					"any, which Bitbucket keeps apart, in `comment`. An RSA key needs at least 2048 bits. A new key makes a new " +
					"deploy key; a new comment alone changes nothing in Bitbucket. After an import it is the key without its comment.",
				Required:      true,
				Validators:    []validator.String{rsaKeyLength{what: deployKeyNoun}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(newKeyReplaces, newKeyReplacesDescription, newKeyReplacesDescription)},
			},
			"label": schema.StringAttribute{
				MarkdownDescription: "The key's label. Changing it makes a new deploy key.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"comment": schema.StringAttribute{
				MarkdownDescription: "The comment the key was added with, which Bitbucket keeps apart from it; empty for none.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"key_id": schema.Int64Attribute{
				MarkdownDescription: "Bitbucket's number for the key, which its import id ends in.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
		}),
	}
}

// newKeyReplacesDescription says when a change of key replaces the deploy key.
const newKeyReplacesDescription = "A new key makes a new deploy key; a new comment alone does not."

// newKeyReplaces replaces a key when its type or base64 changes, or is not known yet.
func newKeyReplaces(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = req.PlanValue.IsUnknown() || withoutComment(req.PlanValue.ValueString()) != withoutComment(req.StateValue.ValueString())
}

func (r *deployKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out.
func (r *deployKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
}

func (r *deployKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan deployKeyModel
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
	request := models.DeployKeyRequest{Key: plan.Key.ValueString(), Label: plan.Label.ValueString()}

	// The create goes out again while it answers 404, as a repository can straight after its create.
	created, err := callAgain(ctx, settings, plan.name(), func() (*models.DeployKey, error) {
		return r.data.client.Deployments.CreateDeployKey(ctx, workspace, repository, request)
	})
	if isKeyTaken(err) {
		resp.Diagnostics.Append(r.alreadyThere(ctx, settings, plan, err))
		return
	}
	if err != nil {
		resp.Diagnostics.Append(repositoryCallError(fmt.Sprintf("Cannot add the %s", plan.name()), workspace, repository, err, settings, r.data.credential))
		return
	}

	plan.KeyID = types.Int64Value(int64(created.ID))
	plan.Comment = types.StringValue(created.Comment)
	resp.Diagnostics.Append(r.readBack(ctx, plan, created)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *deployKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state deployKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository, id := state.Workspace.ValueString(), state.Repository.ValueString(), int(state.KeyID.ValueInt64())
	key, err := r.data.client.Deployments.GetDeployKey(ctx, workspace, repository, id)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, deployKeyNoun, map[string]any{
			"workspace":  workspace,
			"repository": repository,
			"key_id":     id,
			"error":      err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read deploy key %d", id), err, r.data.credential))
		return
	}

	// The configured key stays while Bitbucket holds it, as Bitbucket answers it without its comment.
	if withoutComment(state.Key.ValueString()) != key.Key {
		state.Key = types.StringValue(key.Key)
	}
	state.Label = nullIfEmpty(key.Label)
	state.Comment = types.StringValue(key.Comment)
	state.KeyID = types.Int64Value(int64(key.ID))
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update saves the plan: Bitbucket changes nothing of a deploy key, so only a new comment of the key
// and the settings, which Bitbucket does not hold, update in place.
func (r *deployKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan deployKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *deployKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state deployKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete the %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.Deployments.DeleteDeployKey(ctx, state.Workspace.ValueString(), state.Repository.ValueString(), int(state.KeyID.ValueInt64()))
	})...)
}

func (r *deployKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	deployKeyImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_deploy_key through a moved block.
func (r *deployKeyResource) MoveState(context.Context) []resource.StateMover {
	return deployKeyConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_deploy_key after a provider switch.
func (r *deployKeyResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return deployKeyConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *deployKeyResource) importForm() importID {
	return deployKeyImportID()
}

// alreadyThere is the error of a create Bitbucket refused for a key the repository has: it names the
// key's import id once the repository's list shows the key, which it can leave out for a moment after
// the key's create, and otherwise Bitbucket's refusal.
func (r *deployKeyResource) alreadyThere(ctx context.Context, settings verifySettings, plan deployKeyModel, refusal error) diag.Diagnostic {
	workspace, repository, wanted := plan.Workspace.ValueString(), plan.Repository.ValueString(), withoutComment(plan.Key.ValueString())

	held, err := callAgain(ctx, settings, plan.name(), func() (*models.DeployKey, error) {
		keys, err := r.data.client.Deployments.ListDeployKeys(ctx, workspace, repository)
		if err != nil {
			return nil, err
		}

		index := slices.IndexFunc(keys, func(key models.DeployKey) bool { return key.Key == wanted })
		if index < 0 {
			return nil, fmt.Errorf("%w: repository %s lists no such key", client.ErrNotFound, repository)
		}

		return &keys[index], nil
	})
	if err != nil {
		return callError(fmt.Sprintf("Cannot add the %s", plan.name()), refusal, r.data.credential)
	}

	return deployKeyImportID().alreadyThere(plan.name(), workspace, repository, strconv.Itoa(held.ID))
}

// readBack reads the key back after its create until it holds what was sent.
func (r *deployKeyResource) readBack(ctx context.Context, plan deployKeyModel, written *models.DeployKey) diag.Diagnostics {
	workspace, repository, id := plan.Workspace.ValueString(), plan.Repository.ValueString(), int(plan.KeyID.ValueInt64())

	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		written,
		func(ctx context.Context) (*models.DeployKey, error) {
			return r.data.client.Deployments.GetDeployKey(ctx, workspace, repository, id)
		},
		func(key *models.DeployKey) checks {
			var c checks
			c.addString("key", types.StringValue(withoutComment(plan.Key.ValueString())), key.Key)
			c.addString("label", types.StringValue(plan.Label.ValueString()), key.Label)

			return c
		},
	)

	return diags
}

// name names the key in messages by its label, or by its number while it has none: "deploy key ci".
func (m deployKeyModel) name() string {
	switch {
	case m.Label.ValueString() != "":
		return fmt.Sprintf("deploy key %s", m.Label.ValueString())
	case !m.KeyID.IsNull() && !m.KeyID.IsUnknown():
		return fmt.Sprintf("deploy key %d", m.KeyID.ValueInt64())
	default:
		return deployKeyNoun
	}
}

// withoutComment returns a public key's type and base64, as Bitbucket answers a key, or the text as it
// is when it has fewer than two words.
func withoutComment(key string) string {
	words := strings.Fields(key)
	if len(words) < 2 {
		return key
	}

	return fmt.Sprintf("%s %s", words[0], words[1])
}

// isKeyTaken reports whether err is Bitbucket's refusal of a key the repository has.
func isKeyTaken(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && slices.Contains(apiErr.Fields["key"], keyTaken)
}

// rsaKeyLength refuses an RSA key Bitbucket refuses as too short. A key it cannot read goes to
// Bitbucket as it is, which refuses it with its own words.
type rsaKeyLength struct {
	// what names the key in the error, such as "deploy key".
	what string
}

func (rsaKeyLength) Description(context.Context) string {
	return fmt.Sprintf("an RSA key has at least %d bits", smallestRSAKey)
}

func (v rsaKeyLength) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v rsaKeyLength) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	bits, isRSA := rsaBits(req.ConfigValue.ValueString())
	if isRSA && bits < smallestRSAKey {
		resp.Diagnostics.AddAttributeError(req.Path, fmt.Sprintf("Invalid %s", v.what), fmt.Sprintf(
			"%s is an RSA key of %d bits; Bitbucket takes an RSA key of at least %d bits.", req.Path, bits, smallestRSAKey,
		))
	}
}

// rsaBits returns the length of an RSA public key's modulus, and whether key is an RSA key it can read.
func rsaBits(key string) (int, bool) {
	public, err := parsedPublicKey(key)
	if err != nil {
		return 0, false
	}

	// A certificate is no CryptoPublicKey, and only an RSA key gives an *rsa.PublicKey.
	cryptoKey, isKey := public.(ssh.CryptoPublicKey)
	if !isKey {
		return 0, false
	}

	rsaKey, isRSA := cryptoKey.CryptoPublicKey().(*rsa.PublicKey)
	if !isRSA {
		return 0, false
	}

	return rsaKey.N.BitLen(), true
}

// parsedPublicKey reads a public key in authorized-keys form: its type, its base64 and any comment.
func parsedPublicKey(text string) (ssh.PublicKey, error) {
	words := strings.Fields(text)
	if len(words) < 2 {
		return nil, errors.New("not a public key in authorized-keys form")
	}

	blob, err := base64.StdEncoding.DecodeString(words[1])
	if err != nil {
		return nil, err
	}

	return ssh.ParsePublicKey(blob)
}

// deployKeyConversion converts DrFaust92's bitbucket_deploy_key: its key_id becomes a number, and its
// key keeps the comment DrFaust92 kept, which the read leaves as it is.
func deployKeyConversion() drfaust92Conversion[deployKeyModel] {
	return drfaust92Conversion[deployKeyModel]{
		typeName:     deployKeyType,
		identifiedBy: []string{"workspace", "repository", "key_id"},
		convert: func(ctx context.Context, old drfaust92State) (deployKeyModel, diag.Diagnostics) {
			return deployKeyModel{
				Workspace:        old.WorkspaceAt("workspace"),
				Repository:       old.StringAt("repository"),
				Key:              old.StringAt("key"),
				Label:            old.StringAt("label"),
				Comment:          old.TextAt("comment"),
				KeyID:            old.NumberAt("key_id"),
				resourceSettings: noSettings(ctx),
			}, nil
		},
	}
}
