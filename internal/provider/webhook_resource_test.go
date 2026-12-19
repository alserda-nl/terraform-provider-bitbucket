package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

func TestSecretWriteOf_SendsKeepsOrRemovesTheSecret(t *testing.T) {
	plain := webhookFields{Secret: types.StringValue("first"), SecretWOVersion: types.Int64Null()}
	writeOnly := func(version int64) webhookFields {
		return webhookFields{Secret: types.StringNull(), SecretWOVersion: types.Int64Value(version)}
	}
	without := webhookFields{Secret: types.StringNull(), SecretWOVersion: types.Int64Null()}

	cases := []struct {
		name     string
		plan     webhookFields
		state    *webhookFields
		expected secretWrite
	}{
		{
			name:     "a plain secret goes with the create",
			plan:     plain,
			expected: sendSecret,
		},
		{
			name:     "a plain secret goes with every update",
			plan:     plain,
			state:    &plain,
			expected: sendSecret,
		},
		{
			name:     "a write-only secret goes with the create",
			plan:     writeOnly(1),
			expected: sendSecret,
		},
		{
			name:     "a write-only secret goes again when its version changes",
			plan:     writeOnly(2),
			state:    ptrTo(writeOnly(1)),
			expected: sendSecret,
		},
		{
			name:     "a write-only secret stays out of an update that keeps its version",
			plan:     writeOnly(1),
			state:    ptrTo(writeOnly(1)),
			expected: keepSecret,
		},
		{
			name:     "a plain secret dropped from the configuration is removed",
			plan:     without,
			state:    &plain,
			expected: removeSecret,
		},
		{
			name:     "a write-only secret dropped from the configuration is removed",
			plan:     without,
			state:    ptrTo(writeOnly(1)),
			expected: removeSecret,
		},
		{
			name:     "a webhook without a secret leaves Bitbucket's",
			plan:     without,
			state:    &without,
			expected: keepSecret,
		},
		{
			name:     "a create without a secret sends none",
			plan:     without,
			expected: keepSecret,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := secretWriteOf(testCase.plan, testCase.state)

			assert.Equal(t, testCase.expected, actual, "secretWriteOf")
		})
	}
}

func TestWebhookName_NamesAWebhookByItsTitleOrItsUUID(t *testing.T) {
	cases := []struct {
		name     string
		webhook  webhookFields
		expected string
	}{
		{
			name:     "a webhook with a title",
			webhook:  webhookFields{Description: types.StringValue("Deploys"), UUID: types.StringValue(webhookUUID)},
			expected: "webhook Deploys",
		},
		{
			name:     "a webhook without a title",
			webhook:  webhookFields{Description: types.StringValue(""), UUID: types.StringValue(webhookUUID)},
			expected: fmt.Sprintf("webhook %s", webhookUUID),
		},
		{
			name:     "a webhook Bitbucket has not made yet",
			webhook:  webhookFields{Description: types.StringValue(""), UUID: types.StringUnknown()},
			expected: "webhook",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := testCase.webhook.name("webhook")

			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestAnswerLost_TellsALostAnswerFromARefusal(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "an answer",
			err:      nil,
			expected: false,
		},
		{
			name:     "a refusal",
			err:      fmt.Errorf("create: %w", &client.APIError{StatusCode: http.StatusBadRequest}),
			expected: false,
		},
		{
			name:     "a server error",
			err:      fmt.Errorf("create: %w", &client.APIError{StatusCode: http.StatusInternalServerError}),
			expected: true,
		},
		{
			name:     "no answer before the timeout",
			err:      fmt.Errorf("create: %w", context.DeadlineExceeded),
			expected: true,
		},
		{
			name:     "a login that failed",
			err:      fmt.Errorf("create: %w", client.ErrLogin),
			expected: false,
		},
		{
			name:     "a call the client never sent",
			err:      fmt.Errorf("create: %w", client.ErrInvalidOption),
			expected: false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := answerLost(testCase.err)

			assert.Equal(t, testCase.expected, actual, "answerLost(%v)", testCase.err)
		})
	}
}

func TestWithUnknownEvent_NamesTheEventsBitbucketRefusedWithoutSaying(t *testing.T) {
	webhook := webhookFields{Events: stringSet(t, "repo:pushed", "repo:push")}
	refusal := diag.NewErrorDiagnostic("Cannot create the webhook", "Bitbucket answered 400.")

	cases := []struct {
		name           string
		err            error
		expectedDetail string
	}{
		{
			name:           "an event Bitbucket does not know",
			err:            &client.APIError{StatusCode: http.StatusBadRequest, Message: unknownWebhookEvent},
			expectedDetail: "Bitbucket answered 400.\n\nBitbucket gives this answer when one of the events is not one it knows: repo:push, repo:pushed.",
		},
		{
			name: "a refusal that names its field",
			err: &client.APIError{
				StatusCode: http.StatusBadRequest,
				Message:    "Bad request",
				Fields:     map[string][]string{"url": {"Not an allowed webhook destination"}},
			},
			expectedDetail: "Bitbucket answered 400.",
		},
		{
			name:           "an error without an answer",
			err:            errors.New("connection reset"),
			expectedDetail: "Bitbucket answered 400.",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := withUnknownEvent(refusal, testCase.err, webhook)

			assert.Equal(t, refusal.Summary(), actual.Summary())
			assert.Equal(t, testCase.expectedDetail, actual.Detail())
		})
	}
}

// stringSet is a set of values.
func stringSet(t *testing.T, values ...string) types.Set {
	t.Helper()

	elements := make([]attr.Value, 0, len(values))
	for _, value := range values {
		elements = append(elements, types.StringValue(value))
	}

	set, diags := types.SetValue(types.StringType, elements)
	require.Empty(t, diags)

	return set
}

// ptrTo returns a pointer to value.
func ptrTo[T any](value T) *T {
	return &value
}
