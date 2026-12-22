package provider

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/ssh"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// pipelineSSHKnownHostType is the resource's type, the same as DrFaust92's.
const pipelineSSHKnownHostType = "bitbucket_pipeline_ssh_known_host"

// hostsBitbucketConfigures are the hosts Bitbucket refuses as known hosts, as it configures them itself.
//
//nolint:gochecknoglobals // a fixed table of Bitbucket's
var hostsBitbucketConfigures = []string{"bitbucket.org", "github.com"}

// The names of a known host's fingerprint attributes, in public_key, which DrFaust92's block has too.
const (
	md5FingerprintAttribute    = "md5_fingerprint"
	sha256FingerprintAttribute = "sha256_fingerprint"
)

// knownHostKeyTypes are the attribute types of a known host's public key.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var knownHostKeyTypes = map[string]attr.Type{
	"key_type":                 types.StringType,
	"key":                      types.StringType,
	md5FingerprintAttribute:    types.StringType,
	sha256FingerprintAttribute: types.StringType,
}

// pipelineSSHKnownHostModel is bitbucket_pipeline_ssh_known_host's arguments and attributes.
type pipelineSSHKnownHostModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository whose pipelines know the host.
	Repository types.String `tfsdk:"repository"`
	// Hostname is the host's name, as a pipeline's known_hosts file holds it.
	Hostname types.String `tfsdk:"hostname"`
	// PublicKey is the host's public key and its fingerprints: an object of knownHostKeyTypes.
	PublicKey types.Object `tfsdk:"public_key"`
	// UUID is the known host's UUID, in braces, by which the provider addresses it.
	UUID types.String `tfsdk:"uuid"`
	// resourceSettings are the known host's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithValidateConfig
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*pipelineSSHKnownHostResource)(nil)

// pipelineSSHKnownHostResource is bitbucket_pipeline_ssh_known_host.
type pipelineSSHKnownHostResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newPipelineSSHKnownHostResource is bitbucket_pipeline_ssh_known_host.
func newPipelineSSHKnownHostResource() resource.Resource {
	return &pipelineSSHKnownHostResource{}
}

// pipelineSSHKnownHostImportID is the known host's import id, DrFaust92's form too.
func pipelineSSHKnownHostImportID() importID {
	return importID{
		resourceType: pipelineSSHKnownHostType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			{attribute: "uuid", uuid: true},
		},
	}
}

func (r *pipelineSSHKnownHostResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = pipelineSSHKnownHostType
}

func (r *pipelineSSHKnownHostResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A host a repository's pipelines know, with its public key, for the known_hosts file of their " +
			"SSH connections. Bitbucket takes the same host and key twice, so a create never finds one that exists. An API " +
			"token needs the scopes `read:pipeline:bitbucket` and `admin:pipeline:bitbucket`.",
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace":  workspaceAttribute(),
			"repository": repositoryAttribute(),
			"hostname": schema.StringAttribute{
				MarkdownDescription: "The host's name, as a known_hosts file holds it, such as `git.example.com` or " +
					"`[git.example.com]:2222`. Not `bitbucket.org` or `github.com`, in any case and with or without a dot at the " +
					"end, which Bitbucket configures itself. Changing it changes the known host in place.",
				Required:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1), notConfiguredByBitbucket{}},
			},
			"public_key": schema.SingleNestedAttribute{
				MarkdownDescription: "The host's public key. Changing it changes the known host in place. Bitbucket refuses " +
					"its own keys and GitHub's.",
				Required: true,
				Attributes: map[string]schema.Attribute{
					"key_type": schema.StringAttribute{
						MarkdownDescription: "The key's type, which must be the one the key holds, such as `ssh-ed25519` or " +
							"`ecdsa-sha2-nistp256`.",
						Required: true,
					},
					"key": schema.StringAttribute{
						MarkdownDescription: "The key's base64 alone, without its type or a comment: the second word of an " +
							"OpenSSH public key.",
						Required: true,
					},
					md5FingerprintAttribute: schema.StringAttribute{
						MarkdownDescription: "The key's MD5 fingerprint, as Bitbucket answers it: `md5:` and hexadecimal pairs.",
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
					},
					sha256FingerprintAttribute: schema.StringAttribute{
						MarkdownDescription: "The key's SHA-256 fingerprint, as Bitbucket answers it: `SHA256:` and base64.",
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
					},
				},
			},
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The known host's UUID, in braces, which its import id ends in.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		}),
	}
}

// ValidateConfig refuses a key that is not base64, as Bitbucket does, and one that is no SSH public
// key or not of key_type, which Bitbucket takes and a pipeline's SSH does not.
func (r *pipelineSSHKnownHostResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config pipelineSSHKnownHostModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.PublicKey.IsNull() || config.PublicKey.IsUnknown() {
		return
	}

	attributes := config.PublicKey.Attributes()
	key, _ := attributes["key"].(types.String)
	keyType, _ := attributes["key_type"].(types.String)
	if key.IsNull() || key.IsUnknown() {
		return
	}

	keyPath := path.Root("public_key").AtName("key")
	blob, err := base64.StdEncoding.DecodeString(key.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(keyPath, "Invalid public key",
			"public_key.key is not base64; it is the key's base64 alone, the second word of an OpenSSH public key, without "+
				"its type or a comment.")
		return
	}

	public, err := ssh.ParsePublicKey(blob)
	if err != nil {
		resp.Diagnostics.AddAttributeError(keyPath, "Invalid public key", fmt.Sprintf("public_key.key holds no SSH public key: %s.", err))
		return
	}

	if !keyType.IsNull() && !keyType.IsUnknown() && keyType.ValueString() != public.Type() {
		resp.Diagnostics.AddAttributeError(path.Root("public_key").AtName("key_type"), "Invalid key type", fmt.Sprintf(
			"public_key.key_type is %s, but the key is a %s key, which a pipeline's known_hosts file must name; Bitbucket "+
				"does not check it.", keyType.ValueString(), public.Type(),
		))
	}
}

func (r *pipelineSSHKnownHostResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the fingerprints of a new key as unknown, as Bitbucket answers them.
func (r *pipelineSSHKnownHostResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state pipelineSSHKnownHostModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	planned, stated := knownHostKeyOf(plan.PublicKey), knownHostKeyOf(state.PublicKey)
	if plan.PublicKey.IsUnknown() || planned.Key != stated.Key {
		for _, name := range []string{md5FingerprintAttribute, sha256FingerprintAttribute} {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("public_key").AtName(name), types.StringUnknown())...)
		}
	}
}

func (r *pipelineSSHKnownHostResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan pipelineSSHKnownHostModel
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

	// The create goes out again while it answers 404, as a repository can straight after its create.
	created, err := callAgain(ctx, settings, plan.name(), func() (*models.PipelineKnownHost, error) {
		return r.data.client.Pipelines.CreateKnownHost(ctx, workspace, repository, plan.request())
	})
	if err != nil {
		resp.Diagnostics.Append(repositoryCallError(fmt.Sprintf("Cannot add the %s", plan.name()), workspace, repository, err, settings, r.data.credential))
		return
	}

	plan.UUID = types.StringValue(created.UUID)
	plan.PublicKey = knownHostKeyObject(created.PublicKey)
	resp.Diagnostics.Append(r.readBack(ctx, plan, created)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *pipelineSSHKnownHostResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state pipelineSSHKnownHostModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository, uuid := state.Workspace.ValueString(), state.Repository.ValueString(), state.UUID.ValueString()
	host, err := r.data.client.Pipelines.GetKnownHost(ctx, workspace, repository, uuid)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "known host", map[string]any{
			"workspace":  workspace,
			"repository": repository,
			"uuid":       uuid,
			"error":      err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read known host %s", uuid), err, r.data.credential))
		return
	}

	state.Hostname = types.StringValue(host.Hostname)
	state.PublicKey = knownHostKeyObject(host.PublicKey)
	state.UUID = types.StringValue(host.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update sends the hostname and the key, which Bitbucket both changes in place.
func (r *pipelineSSHKnownHostResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan pipelineSSHKnownHostModel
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

	ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.data.client.Pipelines.UpdateKnownHost(ctx, plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.UUID.ValueString(), plan.request())
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update the %s", plan.name()), err, r.data.credential))
		return
	}

	plan.PublicKey = knownHostKeyObject(updated.PublicKey)
	resp.Diagnostics.Append(r.readBack(ctx, plan, updated)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *pipelineSSHKnownHostResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state pipelineSSHKnownHostModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete the %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.Pipelines.DeleteKnownHost(ctx, state.Workspace.ValueString(), state.Repository.ValueString(), state.UUID.ValueString())
	})...)
}

func (r *pipelineSSHKnownHostResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	pipelineSSHKnownHostImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_pipeline_ssh_known_host through a moved block.
func (r *pipelineSSHKnownHostResource) MoveState(context.Context) []resource.StateMover {
	return pipelineSSHKnownHostConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_pipeline_ssh_known_host after a provider switch.
func (r *pipelineSSHKnownHostResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return pipelineSSHKnownHostConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *pipelineSSHKnownHostResource) importForm() importID {
	return pipelineSSHKnownHostImportID()
}

// readBack reads the known host back after a write until it holds what was sent.
func (r *pipelineSSHKnownHostResource) readBack(ctx context.Context, plan pipelineSSHKnownHostModel, written *models.PipelineKnownHost) diag.Diagnostics {
	workspace, repository, uuid := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.UUID.ValueString()
	sent := plan.request()

	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		written,
		func(ctx context.Context) (*models.PipelineKnownHost, error) {
			return r.data.client.Pipelines.GetKnownHost(ctx, workspace, repository, uuid)
		},
		func(host *models.PipelineKnownHost) checks {
			var c checks
			c.addString("hostname", plan.Hostname, host.Hostname)
			c.addString("public_key.key_type", types.StringValue(sent.PublicKey.KeyType), host.PublicKey.KeyType)
			c.addString("public_key.key", types.StringValue(sent.PublicKey.Key), host.PublicKey.Key)

			return c
		},
	)

	return diags
}

// request returns the known host a write sends.
func (m pipelineSSHKnownHostModel) request() models.PipelineKnownHostRequest {
	return models.PipelineKnownHostRequest{
		Hostname:  m.Hostname.ValueString(),
		PublicKey: knownHostKeyOf(m.PublicKey),
	}
}

// name names the known host in messages by its hostname: "known host git.example.com".
func (m pipelineSSHKnownHostModel) name() string {
	return fmt.Sprintf("known host %s", m.Hostname.ValueString())
}

// knownHostKeyOf returns the key a write sends, from the public_key object.
func knownHostKeyOf(publicKey types.Object) models.PipelineSSHPublicKeyRequest {
	attributes := publicKey.Attributes()

	return models.PipelineSSHPublicKeyRequest{
		Key:     stringAttribute(attributes, "key"),
		KeyType: stringAttribute(attributes, "key_type"),
	}
}

// knownHostKeyObject returns the public_key object of Bitbucket's answer.
func knownHostKeyObject(publicKey models.PipelineSSHPublicKey) types.Object {
	return types.ObjectValueMust(knownHostKeyTypes, map[string]attr.Value{
		"key_type":                 types.StringValue(publicKey.KeyType),
		"key":                      types.StringValue(publicKey.Key),
		md5FingerprintAttribute:    types.StringValue(publicKey.MD5Fingerprint),
		sha256FingerprintAttribute: types.StringValue(publicKey.SHA256Fingerprint),
	})
}

// notConfiguredByBitbucket refuses a host Bitbucket configures itself, in any case and with or without
// a dot at the end: Bitbucket refuses the exact name, but stores it otherwise written beside its own.
type notConfiguredByBitbucket struct{}

func (notConfiguredByBitbucket) Description(context.Context) string {
	return fmt.Sprintf("not %s", orList(hostsBitbucketConfigures))
}

func (v notConfiguredByBitbucket) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (notConfiguredByBitbucket) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	hostname := strings.TrimSuffix(strings.ToLower(req.ConfigValue.ValueString()), ".")
	for _, configured := range hostsBitbucketConfigures {
		if hostname == configured {
			resp.Diagnostics.AddAttributeError(req.Path, "Host configured by Bitbucket", fmt.Sprintf(
				"%s is %q; Bitbucket configures %s for every pipeline itself, and refuses it as a known host.",
				req.Path, req.ConfigValue.ValueString(), configured,
			))
		}
	}
}

// pipelineSSHKnownHostConversion converts DrFaust92's bitbucket_pipeline_ssh_known_host: its public_key
// block becomes the object, and its id, which repeats the workspace, repository and UUID, is dropped.
func pipelineSSHKnownHostConversion() drfaust92Conversion[pipelineSSHKnownHostModel] {
	return drfaust92Conversion[pipelineSSHKnownHostModel]{
		typeName:     pipelineSSHKnownHostType,
		identifiedBy: []string{"workspace", "repository", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (pipelineSSHKnownHostModel, diag.Diagnostics) {
			publicKey := types.ObjectNull(knownHostKeyTypes)
			if block := old.BlockAt("public_key"); block != nil {
				publicKey = types.ObjectValueMust(knownHostKeyTypes, map[string]attr.Value{
					"key_type":                 block.StringAt("key_type"),
					"key":                      block.StringAt("key"),
					md5FingerprintAttribute:    block.StringAt(md5FingerprintAttribute),
					sha256FingerprintAttribute: block.StringAt(sha256FingerprintAttribute),
				})
			}

			return pipelineSSHKnownHostModel{
				Workspace:        old.WorkspaceAt("workspace"),
				Repository:       old.StringAt("repository"),
				Hostname:         old.StringAt("hostname"),
				PublicKey:        publicKey,
				UUID:             old.StringAt("uuid"),
				resourceSettings: noSettings(ctx),
			}, nil
		},
	}
}
