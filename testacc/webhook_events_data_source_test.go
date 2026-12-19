package testacc

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// webhookEventsAddress is the test data source's address in the configuration.
const webhookEventsAddress = "data.bitbucket_webhook_events.test"

func TestWebhookEventsDataSource_ListsTheEventsOfEachSubjectType(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		subjectType   string
		expectedEvent map[string]string
	}{
		{
			name:        "a repository's webhooks",
			subjectType: "repository",
			expectedEvent: map[string]string{
				"event":    "repo:push",
				"category": "Repository",
				"label":    "Push",
			},
		},
		{
			name:        "a workspace's webhooks",
			subjectType: "workspace",
			expectedEvent: map[string]string{
				"event":    "repo:created",
				"category": "Repository",
				"label":    "Created",
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: b.webhookEventsConfig(testCase.subjectType),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(webhookEventsAddress, "subject_type", testCase.subjectType),
							resource.TestCheckTypeSetElemNestedAttrs(webhookEventsAddress, "events.*", testCase.expectedEvent),
							b.webhookEventsAre(testCase.subjectType),
						),
					},
				},
			})
		})
	}
}

func TestWebhookEventsDataSource_RefusesASubjectTypeWithoutEvents(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.webhookEventsConfig("project"),
				PlanOnly:    true,
				ExpectError: wrappedMessage(`Attribute subject_type value must be one of: ["repository" "workspace"], got: "project"`),
			},
		},
	})
}

func TestWebhookEventsDataSource_ReadsWithoutACredential(t *testing.T) {
	b := newFake(t)
	setEnvironment(t, map[string]string{
		"BITBUCKET_EMAIL":               "",
		"BITBUCKET_API_TOKEN":           "",
		"BITBUCKET_OAUTH_CLIENT_ID":     "",
		"BITBUCKET_OAUTH_CLIENT_SECRET": "",
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf("%sdata \"bitbucket_webhook_events\" \"test\" {\n  subject_type = \"repository\"\n}\n", b.endpointBlock()),
				Check:  b.webhookEventsAre("repository"),
			},
		},
	})
}

// webhookEventsConfig is the test data source of subjectType's events.
func (b *backend) webhookEventsConfig(subjectType string) string {
	return fmt.Sprintf("%sdata \"bitbucket_webhook_events\" \"test\" {\n  subject_type = %q\n}\n", b.providerBlock(), subjectType)
}

// webhookEventsAre checks that the data source holds every event the client lists for subjectType, and no
// other.
func (b *backend) webhookEventsAre(subjectType string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		listed, err := b.client.Webhooks.ListWebhookEvents(ctx, subjectType)
		if err != nil {
			return err
		}

		attributes := state.RootModule().Resources[webhookEventsAddress].Primary.Attributes
		var read []models.WebhookEvent
		for key, event := range attributes {
			index, found := strings.CutSuffix(strings.TrimPrefix(key, "events."), ".event")
			if !strings.HasPrefix(key, "events.") || !found {
				continue
			}

			read = append(read, models.WebhookEvent{
				Category:    attributes[fmt.Sprintf("events.%s.category", index)],
				Description: attributes[fmt.Sprintf("events.%s.description", index)],
				Event:       event,
				Label:       attributes[fmt.Sprintf("events.%s.label", index)],
			})
		}

		byEvent := func(a, b models.WebhookEvent) int {
			return strings.Compare(a.Event, b.Event)
		}
		slices.SortFunc(listed, byEvent)
		slices.SortFunc(read, byEvent)

		return expect(slices.Equal(read, listed), fmt.Sprintf("the %d events Bitbucket lists, each as listed; the data source holds %d", len(listed), len(read)))
	}
}
