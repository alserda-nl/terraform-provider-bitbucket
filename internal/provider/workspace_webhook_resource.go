package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// workspaceWebhookType is the resource's type.
const workspaceWebhookType = "bitbucket_workspace_webhook"

// workspaceWebhookModel is bitbucket_workspace_webhook's arguments and attributes.
type workspaceWebhookModel struct {
	// Workspace is the workspace the webhook belongs to.
	Workspace types.String `tfsdk:"workspace"`
	// webhookFields are the webhook's own attributes.
	webhookFields
}

func (m *workspaceWebhookModel) webhook() *webhookFields {
	return &m.webhookFields
}

func (m *workspaceWebhookModel) parents() []string {
	return []string{m.Workspace.ValueString()}
}

// newWorkspaceWebhookResource is bitbucket_workspace_webhook.
func newWorkspaceWebhookResource() resource.Resource {
	return &webhookResource[workspaceWebhookModel, *workspaceWebhookModel]{
		kind: webhookKind{
			typeName: workspaceWebhookType,
			what:     "workspace webhook",
			description: "A webhook of a workspace: Bitbucket sends a request to its URL for each of its events. The same " +
				"URL and events twice make two webhooks. An API token needs the scopes `read:webhook:bitbucket`, " +
				"`write:webhook:bitbucket` and `delete:webhook:bitbucket`.",
			events: "The events Bitbucket sends a request for, at least one, such as `repo:push`, or one only a " +
				"workspace's webhooks take: `project:updated`, `repo:created`, `repo:deleted`, `repo:imported` and " +
				"`repo:transfer`. Bitbucket refuses an event it does not know.",
			parentAttributes: map[string]schema.Attribute{
				"workspace": workspaceAttribute(),
			},
			importID: importID{
				resourceType: workspaceWebhookType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "uuid", uuid: true},
				},
			},
			create: func(ctx context.Context, c *client.Client, parents []string, webhook models.WebhookSubscriptionRequest) (*models.WebhookSubscription, error) {
				return c.Webhooks.CreateWorkspaceWebhook(ctx, parents[0], webhook)
			},
			read: func(ctx context.Context, c *client.Client, parents []string, uuid string) (*models.WebhookSubscription, error) {
				return c.Webhooks.GetWorkspaceWebhook(ctx, parents[0], uuid)
			},
			update: func(ctx context.Context, c *client.Client, parents []string, uuid string, webhook models.WebhookSubscriptionRequest) (*models.WebhookSubscription, error) {
				return c.Webhooks.UpdateWorkspaceWebhook(ctx, parents[0], uuid, webhook)
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, uuid string) error {
				return c.Webhooks.DeleteWorkspaceWebhook(ctx, parents[0], uuid)
			},
		},
		conversion: workspaceWebhookConversion(),
	}
}

// workspaceWebhookConversion converts DrFaust92's bitbucket_workspace_hook, dropping its id, which the
// UUID holds.
func workspaceWebhookConversion() drfaust92Conversion[workspaceWebhookModel] {
	return drfaust92Conversion[workspaceWebhookModel]{
		typeName:     "bitbucket_workspace_hook",
		identifiedBy: []string{"workspace", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (workspaceWebhookModel, diag.Diagnostics) {
			fields, diags := drfaust92Webhook(ctx, old)

			return workspaceWebhookModel{
				Workspace:     old.WorkspaceAt("workspace"),
				webhookFields: fields,
			}, diags
		},
	}
}
