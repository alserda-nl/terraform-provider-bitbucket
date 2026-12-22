package provider

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestProvider_ConfigureLogsTheEndpointAndTheCredentialItTook(t *testing.T) {
	cases := []struct {
		name        string
		block       map[string]tftypes.Value
		environment map[string]string
		expected    map[string]any
	}{
		{
			name:        "Bitbucket's own API, with an email from the block and a token from the environment",
			block:       map[string]tftypes.Value{"email": tftypes.NewValue(tftypes.String, "someone@example.com")},
			environment: map[string]string{"BITBUCKET_API_TOKEN": "s3cret-token"},
			expected: map[string]any{
				"endpoint":        "https://api.bitbucket.org",
				"oauth_token_url": "https://bitbucket.org/site/oauth2/access_token",
				"credential":      "an API token: email from the provider block, api_token from BITBUCKET_API_TOKEN",
			},
		},
		{
			name:  "an endpoint on this machine, with an OAuth consumer from the environment",
			block: map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, "http://127.0.0.1:41641")},
			environment: map[string]string{
				"BITBUCKET_OAUTH_CLIENT_ID":     "key",
				"BITBUCKET_OAUTH_CLIENT_SECRET": "s3cret-token",
			},
			expected: map[string]any{
				"endpoint":        "http://127.0.0.1:41641",
				"oauth_token_url": "http://127.0.0.1:41641/site/oauth2/access_token",
				"credential":      "an OAuth consumer: oauth_client_id from BITBUCKET_OAUTH_CLIENT_ID, oauth_client_secret from BITBUCKET_OAUTH_CLIENT_SECRET",
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearEnvironment(t)
			for name, value := range testCase.environment {
				t.Setenv(name, value)
			}

			var output bytes.Buffer
			resp := configure(tflogtest.RootLogger(t.Context(), &output), t, testCase.block)

			require.Empty(t, resp.Diagnostics)

			lines, err := tflogtest.MultilineJSONDecode(&output)
			require.NoError(t, err)
			require.Len(t, lines, 1)

			assert.Equal(t, "info", lines[0]["@level"])
			assert.Equal(t, "bitbucket client configured", lines[0]["@message"])
			for field, expected := range testCase.expected {
				assert.Equal(t, expected, lines[0][field], field)
			}

			assert.NotContains(t, output.String(), "s3cret-token")
		})
	}
}

func TestProvider_ConfigureRefusesAnEndpointItCannotUse(t *testing.T) {
	cases := []struct {
		name           string
		block          map[string]tftypes.Value
		environment    map[string]string
		expectedPath   path.Path
		expectedDetail string
	}{
		{
			name:         "one the client refuses, in the provider block",
			block:        map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, "api.bitbucket.org")},
			expectedPath: path.Root("endpoint"),
			expectedDetail: "endpoint comes from the provider block, and the provider cannot use it: bitbucket: invalid client " +
				`configuration: the endpoint "api.bitbucket.org" is not an http or https address without a query. ` +
				"It takes an address such as https://api.bitbucket.org.",
		},
		{
			name:         "one the client refuses, in the environment",
			environment:  map[string]string{"BITBUCKET_ENDPOINT": "api.bitbucket.org"},
			expectedPath: path.Empty(),
			expectedDetail: "endpoint comes from BITBUCKET_ENDPOINT, and the provider cannot use it: bitbucket: invalid client " +
				`configuration: the endpoint "api.bitbucket.org" is not an http or https address without a query. ` +
				"It takes an address such as https://api.bitbucket.org.",
		},
		{
			name:         "one that does not parse, which the client refuses without showing its password",
			block:        map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, "https://someone:s3cret@example.com:port")},
			expectedPath: path.Root("endpoint"),
			expectedDetail: "endpoint comes from the provider block, and the provider cannot use it: bitbucket: invalid client " +
				`configuration: the endpoint is not an address: invalid port ":port" after host. ` +
				"It takes an address such as https://api.bitbucket.org.",
		},
		{
			name:         "the API's address with /2.0",
			block:        map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, "https://api.bitbucket.org/2.0")},
			expectedPath: path.Root("endpoint"),
			expectedDetail: "endpoint comes from the provider block, and the provider cannot use it: it ends in /2.0, which the " +
				"provider adds to every call itself. It takes an address such as https://api.bitbucket.org.",
		},
		{
			name:         "a proxy's address with /2.0/, in the environment",
			environment:  map[string]string{"BITBUCKET_ENDPOINT": "https://proxy.example.com/bitbucket/2.0/"},
			expectedPath: path.Empty(),
			expectedDetail: "endpoint comes from BITBUCKET_ENDPOINT, and the provider cannot use it: it ends in /2.0, which the " +
				"provider adds to every call itself. It takes an address such as https://api.bitbucket.org.",
		},
		{
			name:         "Bitbucket's website",
			block:        map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, "https://bitbucket.org")},
			expectedPath: path.Root("endpoint"),
			expectedDetail: "endpoint comes from the provider block, and the provider cannot use it: bitbucket.org is Bitbucket's " +
				"website, not its API. It takes an address such as https://api.bitbucket.org.",
		},
		{
			name:         "Bitbucket's website, in capitals",
			block:        map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, "https://Bitbucket.org/")},
			expectedPath: path.Root("endpoint"),
			expectedDetail: "endpoint comes from the provider block, and the provider cannot use it: bitbucket.org is Bitbucket's " +
				"website, not its API. It takes an address such as https://api.bitbucket.org.",
		},
		{
			name:         "a user and password",
			block:        map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, "https://someone:s3cret@example.com")},
			expectedPath: path.Root("endpoint"),
			expectedDetail: "endpoint comes from the provider block, and the provider cannot use it: it holds a user or password; " +
				"the credential goes in email and api_token, or oauth_client_id and oauth_client_secret. " +
				"It takes an address such as https://api.bitbucket.org.",
		},
		{
			name:         "a query",
			block:        map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, "https://api.bitbucket.org?token=s3cret")},
			expectedPath: path.Root("endpoint"),
			expectedDetail: "endpoint comes from the provider block, and the provider cannot use it: it has a query; leave out the ? " +
				"and what follows it. It takes an address such as https://api.bitbucket.org.",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearEnvironment(t)
			for name, value := range testCase.environment {
				t.Setenv(name, value)
			}

			resp := configure(t.Context(), t, testCase.block)

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, "Invalid endpoint", resp.Diagnostics[0].Summary())
			assert.Equal(t, testCase.expectedDetail, resp.Diagnostics[0].Detail())
			assert.Equal(t, testCase.expectedPath, pathOf(resp.Diagnostics[0]))
			assert.Nil(t, resp.ResourceData)
		})
	}
}

func TestProvider_ConfigureTakesTheRequestRate(t *testing.T) {
	cases := []struct {
		name        string
		block       map[string]tftypes.Value
		environment string
		expected    int
	}{
		{
			name:     "set nowhere",
			expected: 8,
		},
		{
			name:        "in the provider block, over an environment it cannot use",
			block:       map[string]tftypes.Value{"requests_per_second": tftypes.NewValue(tftypes.Number, 4)},
			environment: "eight",
			expected:    4,
		},
		{
			name:        "in the environment",
			environment: "2",
			expected:    2,
		},
		{
			name:        "no limit in the provider block, over the environment",
			block:       map[string]tftypes.Value{"requests_per_second": tftypes.NewValue(tftypes.Number, 0)},
			environment: "2",
			expected:    0,
		},
		{
			name:        "no limit in the environment",
			environment: "0",
			expected:    0,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearEnvironment(t)
			t.Setenv("BITBUCKET_REQUESTS_PER_SECOND", testCase.environment)

			var output bytes.Buffer
			resp := configure(tflogtest.RootLogger(t.Context(), &output), t, testCase.block)

			require.Empty(t, resp.Diagnostics)

			lines, err := tflogtest.MultilineJSONDecode(&output)
			require.NoError(t, err)
			require.Len(t, lines, 1)
			assert.InDelta(t, testCase.expected, lines[0]["requests_per_second"], 0)
		})
	}
}

func TestProvider_ConfigureSpacesTheRequestsAtTheRate(t *testing.T) {
	clearEnvironment(t)
	fake := fakebitbucket.New(t)
	fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	resp := configure(t.Context(), t, map[string]tftypes.Value{
		"endpoint":            tftypes.NewValue(tftypes.String, fake.URL),
		"email":               tftypes.NewValue(tftypes.String, fakebitbucket.Email),
		"api_token":           tftypes.NewValue(tftypes.String, fakebitbucket.APIToken),
		"requests_per_second": tftypes.NewValue(tftypes.Number, 20),
	})
	require.Empty(t, resp.Diagnostics)

	apiClient := resp.ResourceData.(*providerData).client
	start := time.Now()
	for range 4 {
		_, err := apiClient.Workspaces.Get(t.Context(), "acme")
		require.NoError(t, err)
	}

	assert.GreaterOrEqual(t, time.Since(start), 150*time.Millisecond, "4 requests at 20 a second have 3 spacings of 50 milliseconds")
}

func TestProvider_ConfigureRefusesARequestRateItCannotUse(t *testing.T) {
	for _, value := range []string{"-1", "0.5", "eight"} {
		t.Run(value, func(t *testing.T) {
			clearEnvironment(t)
			t.Setenv("BITBUCKET_REQUESTS_PER_SECOND", value)

			resp := configure(t.Context(), t, nil)

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, "Invalid requests_per_second", resp.Diagnostics[0].Summary())
			assert.Equal(t, fmt.Sprintf(
				"requests_per_second comes from BITBUCKET_REQUESTS_PER_SECOND, which is %q; it takes a whole number, 0 for no limit.", value,
			), resp.Diagnostics[0].Detail())
			assert.Nil(t, resp.ResourceData)
		})
	}
}

func TestProvider_ConfigureRefusesARequestRateTerraformDoesNotKnowYet(t *testing.T) {
	clearEnvironment(t)

	resp := configure(t.Context(), t, map[string]tftypes.Value{
		"requests_per_second": tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
	})

	require.Len(t, resp.Diagnostics, 1)
	assert.Equal(t, "Unknown requests_per_second", resp.Diagnostics[0].Summary())
	assert.Equal(t, path.Root("requests_per_second"), pathOf(resp.Diagnostics[0]))
}

func TestProvider_ConfigureTakesTheRateLimitTimeout(t *testing.T) {
	cases := []struct {
		name        string
		block       map[string]tftypes.Value
		environment string
		expected    string
	}{
		{
			name:     "set nowhere",
			expected: "5m0s",
		},
		{
			name:        "in the provider block, over an environment it cannot use",
			block:       map[string]tftypes.Value{"rate_limit_timeout": tftypes.NewValue(tftypes.String, "10m")},
			environment: "ten",
			expected:    "10m0s",
		},
		{
			name:        "in the environment",
			environment: "90s",
			expected:    "1m30s",
		},
		{
			name:        "none in the provider block, over the environment",
			block:       map[string]tftypes.Value{"rate_limit_timeout": tftypes.NewValue(tftypes.String, "0s")},
			environment: "90s",
			expected:    "0s",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearEnvironment(t)
			t.Setenv("BITBUCKET_RATE_LIMIT_TIMEOUT", testCase.environment)

			var output bytes.Buffer
			resp := configure(tflogtest.RootLogger(t.Context(), &output), t, testCase.block)

			require.Empty(t, resp.Diagnostics)

			lines, err := tflogtest.MultilineJSONDecode(&output)
			require.NoError(t, err)
			require.Len(t, lines, 1)
			assert.Equal(t, testCase.expected, lines[0]["rate_limit_timeout"])
			assert.Equal(t, testCase.expected, resp.ResourceData.(*providerData).rateLimitTimeout.String())
		})
	}
}

func TestProvider_ConfigureTriesA429AgainForTheRateLimitTimeout(t *testing.T) {
	clearEnvironment(t)
	fake := fakebitbucket.New(t)
	fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	resp := configure(t.Context(), t, map[string]tftypes.Value{
		"endpoint":           tftypes.NewValue(tftypes.String, fake.URL),
		"email":              tftypes.NewValue(tftypes.String, fakebitbucket.Email),
		"api_token":          tftypes.NewValue(tftypes.String, fakebitbucket.APIToken),
		"rate_limit_timeout": tftypes.NewValue(tftypes.String, "0s"),
	})
	require.Empty(t, resp.Diagnostics)
	fake.FailNext(http.StatusTooManyRequests, 1)

	_, err := resp.ResourceData.(*providerData).client.Workspaces.Get(t.Context(), "acme")

	var refused *client.APIError
	require.ErrorAs(t, err, &refused, "without time to wait the first 429 should come back")
	assert.Equal(t, http.StatusTooManyRequests, refused.StatusCode)
}

func TestProvider_ConfigureRefusesARateLimitTimeoutItCannotUse(t *testing.T) {
	for _, value := range []string{"-1m", "5", "five"} {
		t.Run(value, func(t *testing.T) {
			clearEnvironment(t)
			t.Setenv("BITBUCKET_RATE_LIMIT_TIMEOUT", value)

			resp := configure(t.Context(), t, nil)

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, "Invalid rate_limit_timeout", resp.Diagnostics[0].Summary())
			assert.Equal(t, fmt.Sprintf(
				"rate_limit_timeout comes from BITBUCKET_RATE_LIMIT_TIMEOUT, which is %q; it takes a duration of 0 or more, such as 10m.", value,
			), resp.Diagnostics[0].Detail())
			assert.Nil(t, resp.ResourceData)
		})
	}
}

func TestProvider_ConfigureRefusesARateLimitTimeoutTerraformDoesNotKnowYet(t *testing.T) {
	clearEnvironment(t)

	resp := configure(t.Context(), t, map[string]tftypes.Value{
		"rate_limit_timeout": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	})

	require.Len(t, resp.Diagnostics, 1)
	assert.Equal(t, "Unknown rate_limit_timeout", resp.Diagnostics[0].Summary())
	assert.Equal(t, path.Root("rate_limit_timeout"), pathOf(resp.Diagnostics[0]))
}

func TestProvider_ConfigureRefusesAVerifyTerraformDoesNotKnowYet(t *testing.T) {
	verifyType := providerVerifyAttribute().GetType().TerraformType(t.Context()).(tftypes.Object)
	unknownString := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	unknownNumber := tftypes.NewValue(tftypes.Number, tftypes.UnknownValue)

	cases := []struct {
		name   string
		verify tftypes.Value
	}{
		{
			name:   "all of it",
			verify: tftypes.NewValue(verifyType, tftypes.UnknownValue),
		},
		{
			name:   "its interval alone",
			verify: nullsBut(verifyType, map[string]tftypes.Value{"interval": unknownString}),
		},
		{
			name:   "its max_attempts alone",
			verify: nullsBut(verifyType, map[string]tftypes.Value{"max_attempts": unknownNumber}),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			clearEnvironment(t)

			resp := configure(t.Context(), t, map[string]tftypes.Value{"verify": testCase.verify})

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, "Unknown verify", resp.Diagnostics[0].Summary())
			assert.Equal(t, path.Root("verify"), pathOf(resp.Diagnostics[0]))
		})
	}
}

func TestTokenURL_FollowsTheEndpointOnlyOnThisMachine(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		expected string
	}{
		{
			name:     "no endpoint",
			endpoint: "",
			expected: bitbucketTokenURL,
		},
		{
			name:     "Bitbucket's own API",
			endpoint: "https://api.bitbucket.org",
			expected: bitbucketTokenURL,
		},
		{
			name:     "the fake Bitbucket",
			endpoint: "http://127.0.0.1:41641",
			expected: "http://127.0.0.1:41641/site/oauth2/access_token",
		},
		{
			name:     "localhost, with a path of its own",
			endpoint: "http://localhost:8080/bitbucket",
			expected: "http://localhost:8080/site/oauth2/access_token",
		},
		{
			name:     "the IPv6 loopback address",
			endpoint: "http://[::1]:41641",
			expected: "http://[::1]:41641/site/oauth2/access_token",
		},
		{
			name:     "a proxy on another host",
			endpoint: "https://proxy.example.com/bitbucket",
			expected: bitbucketTokenURL,
		},
		{
			name:     "an endpoint on this machine that does not parse",
			endpoint: "http://127.0.0.1:port",
			expected: bitbucketTokenURL,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := tokenURL(testCase.endpoint)

			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestClientOptions_GetsTheTokenFromTheEndpointsHost(t *testing.T) {
	fake := fakebitbucket.New(t)
	fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))

	apiClient, err := client.New(
		client.OAuthConsumer{Key: fakebitbucket.OAuthKey, Secret: fakebitbucket.OAuthSecret},
		clientOptions(addresses(fake.URL))...,
	)
	require.NoError(t, err)

	_, err = apiClient.Workspaces.Get(t.Context(), "acme")

	require.NoError(t, err)
	assert.Equal(t, fakebitbucket.TokenPath, fake.Requests()[0].Path, "the token comes from the fake, not from bitbucket.org")
}

func TestClientOptions_LogsEachRequestToTerraformsLog(t *testing.T) {
	fake := fakebitbucket.New(t)
	fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	fake.FailNext(http.StatusServiceUnavailable, 1)

	apiClient, err := client.New(
		client.APIToken{Email: fakebitbucket.Email, Token: fakebitbucket.APIToken},
		clientOptions(addresses(fake.URL))...,
	)
	require.NoError(t, err)

	var output bytes.Buffer
	_, err = apiClient.Workspaces.Get(tflogtest.RootLogger(t.Context(), &output), "acme")
	require.NoError(t, err)

	lines, err := tflogtest.MultilineJSONDecode(&output)
	require.NoError(t, err)
	require.Len(t, lines, 2)

	assert.Equal(t, "warn", lines[0]["@level"], "a 503 shows at WARN")
	assert.Equal(t, "bitbucket request", lines[0]["@message"])
	assert.Equal(t, "/2.0/workspaces/acme", lines[0]["path"])
	assert.InDelta(t, 503, lines[0]["status"], 0)
	assert.InDelta(t, 1, lines[0]["attempt"], 0)

	assert.Equal(t, "debug", lines[1]["@level"], "the retry's 200 shows at DEBUG")
	assert.Equal(t, "bitbucket request", lines[1]["@message"])
	assert.InDelta(t, 200, lines[1]["status"], 0)
	assert.InDelta(t, 2, lines[1]["attempt"], 0)

	assert.NotContains(t, output.String(), fakebitbucket.APIToken)
}

func TestWithCredential_ReturnsTheDataOnlyWithACredential(t *testing.T) {
	configured := &providerData{hasCredential: true}

	cases := []struct {
		name            string
		handedOver      any
		expected        *providerData
		expectedSummary string
	}{
		{
			name:       "before the provider is configured",
			handedOver: nil,
			expected:   nil,
		},
		{
			name:       "a configuration with a credential",
			handedOver: configured,
			expected:   configured,
		},
		{
			name:            "a configuration without one",
			handedOver:      &providerData{hasCredential: false},
			expectedSummary: "No credential",
		},
		{
			name:            "something other than the provider's data",
			handedOver:      "data",
			expectedSummary: "Unexpected provider data",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var diags diag.Diagnostics

			actual := withCredential(testCase.handedOver, &diags)

			assert.Same(t, testCase.expected, actual)
			if testCase.expectedSummary == "" {
				assert.Empty(t, diags)
				return
			}

			require.Len(t, diags, 1)
			assert.Equal(t, testCase.expectedSummary, diags[0].Summary())
		})
	}
}

// configure runs the provider's Configure with a provider block that sets arguments and leaves the
// others out.
func configure(ctx context.Context, t *testing.T, arguments map[string]tftypes.Value) *provider.ConfigureResponse {
	t.Helper()

	p := &bitbucketProvider{version: "test"}
	schemaResp := &provider.SchemaResponse{}
	p.Schema(ctx, provider.SchemaRequest{}, schemaResp)

	block := tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    nullsBut(schemaResp.Schema.Type().TerraformType(ctx).(tftypes.Object), arguments),
	}
	resp := &provider.ConfigureResponse{}
	p.Configure(ctx, provider.ConfigureRequest{Config: block}, resp)

	return resp
}

// readDataSource runs source's Read as Terraform would, with values as its configuration's arguments.
func readDataSource(t *testing.T, source datasource.DataSource, values map[string]tftypes.Value) *datasource.ReadResponse {
	t.Helper()

	config := dataSourceConfig(t, source, values)
	resp := &datasource.ReadResponse{
		State: tfsdk.State{
			Schema: config.Schema,
			Raw:    tftypes.NewValue(config.Raw.Type(), nil),
		},
	}
	source.Read(t.Context(), datasource.ReadRequest{Config: config}, resp)

	return resp
}

// dataSourceConfig returns source's configuration with values as its arguments and the rest null.
func dataSourceConfig(t *testing.T, source datasource.DataSource, values map[string]tftypes.Value) tfsdk.Config {
	t.Helper()

	schemaResp := &datasource.SchemaResponse{}
	source.Schema(t.Context(), datasource.SchemaRequest{}, schemaResp)
	objectType := schemaResp.Schema.Type().TerraformType(t.Context()).(tftypes.Object)

	return tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    nullsBut(objectType, values),
	}
}

// nullsBut returns an object of objectType with every attribute null except those in values.
func nullsBut(objectType tftypes.Object, values map[string]tftypes.Value) tftypes.Value {
	attributes := map[string]tftypes.Value{}
	for name, attributeType := range objectType.AttributeTypes {
		attributes[name] = tftypes.NewValue(attributeType, nil)
	}
	maps.Copy(attributes, values)

	return tftypes.NewValue(objectType, attributes)
}

// pathOf returns the attribute a diagnostic is about, or an empty path for one about no attribute.
func pathOf(d diag.Diagnostic) path.Path {
	if withPath, ok := d.(diag.DiagnosticWithPath); ok {
		return withPath.Path()
	}

	return path.Empty()
}

// fakeClient returns a client with the provider's options but the request rate that calls fake with
// fake's API token.
func fakeClient(t *testing.T, fake *fakebitbucket.Server) *client.Client {
	t.Helper()

	apiClient, err := client.New(
		client.APIToken{Email: fakebitbucket.Email, Token: fakebitbucket.APIToken},
		append(clientOptions(addresses(fake.URL)), client.WithRateLimit(0))...,
	)
	require.NoError(t, err)

	return apiClient
}

// clientWithAnswer returns a client on fake whose calls that answers matches get status and body instead.
func clientWithAnswer(t *testing.T, fake *fakebitbucket.Server, answers func(*http.Request) bool, status int, body string) *client.Client {
	t.Helper()

	target, err := url.Parse(fake.URL)
	require.NoError(t, err)

	proxy := httputil.NewSingleHostReverseProxy(target)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !answers(r) {
			proxy.ServeHTTP(w, r)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	apiClient, err := client.New(
		client.APIToken{Email: fakebitbucket.Email, Token: fakebitbucket.APIToken},
		append(clientOptions(addresses(server.URL)), client.WithRateLimit(0))...,
	)
	require.NoError(t, err)

	return apiClient
}

// clearEnvironment empties the provider's environment variables for the test, so a credential in
// the shell running it cannot change what it sees.
func clearEnvironment(t *testing.T) {
	t.Helper()

	for _, name := range []string{envEmail, envAPIToken, envOAuthClientID, envOAuthClientSecret, envEndpoint, envRequestsPerSecond, envRateLimitTimeout} {
		t.Setenv(name, "")
	}
}
