package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

var _ datasource.DataSourceWithConfigure = (*webhookEventsDataSource)(nil)

// webhookEventTypes are the attribute types of an element of events.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var webhookEventTypes = map[string]attr.Type{
	"event":       types.StringType,
	"category":    types.StringType,
	"label":       types.StringType,
	"description": types.StringType,
}

// webhookEventsDataSource is bitbucket_webhook_events: the events a repository's or a workspace's
// webhooks can send a request for.
type webhookEventsDataSource struct {
	// data is the provider's data: the client and the credential's name for its errors.
	data *providerData
}

// webhookEventsModel is bitbucket_webhook_events' argument and attribute.
type webhookEventsModel struct {
	// SubjectType is repository or workspace.
	SubjectType types.String `tfsdk:"subject_type"`
	// Events is a set of objects of webhookEventTypes, one an event.
	Events types.Set `tfsdk:"events"`
}

func newWebhookEventsDataSource() datasource.DataSource {
	return &webhookEventsDataSource{}
}

func (d *webhookEventsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhook_events"
}

func (d *webhookEventsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The events a repository's or a workspace's webhooks can send a request for, as Bitbucket " +
			"lists them. Bitbucket refuses this list to an API token, so the provider asks for it without a credential, " +
			"and a provider block without one reads it too.",
		Attributes: map[string]schema.Attribute{
			"subject_type": schema.StringAttribute{
				MarkdownDescription: "`repository` for the events of `bitbucket_webhook`, `workspace` for those of " +
					"`bitbucket_workspace_webhook`.",
				Required:   true,
				Validators: []validator.String{stringvalidator.OneOf("repository", "workspace")},
			},
			"events": schema.SetNestedAttribute{
				MarkdownDescription: "The events.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"event": schema.StringAttribute{
							MarkdownDescription: "The event's name in a webhook's `events`, such as `repo:push`.",
							Computed:            true,
						},
						"category": schema.StringAttribute{
							MarkdownDescription: "The group Bitbucket puts the event in, such as `Repository`.",
							Computed:            true,
						},
						"label": schema.StringAttribute{
							MarkdownDescription: "The event's name as Bitbucket shows it, such as `Push`.",
							Computed:            true,
						},
						"description": schema.StringAttribute{
							MarkdownDescription: "What the event is, in Bitbucket's words.",
							Computed:            true,
						},
					},
				},
			},
		},
	}
}

// Configure takes the provider's data with or without a credential, as the list goes without one.
func (d *webhookEventsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerDataOf(req.ProviderData, &resp.Diagnostics)
}

func (d *webhookEventsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config webhookEventsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	listed, err := d.data.client.Webhooks.ListWebhookEvents(ctx, config.SubjectType.ValueString())
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot list the webhook events of a %s", config.SubjectType.ValueString()), err, d.data.credential))
		return
	}

	var diags diag.Diagnostics
	config.Events, diags = webhookEventsOf(listed)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, config)...)
}

// webhookEventsOf returns the events set of the listed events.
func webhookEventsOf(listed []models.WebhookEvent) (types.Set, diag.Diagnostics) {
	var diags diag.Diagnostics
	elements := make([]attr.Value, 0, len(listed))
	for _, event := range listed {
		element, elementDiags := types.ObjectValue(webhookEventTypes, map[string]attr.Value{
			"event":       types.StringValue(event.Event),
			"category":    types.StringValue(event.Category),
			"label":       types.StringValue(event.Label),
			"description": types.StringValue(event.Description),
		})
		diags.Append(elementDiags...)
		elements = append(elements, element)
	}

	events, setDiags := types.SetValue(types.ObjectType{AttrTypes: webhookEventTypes}, elements)
	diags.Append(setDiags...)

	return events, diags
}
