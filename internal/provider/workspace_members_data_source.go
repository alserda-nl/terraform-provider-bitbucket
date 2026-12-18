package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

var _ datasource.DataSourceWithConfigure = (*workspaceMembersDataSource)(nil)

// memberTypes are the attribute types of an element of workspace_members.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var memberTypes = map[string]attr.Type{
	"uuid":         types.StringType,
	"account_id":   types.StringType,
	"display_name": types.StringType,
	"nickname":     types.StringType,
	"email":        types.StringType,
}

// membersFilterLimit is the most addresses emails takes, the most Bitbucket's members filter takes.
const membersFilterLimit = 90

// workspaceMembersDataSource is bitbucket_workspace_members: a workspace's members, every one or those
// with one of the configured addresses.
type workspaceMembersDataSource struct {
	// data is the provider's data: the client and the credential's name for its errors.
	data *providerData
}

// workspaceMembersModel is bitbucket_workspace_members' argument and attributes.
type workspaceMembersModel struct {
	// Workspace is the workspace whose members are read: its slug, or its UUID in braces.
	Workspace types.String `tfsdk:"workspace"`
	// Emails are the addresses whose members are read, null for every member.
	Emails types.Set `tfsdk:"emails"`
	// WorkspaceMembers is a set of objects of memberTypes, one a member.
	WorkspaceMembers types.Set `tfsdk:"workspace_members"`
	// Members is the set of the members' UUIDs.
	Members types.Set `tfsdk:"members"`
}

func newWorkspaceMembersDataSource() datasource.DataSource {
	return &workspaceMembersDataSource{}
}

func (d *workspaceMembersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace_members"
}

func (d *workspaceMembersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A workspace's members: every member, or with `emails` the members with one of those addresses. An API token needs the scope `read:workspace:bitbucket`.",
		Attributes: map[string]schema.Attribute{
			"workspace": schema.StringAttribute{
				MarkdownDescription: "The workspace's slug, as in bitbucket.org/acme, or its UUID in braces.",
				Required:            true,
				Validators:          []validator.String{lowercaseSlug{}},
			},
			"emails": schema.SetAttribute{
				MarkdownDescription: "Keeps only the members with one of these addresses, 1 to 90, in any case, and gives each its `email`. Atlassian documents this filter for workspace administrators, integrations and workspace access tokens.",
				ElementType:         types.StringType,
				Optional:            true,
				Validators: []validator.Set{
					setvalidator.SizeBetween(1, membersFilterLimit),
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"workspace_members": schema.SetNestedAttribute{
				MarkdownDescription: "The members.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"uuid": schema.StringAttribute{
							MarkdownDescription: "The account's UUID, in braces, which a branch restriction's `users` takes.",
							Computed:            true,
						},
						"account_id": schema.StringAttribute{
							MarkdownDescription: "The account's Atlassian account ID.",
							Computed:            true,
						},
						"display_name": schema.StringAttribute{
							MarkdownDescription: "The account's name as Bitbucket shows it.",
							Computed:            true,
						},
						"nickname": schema.StringAttribute{
							MarkdownDescription: "The account's nickname.",
							Computed:            true,
						},
						"email": schema.StringAttribute{
							MarkdownDescription: "The account's address as the account has it, which can differ in case from the one in `emails`; null without `emails`.",
							Computed:            true,
						},
					},
				},
			},
			"members": schema.SetAttribute{
				MarkdownDescription: "The members' UUIDs, in braces.",
				ElementType:         types.StringType,
				Computed:            true,
			},
		},
	}
}

func (d *workspaceMembersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (d *workspaceMembersDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config workspaceMembersModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	memberships, err := d.memberships(ctx, config)
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the members of workspace %s", config.Workspace.ValueString()), err, d.data.credential))
		return
	}

	var diags diag.Diagnostics
	config.WorkspaceMembers, config.Members, diags = membersOf(memberships)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, config)...)
}

// memberships lists the workspace's members: those with one of emails when the configuration has them.
func (d *workspaceMembersDataSource) memberships(ctx context.Context, config workspaceMembersModel) ([]models.WorkspaceMembership, error) {
	if config.Emails.IsNull() {
		return d.data.client.Workspaces.ListMembers(ctx, config.Workspace.ValueString())
	}

	return d.data.client.Workspaces.ListMembersByEmail(ctx, config.Workspace.ValueString(), setStrings(config.Emails))
}

// membersOf returns the workspace_members and members sets of the memberships.
func membersOf(memberships []models.WorkspaceMembership) (types.Set, types.Set, diag.Diagnostics) {
	members := make([]attr.Value, 0, len(memberships))
	uuids := make([]attr.Value, 0, len(memberships))
	for _, membership := range memberships {
		user := membership.User
		members = append(members, types.ObjectValueMust(memberTypes, map[string]attr.Value{
			"uuid":         types.StringValue(user.UUID),
			"account_id":   types.StringValue(user.AccountID),
			"display_name": types.StringValue(user.DisplayName),
			"nickname":     types.StringValue(user.Nickname),
			// Bitbucket answers an address only to a list filtered by it.
			"email": nullIfEmpty(user.Email),
		}))
		uuids = append(uuids, types.StringValue(user.UUID))
	}

	workspaceMembers, diags := types.SetValue(types.ObjectType{AttrTypes: memberTypes}, members)
	uuidSet, uuidDiags := types.SetValue(types.StringType, uuids)
	diags.Append(uuidDiags...)

	return workspaceMembers, uuidSet, diags
}
