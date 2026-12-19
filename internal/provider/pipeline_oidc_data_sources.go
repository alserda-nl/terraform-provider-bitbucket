package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSourceWithConfigure = (*pipelineOIDCConfigDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*pipelineOIDCKeysDataSource)(nil)
)

// withoutCredentialNote says why the OpenID Connect data sources read without the provider's credential.
const withoutCredentialNote = "Bitbucket refuses it to an API token and answers it without a credential, so the provider " +
	"asks for it without one, and a provider block without a credential reads it too."

// pipelineOIDCConfigDataSource is bitbucket_pipeline_oidc_config: the OpenID Connect discovery document
// of a workspace's Pipelines.
type pipelineOIDCConfigDataSource struct {
	// data is the provider's data: the client and the credential's name for its errors.
	data *providerData
}

// pipelineOIDCConfigModel is bitbucket_pipeline_oidc_config's argument and attributes.
type pipelineOIDCConfigModel struct {
	// Workspace names the workspace: its slug, or its UUID in braces.
	Workspace types.String `tfsdk:"workspace"`
	// OIDCConfig is the discovery document as Bitbucket answers it, as JSON.
	OIDCConfig types.String `tfsdk:"oidc_config"`
	// Issuer is the document's issuer, which names the workspace by its slug.
	Issuer types.String `tfsdk:"issuer"`
	// JWKSURI is the address of the provider's signing keys.
	JWKSURI types.String `tfsdk:"jwks_uri"`
}

// pipelineOIDCKeysDataSource is bitbucket_pipeline_oidc_config_keys: the keys that sign the OpenID
// Connect tokens of a workspace's Pipelines.
type pipelineOIDCKeysDataSource struct {
	// data is the provider's data: the client and the credential's name for its errors.
	data *providerData
}

// pipelineOIDCKeysModel is bitbucket_pipeline_oidc_config_keys' argument and attribute.
type pipelineOIDCKeysModel struct {
	// Workspace names the workspace: its slug, or its UUID in braces.
	Workspace types.String `tfsdk:"workspace"`
	// Keys is the key set as Bitbucket answers it, as JSON.
	Keys types.String `tfsdk:"keys"`
}

func newPipelineOIDCConfigDataSource() datasource.DataSource {
	return &pipelineOIDCConfigDataSource{}
}

func newPipelineOIDCKeysDataSource() datasource.DataSource {
	return &pipelineOIDCKeysDataSource{}
}

func (d *pipelineOIDCConfigDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pipeline_oidc_config"
}

func (d *pipelineOIDCKeysDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pipeline_oidc_config_keys"
}

func (d *pipelineOIDCConfigDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: fmt.Sprintf("The OpenID Connect discovery document of a workspace's Pipelines, which a cloud "+
			"provider's trust setup takes for the tokens Bitbucket gives pipeline steps. %s", withoutCredentialNote),
		Attributes: map[string]schema.Attribute{
			"workspace": oidcWorkspaceAttribute(),
			"oidc_config": schema.StringAttribute{
				MarkdownDescription: "The document as Bitbucket answers it, as JSON, for `jsondecode`.",
				Computed:            true,
			},
			"issuer": schema.StringAttribute{
				MarkdownDescription: "The document's issuer. It names the workspace by its slug, also when `workspace` gives " +
					"the UUID, and the workspace's administrators can change the slug.",
				Computed: true,
			},
			"jwks_uri": schema.StringAttribute{
				MarkdownDescription: "The address of the keys that sign the tokens, which `bitbucket_pipeline_oidc_config_keys` reads.",
				Computed:            true,
			},
		},
	}
}

func (d *pipelineOIDCKeysDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: fmt.Sprintf("The key set that signs the OpenID Connect tokens of a workspace's Pipelines: its "+
			"public keys, as a JSON Web Key Set. %s", withoutCredentialNote),
		Attributes: map[string]schema.Attribute{
			"workspace": oidcWorkspaceAttribute(),
			"keys": schema.StringAttribute{
				MarkdownDescription: "The key set as Bitbucket answers it, as JSON, for `jsondecode`. Public keys anyone can read, " +
					"so not sensitive: an output that marks them `sensitive`, as configurations written for DrFaust92/bitbucket " +
					"do, keeps working.",
				Computed: true,
			},
		},
	}
}

// oidcWorkspaceAttribute is the workspace whose OpenID Connect provider a data source reads.
func oidcWorkspaceAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The workspace's slug, as in bitbucket.org/acme, or its UUID in braces.",
		Required:            true,
		Validators:          []validator.String{lowercaseSlug{}},
	}
}

// Configure takes the provider's data with or without a credential, as the call goes without one.
func (d *pipelineOIDCConfigDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerDataOf(req.ProviderData, &resp.Diagnostics)
}

// Configure takes the provider's data with or without a credential, as the call goes without one.
func (d *pipelineOIDCKeysDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerDataOf(req.ProviderData, &resp.Diagnostics)
}

func (d *pipelineOIDCConfigDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config pipelineOIDCConfigModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace := config.Workspace.ValueString()
	configuration, err := d.data.client.Pipelines.GetOIDCConfiguration(ctx, workspace)
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the OpenID Connect configuration of workspace %s", workspace), err, d.data.credential))
		return
	}

	config.OIDCConfig = types.StringValue(string(configuration.Raw))
	config.Issuer = types.StringValue(configuration.Issuer)
	config.JWKSURI = types.StringValue(configuration.JWKSURI)
	resp.Diagnostics.Append(resp.State.Set(ctx, config)...)
}

func (d *pipelineOIDCKeysDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config pipelineOIDCKeysModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace := config.Workspace.ValueString()
	keys, err := d.data.client.Pipelines.GetOIDCKeys(ctx, workspace)
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the OpenID Connect keys of workspace %s", workspace), err, d.data.credential))
		return
	}

	config.Keys = types.StringValue(string(keys.Raw))
	resp.Diagnostics.Append(resp.State.Set(ctx, config)...)
}
