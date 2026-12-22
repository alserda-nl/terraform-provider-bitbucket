package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/ssh"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// pipelineSSHKeyPairType is the resource's type, which renames DrFaust92's bitbucket_pipeline_ssh_key.
const pipelineSSHKeyPairType = "bitbucket_pipeline_ssh_key_pair"

// noSSHKeyPair is the key of Bitbucket's 404 for a repository without a key pair.
const noSSHKeyPair = "variable-service.ssh-key-pair.not-found"

// pipelineSSHKeyPairModel is bitbucket_pipeline_ssh_key_pair's arguments and attributes.
type pipelineSSHKeyPairModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository whose pipelines use the pair.
	Repository types.String `tfsdk:"repository"`
	// PrivateKey is the private key as the state keeps it; null when private_key_wo sets it.
	PrivateKey types.String `tfsdk:"private_key"`
	// PrivateKeyWO is the private key as a write-only argument, in the configuration only.
	PrivateKeyWO types.String `tfsdk:"private_key_wo"`
	// PrivateKeyWOVersion sends private_key_wo again whenever it changes.
	PrivateKeyWOVersion types.Int64 `tfsdk:"private_key_wo_version"`
	// PublicKey is the public key, as configured or derived from the private key.
	PublicKey types.String `tfsdk:"public_key"`
	// resourceSettings are the pair's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithConfigValidators
	resource.ResourceWithValidateConfig
	resource.ResourceWithImportState
	resource.ResourceWithModifyPlan
	resource.ResourceWithMoveState
} = (*pipelineSSHKeyPairResource)(nil)

// pipelineSSHKeyPairResource is bitbucket_pipeline_ssh_key_pair.
type pipelineSSHKeyPairResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newPipelineSSHKeyPairResource is bitbucket_pipeline_ssh_key_pair.
func newPipelineSSHKeyPairResource() resource.Resource {
	return &pipelineSSHKeyPairResource{}
}

// pipelineSSHKeyPairImportID is the pair's import id, DrFaust92's form too: the repository names it.
func pipelineSSHKeyPairImportID() importID {
	return importID{
		resourceType: pipelineSSHKeyPairType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
		},
	}
}

// privateKeyWO is a pair's private key as a write-only argument.
func privateKeyWO() writeOnly {
	return writeOnly{name: "private_key_wo"}
}

func (r *pipelineSSHKeyPairResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = pipelineSSHKeyPairType
}

func (r *pipelineSSHKeyPairResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := map[string]schema.Attribute{
		"workspace":  workspaceAttribute(),
		"repository": repositoryAttribute(),
		"private_key": schema.StringAttribute{
			MarkdownDescription: "The private key in PEM or OpenSSH form, which the state keeps. Set this or `private_key_wo`. " +
				"Bitbucket never answers it, so a pair replaced outside Terraform shows through its public key.",
			Optional:   true,
			Sensitive:  true,
			Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"public_key": schema.StringAttribute{
			MarkdownDescription: "The public key in OpenSSH's authorized-keys form, such as `ssh-ed25519 AAAA...`. Left out, " +
				"the provider derives it from the private key, without a comment; given, it must belong to the private key. " +
				"A private key the provider cannot read, such as one with a passphrase, needs it.",
			Optional: true,
			Computed: true,
		},
	}
	maps.Copy(attributes, privateKeyWO().attributes(
		"The private key as a write-only argument, which Terraform keeps out of the plan and the state, so it takes an "+
			"ephemeral value such as an ephemeral `tls_private_key`'s; it needs Terraform 1.11 or later, and `terraform "+
			"test` cannot read it. Set this or `private_key`. The provider sends the pair with the create and whenever "+
			"`private_key_wo_version` or `public_key` changes, never otherwise, as an ephemeral key differs on every run; a "+
			"derived `public_key` is unknown in those plans and set at apply. A pair replaced outside Terraform shows only as "+
			"another `public_key` in the state, and raising the version overwrites it.",
		stringvalidator.LengthAtLeast(1),
	))

	resp.Schema = schema.Schema{
		MarkdownDescription: "The SSH key pair a repository's pipelines use to reach other hosts, one per repository. A " +
			"create fails when the repository has a pair, naming its import id; a pair another writer adds between that " +
			"check and the write is replaced. An API token needs the scopes `read:pipeline:bitbucket` and " +
			"`admin:pipeline:bitbucket`.",
		Version:    schemaVersion,
		Attributes: withSettings(ctx, attributes),
	}
}

func (r *pipelineSSHKeyPairResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("private_key"), path.MatchRoot("private_key_wo")),
	}
}

// ValidateConfig checks a known private key against the public key, or that it gives one.
func (r *pipelineSSHKeyPairResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config pipelineSSHKeyPairModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	privateKey := config.PrivateKey
	if privateKey.IsNull() {
		privateKey = config.PrivateKeyWO
	}

	if privateKey.IsNull() || privateKey.IsUnknown() || config.PublicKey.IsUnknown() {
		return
	}

	_, diags := publicKeyOf(privateKey.ValueString(), config.PublicKey)
	resp.Diagnostics.Append(diags...)
}

func (r *pipelineSSHKeyPairResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans a public key the configuration leaves out: derived from a plain private key, unknown
// until apply when a write-only key goes, as an ephemeral key differs at apply, and otherwise state's.
func (r *pipelineSSHKeyPairResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
	if req.Plan.Raw.IsNull() {
		return
	}

	var configured types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("public_key"), &configured)...)
	var plan pipelineSSHKeyPairModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	state, diags := stateOf[pipelineSSHKeyPairModel](ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() || !configured.IsNull() {
		return
	}

	planned, diags := plannedPublicKey(plan, state)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("public_key"), planned)...)
}

func (r *pipelineSSHKeyPairResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan pipelineSSHKeyPairModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	pair, diags := sentPair(ctx, req.Config, plan)
	resp.Diagnostics.Append(diags...)
	settings, diags := r.data.verify.overriddenBy(ctx, plan.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := r.data.withTimeout(ctx, "create", plan.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository := plan.Workspace.ValueString(), plan.Repository.ValueString()
	summary := fmt.Sprintf("Cannot create the %s", plan.name())

	// The put replaces a pair without a word, so a create first looks for one; both call again while
	// the repository does not show yet.
	held, err := callAgain(ctx, settings, plan.name(), func() (*models.PipelineSSHKeyPair, error) {
		held, err := r.data.client.Pipelines.GetSSHKeyPair(ctx, workspace, repository)
		if hasNoKeyPair(err) {
			return nil, nil
		}

		return held, err
	})
	if err != nil {
		resp.Diagnostics.Append(repositoryCallError(summary, workspace, repository, err, settings, r.data.credential))
		return
	}
	if held != nil {
		resp.Diagnostics.Append(pipelineSSHKeyPairImportID().alreadyThere(plan.name(), workspace, repository))
		return
	}

	written, err := callAgain(ctx, settings, plan.name(), func() (*models.PipelineSSHKeyPair, error) {
		return r.data.client.Pipelines.PutSSHKeyPair(ctx, workspace, repository, pair)
	})
	if err != nil {
		resp.Diagnostics.Append(repositoryCallError(summary, workspace, repository, err, settings, r.data.credential))
		return
	}

	plan.PublicKey = types.StringValue(pair.PublicKey)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(r.readBack(ctx, plan, written)...)
}

// Read takes Bitbucket's public key when it is another key than the state's, whose own text it keeps.
func (r *pipelineSSHKeyPairResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state pipelineSSHKeyPairModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository := state.Workspace.ValueString(), state.Repository.ValueString()
	held, err := r.data.client.Pipelines.GetSSHKeyPair(ctx, workspace, repository)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "SSH key pair", map[string]any{
			"workspace":  workspace,
			"repository": repository,
			"error":      err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the %s", state.name()), err, r.data.credential))
		return
	}

	if !sameKey(state.PublicKey.ValueString(), held.PublicKey) {
		state.PublicKey = types.StringValue(held.PublicKey)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update sends the pair, the private key read at apply when it is write-only.
func (r *pipelineSSHKeyPairResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan pipelineSSHKeyPairModel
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

	pair, diags := sentPair(ctx, req.Config, plan)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	written, err := r.data.client.Pipelines.PutSSHKeyPair(ctx, plan.Workspace.ValueString(), plan.Repository.ValueString(), pair)
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update the %s", plan.name()), err, r.data.credential))
		return
	}

	plan.PublicKey = types.StringValue(pair.PublicKey)
	resp.Diagnostics.Append(r.readBack(ctx, plan, written)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *pipelineSSHKeyPairResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state pipelineSSHKeyPairModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete the %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.Pipelines.DeleteSSHKeyPair(ctx, state.Workspace.ValueString(), state.Repository.ValueString())
	})...)
}

func (r *pipelineSSHKeyPairResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	pipelineSSHKeyPairImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_pipeline_ssh_key; there is no UpgradeState, as DrFaust92 has
// no type of this name.
func (r *pipelineSSHKeyPairResource) MoveState(context.Context) []resource.StateMover {
	return pipelineSSHKeyPairConversion().movers()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *pipelineSSHKeyPairResource) importForm() importID {
	return pipelineSSHKeyPairImportID()
}

// readBack reads the pair back after a write until it answers the public key sent.
func (r *pipelineSSHKeyPairResource) readBack(ctx context.Context, plan pipelineSSHKeyPairModel, written *models.PipelineSSHKeyPair) diag.Diagnostics {
	workspace, repository := plan.Workspace.ValueString(), plan.Repository.ValueString()

	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		written,
		func(ctx context.Context) (*models.PipelineSSHKeyPair, error) {
			return r.data.client.Pipelines.GetSSHKeyPair(ctx, workspace, repository)
		},
		func(pair *models.PipelineSSHKeyPair) checks {
			var c checks
			c.addString("public_key", plan.PublicKey, pair.PublicKey)

			return c
		},
	)

	return diags
}

// name names the pair in messages by its repository: "SSH key pair of acme/website".
func (m pipelineSSHKeyPairModel) name() string {
	return fmt.Sprintf("SSH key pair of %s/%s", m.Workspace.ValueString(), m.Repository.ValueString())
}

// sentPair returns the pair a write of plan sends: the plan's private key or private_key_wo from the
// configuration, with the planned public key, or, while that is unknown, one derived from the key sent.
func sentPair(ctx context.Context, config tfsdk.Config, plan pipelineSSHKeyPairModel) (models.PipelineSSHKeyPairRequest, diag.Diagnostics) {
	var diags diag.Diagnostics
	privateKey := plan.PrivateKey
	if privateKey.IsNull() {
		privateKey = privateKeyWO().value(ctx, config, &diags)
	}

	planned := plan.PublicKey
	if planned.IsUnknown() {
		planned = types.StringNull()
	}

	// A key known only now, such as an ephemeral one, gets its plan-time check here.
	publicKey, keyDiags := publicKeyOf(privateKey.ValueString(), planned)
	diags.Append(keyDiags...)

	return models.PipelineSSHKeyPairRequest{
		PrivateKey: privateKey.ValueString(),
		PublicKey:  publicKey,
	}, diags
}

// plannedPublicKey is the public key of a plan whose configuration leaves it out, after state.
func plannedPublicKey(plan pipelineSSHKeyPairModel, state *pipelineSSHKeyPairModel) (types.String, diag.Diagnostics) {
	switch {
	case plan.PrivateKey.IsUnknown():
		return types.StringUnknown(), nil
	case !plan.PrivateKey.IsNull():
		derived, diags := publicKeyOf(plan.PrivateKey.ValueString(), types.StringNull())
		if diags.HasError() {
			return types.StringUnknown(), diags
		}

		if state != nil && sameKey(state.PublicKey.ValueString(), derived) {
			return state.PublicKey, nil
		}

		return types.StringValue(derived), nil
	case state == nil || !plan.PrivateKeyWOVersion.Equal(state.PrivateKeyWOVersion):
		return types.StringUnknown(), nil
	default:
		return state.PublicKey, nil
	}
}

// publicKeyOf returns the public key that goes with privateKey: configured, once it reads as a public
// key that belongs to the private key, or else derived from it. No diagnostic holds the private key.
func publicKeyOf(privateKey string, configured types.String) (string, diag.Diagnostics) {
	var diags diag.Diagnostics

	// Bitbucket stores any text as the public key, so a given one is read whatever the private key.
	var given ssh.PublicKey
	if !configured.IsNull() {
		key, err := parsedPublicKey(configured.ValueString())
		if err != nil {
			diags.AddError(
				"Cannot read the public key",
				"public_key is not a public key in OpenSSH's authorized-keys form, such as \"ssh-ed25519 AAAA...\".",
			)

			return configured.ValueString(), diags
		}
		given = key
	}

	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	switch {
	case err != nil && given == nil:
		diags.AddError("Cannot derive the public key", unreadablePrivateKey(err))
	case err != nil:
		// A private key the provider cannot read, such as one with a passphrase, goes with the given key.
	case given == nil:
		return authorizedKey(signer.PublicKey()), diags
	case !bytes.Equal(given.Marshal(), signer.PublicKey().Marshal()):
		diags.AddError(
			"The public key does not belong to the private key",
			fmt.Sprintf("The private key's public key is %s.", authorizedKey(signer.PublicKey())),
		)
	}

	return configured.ValueString(), diags
}

// unreadablePrivateKey says why the provider cannot derive a public key, without the parser's error,
// which could quote the key.
func unreadablePrivateKey(err error) string {
	var passphrase *ssh.PassphraseMissingError
	if errors.As(err, &passphrase) {
		return "The private key has a passphrase, which the provider does not take: set public_key."
	}

	return "The provider reads RSA, ECDSA and Ed25519 private keys in PEM or OpenSSH form, and this is none of them: " +
		"set public_key."
}

// authorizedKey is key in OpenSSH's authorized-keys form, without a comment.
func authorizedKey(key ssh.PublicKey) string {
	return strings.TrimSuffix(string(ssh.MarshalAuthorizedKey(key)), "\n")
}

// sameKey reports whether two public keys in authorized-keys form are the same key, whatever their
// comments; text that is not such a key is compared as text.
func sameKey(one, other string) bool {
	oneKey, oneErr := parsedPublicKey(one)
	otherKey, otherErr := parsedPublicKey(other)
	if oneErr != nil || otherErr != nil {
		return one == other
	}

	return bytes.Equal(oneKey.Marshal(), otherKey.Marshal())
}

// hasNoKeyPair reports whether err is Bitbucket's 404 for a repository without a key pair, which a
// repository that does not show yet answers with another.
func hasNoKeyPair(err error) bool {
	var apiErr *client.APIError

	return errors.As(err, &apiErr) && apiErr.Key == noSSHKeyPair
}

// pipelineSSHKeyPairConversion converts DrFaust92's bitbucket_pipeline_ssh_key, dropping its id, which
// repeats the workspace and the repository.
func pipelineSSHKeyPairConversion() drfaust92Conversion[pipelineSSHKeyPairModel] {
	return drfaust92Conversion[pipelineSSHKeyPairModel]{
		typeName:     "bitbucket_pipeline_ssh_key",
		identifiedBy: []string{"workspace", "repository"},
		convert: func(ctx context.Context, old drfaust92State) (pipelineSSHKeyPairModel, diag.Diagnostics) {
			return pipelineSSHKeyPairModel{
				Workspace:           old.WorkspaceAt("workspace"),
				Repository:          old.StringAt("repository"),
				PrivateKey:          old.StringAt("private_key"),
				PrivateKeyWO:        types.StringNull(),
				PrivateKeyWOVersion: old.Int64At("private_key_wo_version"),
				PublicKey:           old.StringAt("public_key"),
				resourceSettings:    noSettings(ctx),
			}, nil
		},
	}
}
