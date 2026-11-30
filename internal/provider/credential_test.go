package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

func TestProviderModel_Credential(t *testing.T) {
	cases := []struct {
		name                string
		config              providerModel
		environment         map[string]string
		expected            client.Credential
		expectedDescription string
	}{
		{
			name: "an API token in the provider block",
			config: providerModel{
				Email:    types.StringValue("someone@example.com"),
				APIToken: types.StringValue("token"),
			},
			expected:            client.APIToken{Email: "someone@example.com", Token: "token"},
			expectedDescription: "an API token: email from the provider block, api_token from the provider block",
		},
		{
			name: "an API token in the environment",
			environment: map[string]string{
				"BITBUCKET_EMAIL":     "someone@example.com",
				"BITBUCKET_API_TOKEN": "token",
			},
			expected:            client.APIToken{Email: "someone@example.com", Token: "token"},
			expectedDescription: "an API token: email from BITBUCKET_EMAIL, api_token from BITBUCKET_API_TOKEN",
		},
		{
			name:   "the block's email and the environment's token",
			config: providerModel{Email: types.StringValue("someone@example.com")},
			environment: map[string]string{
				"BITBUCKET_EMAIL":     "other@example.com",
				"BITBUCKET_API_TOKEN": "token",
			},
			expected:            client.APIToken{Email: "someone@example.com", Token: "token"},
			expectedDescription: "an API token: email from the provider block, api_token from BITBUCKET_API_TOKEN",
		},
		{
			name: "an empty argument, which falls back to the environment",
			config: providerModel{
				Email:    types.StringValue(""),
				APIToken: types.StringValue(""),
			},
			environment: map[string]string{
				"BITBUCKET_EMAIL":     "someone@example.com",
				"BITBUCKET_API_TOKEN": "token",
			},
			expected:            client.APIToken{Email: "someone@example.com", Token: "token"},
			expectedDescription: "an API token: email from BITBUCKET_EMAIL, api_token from BITBUCKET_API_TOKEN",
		},
		{
			name: "an API token in the block, and an OAuth consumer in the environment that is ignored",
			config: providerModel{
				Email:    types.StringValue("someone@example.com"),
				APIToken: types.StringValue("token"),
			},
			environment: map[string]string{
				"BITBUCKET_OAUTH_CLIENT_ID":     "key",
				"BITBUCKET_OAUTH_CLIENT_SECRET": "secret",
			},
			expected:            client.APIToken{Email: "someone@example.com", Token: "token"},
			expectedDescription: "an API token: email from the provider block, api_token from the provider block",
		},
		{
			name: "an OAuth consumer in the block, and a stray BITBUCKET_EMAIL that is ignored",
			config: providerModel{
				OAuthClientID:     types.StringValue("key"),
				OAuthClientSecret: types.StringValue("secret"),
			},
			environment:         map[string]string{"BITBUCKET_EMAIL": "someone@example.com"},
			expected:            client.OAuthConsumer{Key: "key", Secret: "secret"},
			expectedDescription: "an OAuth consumer: oauth_client_id from the provider block, oauth_client_secret from the provider block",
		},
		{
			name: "an OAuth consumer in the environment",
			environment: map[string]string{
				"BITBUCKET_OAUTH_CLIENT_ID":     "key",
				"BITBUCKET_OAUTH_CLIENT_SECRET": "secret",
			},
			expected:            client.OAuthConsumer{Key: "key", Secret: "secret"},
			expectedDescription: "an OAuth consumer: oauth_client_id from BITBUCKET_OAUTH_CLIENT_ID, oauth_client_secret from BITBUCKET_OAUTH_CLIENT_SECRET",
		},
		{
			name:                "none",
			expected:            nil,
			expectedDescription: "no credential",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearEnvironment(t)
			for name, value := range testCase.environment {
				t.Setenv(name, value)
			}

			var diags diag.Diagnostics
			actual, actualDescription := testCase.config.credential(&diags)

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
			assert.Equal(t, testCase.expectedDescription, actualDescription)
		})
	}
}

func TestCredentialFromEnvironment_TakesTheProvidersRule(t *testing.T) {
	cases := []struct {
		name          string
		environment   map[string]string
		expected      client.Credential
		expectedError string
	}{
		{
			name: "an API token",
			environment: map[string]string{
				"BITBUCKET_EMAIL":     "someone@example.com",
				"BITBUCKET_API_TOKEN": "token",
			},
			expected: client.APIToken{Email: "someone@example.com", Token: "token"},
		},
		{
			name: "an OAuth consumer",
			environment: map[string]string{
				"BITBUCKET_OAUTH_CLIENT_ID":     "key",
				"BITBUCKET_OAUTH_CLIENT_SECRET": "secret",
			},
			expected: client.OAuthConsumer{Key: "key", Secret: "secret"},
		},
		{
			name: "both",
			environment: map[string]string{
				"BITBUCKET_EMAIL":               "someone@example.com",
				"BITBUCKET_API_TOKEN":           "token",
				"BITBUCKET_OAUTH_CLIENT_ID":     "key",
				"BITBUCKET_OAUTH_CLIENT_SECRET": "secret",
			},
			expectedError: "Two credentials: The environment sets variables of both kinds of credential, an API token " +
				"(BITBUCKET_EMAIL, BITBUCKET_API_TOKEN) and an OAuth consumer (BITBUCKET_OAUTH_CLIENT_ID, " +
				"BITBUCKET_OAUTH_CLIENT_SECRET); unset the kind not to use, or set the one to use in the provider block.",
		},
		{
			name:        "half of one",
			environment: map[string]string{"BITBUCKET_EMAIL": "someone@example.com"},
			expectedError: "Missing api_token: email comes from BITBUCKET_EMAIL, but api_token is empty or left out: " +
				"set it in the provider block or as BITBUCKET_API_TOKEN.",
		},
		{
			name:          "none",
			expectedError: fmt.Sprintf("No credential: %s", noCredential),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearEnvironment(t)
			for name, value := range testCase.environment {
				t.Setenv(name, value)
			}

			actual, err := CredentialFromEnvironment()

			if testCase.expectedError != "" {
				assert.Nil(t, actual)
				assert.EqualError(t, err, testCase.expectedError)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestProviderModel_CredentialRefusesTwoOrHalfOfOne(t *testing.T) {
	oauthConsumer := map[string]string{
		"BITBUCKET_OAUTH_CLIENT_ID":     "key",
		"BITBUCKET_OAUTH_CLIENT_SECRET": "secret",
	}

	cases := []struct {
		name              string
		config            providerModel
		environment       map[string]string
		expectedSummaries []string
		expectedDetail    string
		expectedPath      path.Path
	}{
		{
			name: "both kinds in the provider block",
			config: providerModel{
				Email:         types.StringValue("someone@example.com"),
				APIToken:      types.StringValue("token"),
				OAuthClientID: types.StringValue("key"),
			},
			expectedSummaries: []string{"Two credentials"},
			expectedDetail: "The provider block sets arguments of both kinds of credential, an API token (email, api_token) and an " +
				"OAuth consumer (oauth_client_id, oauth_client_secret); keep one kind.",
			expectedPath: path.Empty(),
		},
		{
			name: "both kinds in the environment, with an empty provider block",
			environment: map[string]string{
				"BITBUCKET_EMAIL":               "someone@example.com",
				"BITBUCKET_API_TOKEN":           "token",
				"BITBUCKET_OAUTH_CLIENT_ID":     "key",
				"BITBUCKET_OAUTH_CLIENT_SECRET": "secret",
			},
			expectedSummaries: []string{"Two credentials"},
			expectedDetail: "The environment sets variables of both kinds of credential, an API token (BITBUCKET_EMAIL, BITBUCKET_API_TOKEN) " +
				"and an OAuth consumer (BITBUCKET_OAUTH_CLIENT_ID, BITBUCKET_OAUTH_CLIENT_SECRET); unset the kind not to use, " +
				"or set the one to use in the provider block.",
			expectedPath: path.Empty(),
		},
		{
			name:              "the block's email alone",
			config:            providerModel{Email: types.StringValue("someone@example.com")},
			expectedSummaries: []string{"Missing api_token"},
			expectedDetail:    "email comes from the provider block, but api_token is empty or left out: set it in the provider block or as BITBUCKET_API_TOKEN.",
			expectedPath:      path.Root("api_token"),
		},
		{
			name: "the block's email, with an api_token that is empty, as an empty variable gives",
			config: providerModel{
				Email:    types.StringValue("someone@example.com"),
				APIToken: types.StringValue(""),
			},
			expectedSummaries: []string{"Missing api_token"},
			expectedDetail:    "email comes from the provider block, but api_token is empty or left out: set it in the provider block or as BITBUCKET_API_TOKEN.",
			expectedPath:      path.Root("api_token"),
		},
		{
			name:              "the environment's token alone",
			environment:       map[string]string{"BITBUCKET_API_TOKEN": "token"},
			expectedSummaries: []string{"Missing email"},
			expectedDetail:    "api_token comes from BITBUCKET_API_TOKEN, but email is empty or left out: set it in the provider block or as BITBUCKET_EMAIL.",
			expectedPath:      path.Root("email"),
		},
		{
			name:              "the block's api_token alone, with an OAuth consumer in the environment",
			config:            providerModel{APIToken: types.StringValue("token")},
			environment:       oauthConsumer,
			expectedSummaries: []string{"Missing email"},
			expectedDetail:    "api_token comes from the provider block, but email is empty or left out: set it in the provider block or as BITBUCKET_EMAIL.",
			expectedPath:      path.Root("email"),
		},
		{
			name:              "the block's OAuth key alone",
			config:            providerModel{OAuthClientID: types.StringValue("key")},
			expectedSummaries: []string{"Missing oauth_client_secret"},
			expectedPath:      path.Root("oauth_client_secret"),
		},
		{
			name:              "the block's OAuth secret alone",
			config:            providerModel{OAuthClientSecret: types.StringValue("secret")},
			expectedSummaries: []string{"Missing oauth_client_id"},
			expectedDetail: "oauth_client_secret comes from the provider block, but oauth_client_id is empty or left out: " +
				"set it in the provider block or as BITBUCKET_OAUTH_CLIENT_ID.",
			expectedPath: path.Root("oauth_client_id"),
		},
		{
			name: "a token Terraform does not know yet",
			config: providerModel{
				Email:    types.StringValue("someone@example.com"),
				APIToken: types.StringUnknown(),
			},
			expectedSummaries: []string{"Unknown api_token"},
			expectedDetail: "api_token depends on something Terraform has not created yet; set a value it knows, " +
				"or leave api_token out of the provider block and set BITBUCKET_API_TOKEN.",
			expectedPath: path.Root("api_token"),
		},
		{
			name: "an email Terraform does not know yet, with BITBUCKET_EMAIL set",
			config: providerModel{
				Email:    types.StringUnknown(),
				APIToken: types.StringValue("token"),
			},
			environment:       map[string]string{"BITBUCKET_EMAIL": "other@example.com"},
			expectedSummaries: []string{"Unknown email"},
			expectedPath:      path.Root("email"),
		},
		{
			name:              "an OAuth key Terraform does not know yet, with a consumer in the environment",
			config:            providerModel{OAuthClientID: types.StringUnknown()},
			environment:       oauthConsumer,
			expectedSummaries: []string{"Unknown oauth_client_id"},
			expectedPath:      path.Root("oauth_client_id"),
		},
		{
			name:              "an OAuth secret Terraform does not know yet, with a consumer in the environment",
			config:            providerModel{OAuthClientSecret: types.StringUnknown()},
			environment:       oauthConsumer,
			expectedSummaries: []string{"Unknown oauth_client_secret"},
			expectedPath:      path.Root("oauth_client_secret"),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearEnvironment(t)
			for name, value := range testCase.environment {
				t.Setenv(name, value)
			}

			var diags diag.Diagnostics
			actual, actualDescription := testCase.config.credential(&diags)

			assert.Nil(t, actual)
			assert.Equal(t, "no credential", actualDescription)

			actualSummaries := make([]string, 0, len(diags))
			for _, d := range diags {
				actualSummaries = append(actualSummaries, d.Summary())
			}

			require.Equal(t, testCase.expectedSummaries, actualSummaries)
			assert.Equal(t, testCase.expectedPath, pathOf(diags[0]))
			if testCase.expectedDetail != "" {
				assert.Equal(t, testCase.expectedDetail, diags[0].Detail())
			}
		})
	}
}
