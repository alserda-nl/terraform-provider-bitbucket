package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

var _ datasource.DataSourceWithConfigure = (*groupsDataSource)(nil)

// listedGroupTypes are the attribute types of an element of groups.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var listedGroupTypes = map[string]attr.Type{
	"slug":                      types.StringType,
	"name":                      types.StringType,
	"permission":                types.StringType,
	"auto_add":                  types.BoolType,
	"email_forwarding_disabled": types.BoolType,
	"members":                   types.SetType{ElemType: types.ObjectType{AttrTypes: groupMemberTypes}},
}

// groupMemberTypes are the attribute types of an element of a group's members.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var groupMemberTypes = map[string]attr.Type{
	"uuid":         types.StringType,
	"account_id":   types.StringType,
	"display_name": types.StringType,
	"nickname":     types.StringType,
}

// groupsDataSource is bitbucket_groups: a workspace's groups, each with its members.
type groupsDataSource struct {
	// data is the provider's data: the client and the credential's name for its errors.
	data *providerData
}

// groupsModel is bitbucket_groups' argument and attribute.
type groupsModel struct {
	// Workspace is the workspace whose groups are read: its slug, or its UUID in braces.
	Workspace types.String `tfsdk:"workspace"`
	// Groups is a set of objects of listedGroupTypes, one a group.
	Groups types.Set `tfsdk:"groups"`
}

func newGroupsDataSource() datasource.DataSource {
	return &groupsDataSource{}
}

func (d *groupsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_groups"
}

func (d *groupsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A workspace's groups, each with its members, also those no resource manages. It reads " +
			"Bitbucket's 1.0 API, where an API token needs the scope `admin:workspace:bitbucket` to list groups.",
		Attributes: map[string]schema.Attribute{
			"workspace": workspaceDataAttribute(),
			"groups": schema.SetNestedAttribute{
				MarkdownDescription: "The groups.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"slug": schema.StringAttribute{
							MarkdownDescription: "The group's slug, which `bitbucket_group_membership` and the group permission resources take.",
							Computed:            true,
						},
						"name": schema.StringAttribute{
							MarkdownDescription: "The group's name.",
							Computed:            true,
						},
						"permission": schema.StringAttribute{
							MarkdownDescription: "The group's default access to new repositories: `read`, `write` or `admin`, null for none.",
							Computed:            true,
						},
						"auto_add": schema.BoolAttribute{
							MarkdownDescription: "The group's `auto_add` setting, as Bitbucket answers it.",
							Computed:            true,
						},
						"email_forwarding_disabled": schema.BoolAttribute{
							MarkdownDescription: "Whether the group turns email forwarding to its members off.",
							Computed:            true,
						},
						"members": schema.SetNestedAttribute{
							MarkdownDescription: "The group's members.",
							Computed:            true,
							NestedObject: schema.NestedAttributeObject{
								Attributes: map[string]schema.Attribute{
									"uuid": schema.StringAttribute{
										MarkdownDescription: "The account's UUID, in braces, which `bitbucket_group_membership` takes.",
										Computed:            true,
									},
									"account_id":   accountIDDataAttribute(),
									"display_name": displayNameDataAttribute(),
									"nickname":     nicknameDataAttribute(),
								},
							},
						},
					},
				},
			},
		},
	}
}

func (d *groupsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (d *groupsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config groupsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	config.Workspace = d.data.workspaceOr(config.Workspace, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	listed, err := d.data.client.Groups.List(ctx, config.Workspace.ValueString())
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot list the groups of workspace %s", config.Workspace.ValueString()), err, d.data.credential))
		return
	}

	var diags diag.Diagnostics
	config.Groups, diags = groupsOf(listed)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, config)...)
}

// groupsOf returns the groups set of the listed groups.
func groupsOf(listed []models.GroupV1) (types.Set, diag.Diagnostics) {
	var diags diag.Diagnostics
	groups, groupDiags := objectSet(listedGroupTypes, listed, func(group models.GroupV1) map[string]attr.Value {
		members, memberDiags := groupMembersOf(group.Members)
		diags.Append(memberDiags...)

		return map[string]attr.Value{
			"slug":                      types.StringValue(group.Slug),
			"name":                      types.StringValue(group.Name),
			"permission":                types.StringPointerValue(group.Permission),
			"auto_add":                  types.BoolValue(group.AutoAdd),
			"email_forwarding_disabled": types.BoolValue(forwardingDisabled(&group)),
			"members":                   members,
		}
	})
	diags.Append(groupDiags...)

	return groups, diags
}

// groupMembersOf returns the members set of a listed group's members.
func groupMembersOf(accounts []models.AccountV1) (types.Set, diag.Diagnostics) {
	return objectSet(groupMemberTypes, accounts, func(account models.AccountV1) map[string]attr.Value {
		return map[string]attr.Value{
			"uuid":         types.StringValue(account.UUID),
			"account_id":   types.StringValue(account.AccountID),
			"display_name": types.StringValue(account.DisplayName),
			"nickname":     types.StringValue(account.Nickname),
		}
	})
}
