package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

var _ datasource.DataSourceWithConfigure = (*workspaceDataSource)(nil)

// workspaceReader holds the client calls bitbucket_workspace makes.
type workspaceReader interface {
	Get(ctx context.Context, workspace string) (*models.Workspace, error)
}

// workspaceDataSource is bitbucket_workspace: a workspace's details, read by its slug or its UUID.
type workspaceDataSource struct {
	// workspaces reads the workspace, set once the provider is configured.
	workspaces workspaceReader
	// credential says which credential the provider took, for an error that Bitbucket refused it.
	credential string
}

// workspaceModel is bitbucket_workspace's argument and attributes, with DrFaust92's names.
type workspaceModel struct {
	// Workspace names the workspace to read: its slug in capitals or lowercase, or its UUID in braces.
	Workspace types.String `tfsdk:"workspace"`
	// ID is the workspace's UUID, in braces.
	ID types.String `tfsdk:"id"`
	// Slug is the workspace's slug, in lowercase, as in bitbucket.org/acme.
	Slug types.String `tfsdk:"slug"`
	// Name is the workspace's name as Bitbucket shows it, which need not be its slug.
	Name types.String `tfsdk:"name"`
	// IsPrivate is true for a private workspace.
	IsPrivate types.Bool `tfsdk:"is_private"`
	// ForkingMode says where the workspace's repositories may be forked to.
	ForkingMode types.String `tfsdk:"forking_mode"`
	// IsPrivacyEnforced is true when the workspace allows no public content.
	IsPrivacyEnforced types.Bool `tfsdk:"is_privacy_enforced"`
	// IsPersonal is true for a workspace that belongs to one user.
	IsPersonal types.Bool `tfsdk:"is_personal"`
	// EnforcedSignedCommits is true when the workspace enforces signed commits, which only Premium turns on.
	EnforcedSignedCommits types.Bool `tfsdk:"enforced_signed_commits"`
}

func newWorkspaceDataSource() datasource.DataSource {
	return &workspaceDataSource{}
}

func (d *workspaceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace"
}

func (d *workspaceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A workspace's details. Bitbucket finds a workspace by its slug in capitals or lowercase, or by its UUID. " +
			"An API token needs the scope `read:workspace:bitbucket`.",
		Attributes: map[string]schema.Attribute{
			"workspace": schema.StringAttribute{
				MarkdownDescription: "The workspace to read: its slug, such as `acme`, or its UUID in braces.",
				Required:            true,
			},
			"id": schema.StringAttribute{
				MarkdownDescription: "The workspace's UUID, in braces.",
				Computed:            true,
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "The workspace's slug, in lowercase, also when `workspace` names it in capitals.",
				Computed:            true,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The workspace's name as Bitbucket shows it, which need not be its slug.",
				Computed:            true,
			},
			"is_private": schema.BoolAttribute{
				MarkdownDescription: "Whether the workspace is private.",
				Computed:            true,
			},
			"forking_mode": schema.StringAttribute{
				MarkdownDescription: "Where the workspace's repositories may be forked to, as Bitbucket documents the values: " +
					"`allow_forks`, anywhere, or `internal_only`, forks of private repositories kept in the workspace and private.",
				Computed: true,
			},
			"is_privacy_enforced": schema.BoolAttribute{
				MarkdownDescription: "Whether the workspace allows no public content, such as a public repository.",
				Computed:            true,
			},
			"is_personal": schema.BoolAttribute{
				MarkdownDescription: "Whether the workspace belongs to one user.",
				Computed:            true,
			},
			"enforced_signed_commits": schema.BoolAttribute{
				MarkdownDescription: "Whether the workspace enforces signed commits, a setting only a Premium plan can turn on.",
				Computed:            true,
			},
		},
	}
}

func (d *workspaceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if data := withCredential(req.ProviderData, &resp.Diagnostics); data != nil {
		d.workspaces = data.client.Workspaces
		d.credential = data.credential
	}
}

func (d *workspaceDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config workspaceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, err := d.workspaces.Get(ctx, config.Workspace.ValueString())
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read workspace %q", config.Workspace.ValueString()), err, d.credential))
		return
	}

	config.ID = types.StringValue(workspace.UUID)
	config.Slug = types.StringValue(workspace.Slug)
	config.Name = types.StringValue(workspace.Name)
	config.IsPrivate = types.BoolValue(workspace.IsPrivate)
	config.ForkingMode = types.StringValue(workspace.ForkingMode)
	config.IsPrivacyEnforced = types.BoolValue(workspace.IsPrivacyEnforced)
	config.IsPersonal = types.BoolValue(workspace.IsPersonal)
	config.EnforcedSignedCommits = types.BoolValue(workspace.EnforcedSignedCommits)
	resp.Diagnostics.Append(resp.State.Set(ctx, config)...)
}
