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

// webhookType is the resource's type.
const webhookType = "bitbucket_webhook"

// repositoryWebhookModel is bitbucket_webhook's arguments and attributes.
type repositoryWebhookModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the webhook belongs to.
	Repository types.String `tfsdk:"repository"`
	// webhookFields are the webhook's own attributes.
	webhookFields
}

func (m *repositoryWebhookModel) webhook() *webhookFields {
	return &m.webhookFields
}

func (m *repositoryWebhookModel) parents() []string {
	return []string{m.Workspace.ValueString(), m.Repository.ValueString()}
}

// newWebhookResource is bitbucket_webhook.
func newWebhookResource() resource.Resource {
	return &webhookResource[repositoryWebhookModel, *repositoryWebhookModel]{
		kind: webhookKind{
			typeName: webhookType,
			what:     "webhook",
			description: "A webhook of one repository: Bitbucket sends a request to its URL for each of its events. " +
				"The same URL and events twice make two webhooks. An API token needs the scopes `read:webhook:bitbucket`, " +
				"`write:webhook:bitbucket` and `delete:webhook:bitbucket`.",
			events: "The events Bitbucket sends a request for, at least one, such as `repo:push`. Bitbucket refuses an " +
				"event it does not know, and one only a workspace's webhooks take, such as `repo:created`.",
			parentAttributes: map[string]schema.Attribute{
				"workspace":  workspaceAttribute(),
				"repository": repositoryAttribute(),
			},
			importID: importID{
				resourceType: webhookType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "repository"},
					{attribute: "uuid", uuid: true},
				},
			},
			waitsForParent: true,
			create: func(ctx context.Context, c *client.Client, parents []string, webhook models.WebhookSubscriptionRequest) (*models.WebhookSubscription, error) {
				return c.Webhooks.CreateRepositoryWebhook(ctx, parents[0], parents[1], webhook)
			},
			read: func(ctx context.Context, c *client.Client, parents []string, uuid string) (*models.WebhookSubscription, error) {
				return c.Webhooks.GetRepositoryWebhook(ctx, parents[0], parents[1], uuid)
			},
			update: func(ctx context.Context, c *client.Client, parents []string, uuid string, webhook models.WebhookSubscriptionRequest) (*models.WebhookSubscription, error) {
				return c.Webhooks.UpdateRepositoryWebhook(ctx, parents[0], parents[1], uuid, webhook)
			},
			remove: func(ctx context.Context, c *client.Client, parents []string, uuid string) error {
				return c.Webhooks.DeleteRepositoryWebhook(ctx, parents[0], parents[1], uuid)
			},
		},
		conversion: webhookConversion(),
	}
}

// webhookConversion converts DrFaust92's bitbucket_hook: owner becomes workspace, and its id, which the
// UUID holds, is dropped.
func webhookConversion() drfaust92Conversion[repositoryWebhookModel] {
	return drfaust92Conversion[repositoryWebhookModel]{
		typeName:     "bitbucket_hook",
		identifiedBy: []string{"workspace", "repository", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (repositoryWebhookModel, diag.Diagnostics) {
			fields, diags := drfaust92Webhook(ctx, old)

			return repositoryWebhookModel{
				Workspace:     old.WorkspaceAt("owner"),
				Repository:    old.StringAt("repository"),
				webhookFields: fields,
			}, diags
		},
	}
}
