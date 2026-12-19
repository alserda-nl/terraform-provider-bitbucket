package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

var _ datasource.DataSourceWithConfigure = (*currentUserDataSource)(nil)

// emailTypes are the attribute types of an element of bitbucket_current_user's email.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var emailTypes = map[string]attr.Type{
	"email":        types.StringType,
	"is_primary":   types.BoolType,
	"is_confirmed": types.BoolType,
}

// currentUserDataSource is bitbucket_current_user: the account the provider's credential belongs to.
type currentUserDataSource struct {
	// data is the provider's data: the client and the credential's name for its errors.
	data *providerData
}

// currentUserModel is bitbucket_current_user's attributes, with DrFaust92's names.
type currentUserModel struct {
	// UUID is the account's UUID, in braces.
	UUID types.String `tfsdk:"uuid"`
	// AccountID is the account's Atlassian account ID.
	AccountID types.String `tfsdk:"account_id"`
	// Username is the account's username, which Bitbucket answers for the credential's own account only.
	Username types.String `tfsdk:"username"`
	// DisplayName is the account's name as Bitbucket shows it.
	DisplayName types.String `tfsdk:"display_name"`
	// Nickname is the account's nickname.
	Nickname types.String `tfsdk:"nickname"`
	// Email is a set of objects of emailTypes, one an address.
	Email types.Set `tfsdk:"email"`
}

func newCurrentUserDataSource() datasource.DataSource {
	return &currentUserDataSource{}
}

func (d *currentUserDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_current_user"
}

func (d *currentUserDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The account the provider's credential belongs to, with every email address it has. An API " +
			"token needs the scope `read:user:bitbucket`.",
		Attributes: map[string]schema.Attribute{
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The account's UUID, in braces, which a branch restriction's `users` takes.",
				Computed:            true,
			},
			"account_id": accountIDDataAttribute(),
			"username": schema.StringAttribute{
				MarkdownDescription: "The account's username. Bitbucket answers it for the credential's own account only, " +
					"so `bitbucket_user` and `bitbucket_workspace_members` have none.",
				Computed: true,
			},
			"display_name": schema.StringAttribute{
				MarkdownDescription: "The account's name as Bitbucket shows it.",
				Computed:            true,
			},
			"nickname": nicknameDataAttribute(),
			"email": schema.SetNestedAttribute{
				MarkdownDescription: "Every email address of the account.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"email": schema.StringAttribute{
							MarkdownDescription: "The address.",
							Computed:            true,
						},
						"is_primary": schema.BoolAttribute{
							MarkdownDescription: "Whether it is the account's primary address.",
							Computed:            true,
						},
						"is_confirmed": schema.BoolAttribute{
							MarkdownDescription: "Whether the address is confirmed.",
							Computed:            true,
						},
					},
				},
			},
		},
	}
}

func (d *currentUserDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (d *currentUserDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	user, err := d.data.client.Users.GetCurrent(ctx)
	if err != nil {
		resp.Diagnostics.Append(callError("Cannot read the credential's account", err, d.data.credential))
		return
	}

	emails, err := d.data.client.Users.ListCurrentEmails(ctx)
	if err != nil {
		resp.Diagnostics.Append(callError("Cannot list the email addresses of the credential's account", err, d.data.credential))
		return
	}

	email, diags := emailsOf(emails)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, currentUserModel{
		UUID:        types.StringValue(user.UUID),
		AccountID:   types.StringValue(user.AccountID),
		Username:    types.StringValue(user.Username),
		DisplayName: types.StringValue(user.DisplayName),
		Nickname:    types.StringValue(user.Nickname),
		Email:       email,
	})...)
}

// emailsOf returns the email set of the listed addresses.
func emailsOf(listed []models.Email) (types.Set, diag.Diagnostics) {
	var diags diag.Diagnostics
	elements := make([]attr.Value, 0, len(listed))
	for _, email := range listed {
		element, elementDiags := types.ObjectValue(emailTypes, map[string]attr.Value{
			"email":        types.StringValue(email.Email),
			"is_primary":   types.BoolValue(email.IsPrimary),
			"is_confirmed": types.BoolValue(email.IsConfirmed),
		})
		diags.Append(elementDiags...)
		elements = append(elements, element)
	}

	email, setDiags := types.SetValue(types.ObjectType{AttrTypes: emailTypes}, elements)
	diags.Append(setDiags...)

	return email, diags
}

// accountIDDataAttribute is an account's Atlassian account ID, as a data source reads it.
func accountIDDataAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The account's Atlassian account ID.",
		Computed:            true,
	}
}

// nicknameDataAttribute is an account's nickname, as a data source reads it.
func nicknameDataAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: "The account's nickname.",
		Computed:            true,
	}
}
