package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

var (
	_ datasource.DataSourceWithConfigure      = (*userDataSource)(nil)
	_ datasource.DataSourceWithValidateConfig = (*userDataSource)(nil)
)

// userDataSource is bitbucket_user: an account, looked up by its UUID.
type userDataSource struct {
	// data is the provider's data: the client and the credential's name for its errors.
	data *providerData
}

// userModel is bitbucket_user's argument and attributes, with DrFaust92's names.
type userModel struct {
	// UUID names the account to read: its UUID, in braces and in lowercase.
	UUID types.String `tfsdk:"uuid"`
	// DisplayName is the account's name as Bitbucket shows it; a value the configuration sets does nothing.
	DisplayName types.String `tfsdk:"display_name"`
	// AccountID is the account's Atlassian account ID.
	AccountID types.String `tfsdk:"account_id"`
	// Nickname is the account's nickname.
	Nickname types.String `tfsdk:"nickname"`
}

func newUserDataSource() datasource.DataSource {
	return &userDataSource{}
}

func (d *userDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user"
}

func (d *userDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An account's names and Atlassian account ID, looked up by its UUID. Bitbucket answers no " +
			"username here, not even for the credential's own account: `bitbucket_current_user` has that one's. An API token " +
			"needs the scope `read:user:bitbucket`.",
		Attributes: map[string]schema.Attribute{
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The account's UUID, in braces and in lowercase, as Bitbucket answers it, such as a " +
					"member's `uuid` in `bitbucket_workspace_members`.",
				Required:   true,
				Validators: []validator.String{accountUUID()},
			},
			"display_name": schema.StringAttribute{
				MarkdownDescription: "The account's name as Bitbucket shows it. Setting it does nothing but warn: accepted for " +
					"configurations written for DrFaust92/bitbucket, a later major version makes it read-only.",
				Optional: true,
				Computed: true,
			},
			"account_id": accountIDDataAttribute(),
			"nickname":   nicknameDataAttribute(),
		},
	}
}

// ValidateConfig warns that a display_name the configuration sets does nothing.
func (d *userDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var displayName types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("display_name"), &displayName)...)
	if displayName.IsNull() {
		return
	}

	resp.Diagnostics.AddAttributeWarning(
		path.Root("display_name"),
		"display_name does nothing",
		"The data source reads the account's display name, whatever the configuration sets. Remove display_name: "+
			"a later major version refuses it.",
	)
}

func (d *userDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (d *userDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config userModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	uuid := config.UUID.ValueString()
	user, err := d.data.client.Users.Get(ctx, uuid)
	if errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("uuid"), "User not found", fmt.Sprintf("No Bitbucket account has the UUID %s.", uuid))
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read user %s", uuid), err, d.data.credential))
		return
	}

	config.DisplayName = types.StringValue(user.DisplayName)
	config.AccountID = types.StringValue(user.AccountID)
	config.Nickname = types.StringValue(user.Nickname)
	resp.Diagnostics.Append(resp.State.Set(ctx, config)...)
}
