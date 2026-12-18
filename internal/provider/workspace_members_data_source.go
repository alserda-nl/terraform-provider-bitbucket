package provider

import (
	"context"
	"fmt"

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
}

// workspaceMembersDataSource is bitbucket_workspace_members: every member of a workspace.
type workspaceMembersDataSource struct {
	// data is the provider's data: the client and the credential's name for its errors.
	data *providerData
}

// workspaceMembersModel is bitbucket_workspace_members' argument and attributes.
type workspaceMembersModel struct {
	// Workspace is the workspace whose members are read: its slug, or its UUID in braces.
	Workspace types.String `tfsdk:"workspace"`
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
		MarkdownDescription: "Every member of a workspace. An API token needs the scope `read:workspace:bitbucket`.",
		Attributes: map[string]schema.Attribute{
			"workspace": schema.StringAttribute{
				MarkdownDescription: "The workspace's slug, as in bitbucket.org/acme, or its UUID in braces.",
				Required:            true,
				Validators:          []validator.String{lowercaseSlug{}},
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

	memberships, err := d.data.client.Workspaces.ListMembers(ctx, config.Workspace.ValueString())
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the members of workspace %s", config.Workspace.ValueString()), err, d.data.credential))
		return
	}

	var diags diag.Diagnostics
	config.WorkspaceMembers, config.Members, diags = membersOf(memberships)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, config)...)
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
		}))
		uuids = append(uuids, types.StringValue(user.UUID))
	}

	workspaceMembers, diags := types.SetValue(types.ObjectType{AttrTypes: memberTypes}, members)
	uuidSet, uuidDiags := types.SetValue(types.StringType, uuids)
	diags.Append(uuidDiags...)

	return workspaceMembers, uuidSet, diags
}
