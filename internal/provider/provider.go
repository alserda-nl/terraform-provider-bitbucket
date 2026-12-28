// Package provider is the Terraform provider for Bitbucket Cloud: its configuration, the code its
// resources share, and its resources and data sources, which call Bitbucket through go-bitbucket-cloud.
package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// tokenPath is where Bitbucket gives an OAuth consumer its access tokens, on bitbucket.org itself
// rather than on the API's host.
const tokenPath = "/site/oauth2/access_token" //nolint:gosec // a path, not a credential

// Bitbucket's own addresses, which the client calls unless the configuration names an endpoint.
const (
	bitbucketEndpoint = "https://api.bitbucket.org"
	bitbucketTokenURL = "https://bitbucket.org" + tokenPath
)

// The environment variables the provider block's arguments are read from when it leaves them out.
const (
	envEmail             = "BITBUCKET_EMAIL"
	envAPIToken          = "BITBUCKET_API_TOKEN"
	envOAuthClientID     = "BITBUCKET_OAUTH_CLIENT_ID"
	envOAuthClientSecret = "BITBUCKET_OAUTH_CLIENT_SECRET" //nolint:gosec // the variable's name, not its value
	envEndpoint          = "BITBUCKET_ENDPOINT"
	envRequestsPerSecond = "BITBUCKET_REQUESTS_PER_SECOND"
	envRateLimitTimeout  = "BITBUCKET_RATE_LIMIT_TIMEOUT"
)

// How the provider deals with Bitbucket's rate limits unless the configuration says otherwise.
// 8 requests a second stay under the limit on bursts, about 600 requests a minute.
const (
	defaultRequestsPerSecond = 8
	defaultRateLimitTimeout  = 5 * time.Minute
)

// noCredential is the error of a resource or data source the configuration gives no credential.
const noCredential = "Set email and api_token, or oauth_client_id and oauth_client_secret, in the provider block or as " +
	"BITBUCKET_EMAIL and BITBUCKET_API_TOKEN, or BITBUCKET_OAUTH_CLIENT_ID and BITBUCKET_OAUTH_CLIENT_SECRET. " +
	"Without a credential Bitbucket answers as it answers anyone: a private project reads as missing."

var _ provider.Provider = (*bitbucketProvider)(nil)

// bitbucketProvider is the provider Terraform talks to.
type bitbucketProvider struct {
	// version is the release's version, its tag without the v, or "dev" in a local build.
	version string
}

// providerModel is the provider block.
type providerModel struct {
	// Email is the Atlassian account's email address that goes with APIToken.
	Email types.String `tfsdk:"email"`
	// APIToken is an API token of that account.
	APIToken types.String `tfsdk:"api_token"`
	// OAuthClientID is an OAuth consumer's key, the other kind of credential.
	OAuthClientID types.String `tfsdk:"oauth_client_id"`
	// OAuthClientSecret is the OAuth consumer's secret.
	OAuthClientSecret types.String `tfsdk:"oauth_client_secret"`
	// Endpoint is the address of Bitbucket's API, which tests point at the fake Bitbucket.
	Endpoint types.String `tfsdk:"endpoint"`
	// Workspace is the workspace of every type whose own is left out.
	Workspace types.String `tfsdk:"workspace"`
	// RequestsPerSecond is how many requests the provider sends a second at most, 0 for no limit.
	RequestsPerSecond types.Int64 `tfsdk:"requests_per_second"`
	// RateLimitTimeout is how long the provider keeps trying while Bitbucket answers nothing but 429.
	RateLimitTimeout types.String `tfsdk:"rate_limit_timeout"`
	// Verify is the default of every resource's reads after a create or an update: a verifyModel,
	// held as an object since Terraform may not know it yet when it configures the provider.
	Verify types.Object `tfsdk:"verify"`
}

// providerData is what the provider hands every resource and data source.
type providerData struct {
	// client calls Bitbucket with the configured credential, or with none.
	client *client.Client
	// hasCredential says whether the configuration sets a credential at all.
	hasCredential bool
	// credential says which credential the provider took from where, never a value.
	credential string
	// oauthConsumer says whether that credential is an OAuth consumer.
	oauthConsumer bool
	// workspace is the provider block's, "" without one: the default of every type's own.
	workspace string
	// rateLimitTimeout is how long the client waits 429s out.
	rateLimitTimeout time.Duration
	// verify is the provider's default for the reads after a create or an update.
	verify verifySettings
	// commits lets one commit at a time go to each branch.
	commits branchLocks
}

// New returns the provider for providerserver.Serve, tagged with the release's version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &bitbucketProvider{version: version}
	}
}

func (p *bitbucketProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "bitbucket"
	resp.Version = p.version
}

func (p *bitbucketProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The Bitbucket provider manages Bitbucket Cloud. It logs in with an API token or an OAuth consumer, " +
			"and after every create and update it reads the object back until Bitbucket shows it as configured.",
		Attributes: map[string]schema.Attribute{
			"email": schema.StringAttribute{
				MarkdownDescription: "The email address of the Atlassian account whose `api_token` the provider logs in with. " +
					"Read from `BITBUCKET_EMAIL` when not set.",
				Optional: true,
			},
			"api_token": schema.StringAttribute{
				MarkdownDescription: "An API token of that account, with the scopes the configuration's resources need. " +
					"Read from `BITBUCKET_API_TOKEN` when not set.",
				Optional:  true,
				Sensitive: true,
			},
			"oauth_client_id": schema.StringAttribute{
				MarkdownDescription: "An OAuth consumer's key, to log in with instead of an API token. " +
					"Read from `BITBUCKET_OAUTH_CLIENT_ID` when not set.",
				Optional: true,
			},
			"oauth_client_secret": schema.StringAttribute{
				MarkdownDescription: "The OAuth consumer's secret. Read from `BITBUCKET_OAUTH_CLIENT_SECRET` when not set.",
				Optional:            true,
				Sensitive:           true,
			},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: fmt.Sprintf(
					"The address of Bitbucket's API without `/2.0`, `%s` when not set. When it is on this machine, as a test "+
						"server's is, the OAuth consumer gets its access token there too; otherwise from https://bitbucket.org. "+
						"Read from `BITBUCKET_ENDPOINT` when not set.",
					bitbucketEndpoint,
				),
				Optional: true,
			},
			"workspace": schema.StringAttribute{
				MarkdownDescription: "The workspace of every resource and data source that leaves its own `workspace` out: its slug, as " +
					"in bitbucket.org/acme, or its UUID in braces. A plan fails for every resource that takes it and is in " +
					"another workspace.",
				Optional:   true,
				Validators: []validator.String{lowercaseSlug{}},
			},
			"requests_per_second": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf(
					"How many requests the provider sends Bitbucket in a second at most, evenly spaced: a whole number, `%d` when not "+
						"set, and `0` for no limit. Read from `BITBUCKET_REQUESTS_PER_SECOND` when not set.",
					defaultRequestsPerSecond,
				),
				Optional: true,
				Validators: []validator.Int64{
					int64validator.AtLeast(0),
					int64validator.AtMost(math.MaxInt32),
				},
			},
			"rate_limit_timeout": rateLimitTimeoutAttribute(),
			"verify":             providerVerifyAttribute(),
		},
	}
}

// rateLimitTimeoutAttribute is the provider block's rate_limit_timeout.
func rateLimitTimeoutAttribute() schema.Attribute {
	return schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf(
			"How long the provider keeps trying while Bitbucket answers nothing but 429, a duration such as `90s` or `1h`: "+
				"`%gm` when not set, and `0s` to fail at the first 429. Every resource's `timeouts` count these waits too, and "+
				"are %g minutes plus this one by default. Read from `BITBUCKET_RATE_LIMIT_TIMEOUT` when not set.",
			defaultRateLimitTimeout.Minutes(),
			defaultTimeout.Minutes(),
		),
		Optional:   true,
		Validators: []validator.String{nonNegativeDuration{}},
	}
}

// Configure builds the client every resource and data source calls Bitbucket with. A configuration
// without a credential is valid, and each resource and data source then refuses in its own Configure.
func (p *bitbucketProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	credential, description := config.credential(&resp.Diagnostics)

	endpoint := argument{
		name:  "endpoint",
		value: config.Endpoint,
		env:   envEndpoint,
	}
	refuseUnknown(&resp.Diagnostics, endpoint)
	refuseUnknownSetting(&resp.Diagnostics, "workspace", config.Workspace.IsUnknown())
	refuseUnknownSetting(&resp.Diagnostics, "requests_per_second", config.RequestsPerSecond.IsUnknown())
	refuseUnknownSetting(&resp.Diagnostics, "rate_limit_timeout", config.RateLimitTimeout.IsUnknown())
	refuseUnknownSetting(&resp.Diagnostics, "verify", unknownVerify(config.Verify))

	requestsPerSecond := config.requestsPerSecond(&resp.Diagnostics)
	rateLimitTimeout := config.rateLimitTimeout(&resp.Diagnostics)

	verify, diags := defaultVerify().overriddenBy(ctx, config.Verify)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	api, token := addresses(endpoint.resolve())
	if err := checkEndpoint(api); err != nil {
		refuseEndpoint(&resp.Diagnostics, endpoint, err)
		return
	}

	options := append(clientOptions(api, token), client.WithRateLimit(requestsPerSecond), client.WithRateLimitTimeout(rateLimitTimeout))
	apiClient, err := client.New(credential, options...)
	if err != nil {
		refuseEndpoint(&resp.Diagnostics, endpoint, err)
		return
	}

	tflog.Info(ctx, "bitbucket client configured", map[string]any{
		"endpoint":            api,
		"oauth_token_url":     token,
		"credential":          description,
		"requests_per_second": requestsPerSecond,
		"rate_limit_timeout":  rateLimitTimeout.String(),
	})

	data := &providerData{
		client:           apiClient,
		hasCredential:    credential != nil,
		credential:       description,
		oauthConsumer:    isOAuthConsumer(credential),
		workspace:        config.Workspace.ValueString(),
		rateLimitTimeout: rateLimitTimeout,
		verify:           verify,
	}
	resp.DataSourceData = data
	resp.ResourceData = data
}

func (p *bitbucketProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newBranchResource,
		newBranchRestrictionResource,
		newCommitFileResource,
		newDeployKeyResource,
		newDeploymentEnvironmentResource,
		newDeploymentVariableResource,
		newGroupMembershipResource,
		newGroupResource,
		newPipelineScheduleResource,
		newPipelineSSHKeyPairResource,
		newProjectBranchingModelResource,
		newProjectDefaultReviewersResource,
		newProjectGroupPermissionResource,
		newProjectResource,
		newProjectUserPermissionResource,
		newRepositoryBranchingModelResource,
		newRepositoryDefaultReviewersResource,
		newRepositoryGroupPermissionResource,
		newRepositoryResource,
		newForkedRepositoryResource,
		newRepositoryPipelineRunnerResource,
		newRepositoryUserPermissionResource,
		newRepositoryVariableResource,
		newUserSSHKeyResource,
		newPipelineSSHKnownHostResource,
		newWebhookResource,
		newWorkspacePipelineRunnerResource,
		newWorkspaceVariableResource,
		newWorkspaceWebhookResource,
	}
}

func (p *bitbucketProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newCurrentUserDataSource,
		newGroupsDataSource,
		newPipelineOIDCConfigDataSource,
		newPipelineOIDCKeysDataSource,
		newUserDataSource,
		newWebhookEventsDataSource,
		newWorkspaceDataSource,
		newWorkspaceMembersDataSource,
	}
}

// requestsPerSecond returns the request rate the provider block sets, or else the environment, or else
// the default, and adds an error for an environment variable it cannot use.
func (m providerModel) requestsPerSecond(diags *diag.Diagnostics) int {
	if !m.RequestsPerSecond.IsNull() {
		return int(m.RequestsPerSecond.ValueInt64())
	}

	value := os.Getenv(envRequestsPerSecond)
	if value == "" {
		return defaultRequestsPerSecond
	}

	rate, err := strconv.Atoi(value)
	if err != nil || rate < 0 {
		diags.AddError("Invalid requests_per_second", fmt.Sprintf(
			"requests_per_second comes from %s, which is %q; it takes a whole number, 0 for no limit.",
			envRequestsPerSecond,
			value,
		))
	}

	return rate
}

// rateLimitTimeout returns the time the provider block sets, or else the environment, or else the
// default, and adds an error for an environment variable it cannot use.
func (m providerModel) rateLimitTimeout(diags *diag.Diagnostics) time.Duration {
	if !m.RateLimitTimeout.IsNull() {
		// The schema's validator has refused a value that does not parse.
		timeout, _ := time.ParseDuration(m.RateLimitTimeout.ValueString())
		return timeout
	}

	value := os.Getenv(envRateLimitTimeout)
	if value == "" {
		return defaultRateLimitTimeout
	}

	timeout, err := time.ParseDuration(value)
	if err != nil || timeout < 0 {
		diags.AddError("Invalid rate_limit_timeout", fmt.Sprintf(
			"rate_limit_timeout comes from %s, which is %q; it takes a duration of 0 or more, such as 10m.",
			envRateLimitTimeout,
			value,
		))
	}

	return timeout
}

// checkEndpoint refuses an endpoint at which every call would answer 404, which a resource reads as
// deleted, and words the client's refusal of a user, a password or a query for a Terraform user.
func checkEndpoint(endpoint string) error {
	address, err := url.Parse(endpoint)
	if err != nil {
		// client.New refuses it, without showing the address.
		return nil
	}

	switch {
	case address.User != nil:
		return errors.New("it holds a user or password; the credential goes in email and api_token, or oauth_client_id and oauth_client_secret")
	case address.RawQuery != "":
		return errors.New("it has a query; leave out the ? and what follows it")
	case strings.HasSuffix(strings.TrimSuffix(address.Path, "/"), "/2.0"):
		return errors.New("it ends in /2.0, which the provider adds to every call itself")
	case strings.EqualFold(address.Hostname(), "bitbucket.org"):
		return errors.New("bitbucket.org is Bitbucket's website, not its API")
	}

	return nil
}

// refuseEndpoint adds the error of an endpoint checkEndpoint or the client refuses, on the argument
// when the provider block sets it, and says where it comes from: client.New refuses nothing else
// Configure gives it.
func refuseEndpoint(diags *diag.Diagnostics, endpoint argument, err error) {
	detail := fmt.Sprintf(
		"endpoint comes from %s, and the provider cannot use it: %v. It takes an address such as %s.",
		endpoint.source(),
		err,
		bitbucketEndpoint,
	)

	if endpoint.inBlock() {
		diags.AddAttributeError(path.Root(endpoint.name), "Invalid endpoint", detail)
		return
	}

	diags.AddError("Invalid endpoint", detail)
}

// tokenURL returns where an OAuth consumer gets its access token when the API is at endpoint: the
// endpoint's host with tokenPath when that host is this machine, where a fake Bitbucket listens, and
// otherwise bitbucket.org's, so the consumer's secret goes nowhere else:
//
//	""                                     -> "https://bitbucket.org/site/oauth2/access_token"
//	"https://api.bitbucket.org"            -> "https://bitbucket.org/site/oauth2/access_token"
//	"http://127.0.0.1:41641"               -> "http://127.0.0.1:41641/site/oauth2/access_token"
//	"https://proxy.example.com/bitbucket"  -> "https://bitbucket.org/site/oauth2/access_token"
func tokenURL(endpoint string) string {
	address, err := url.Parse(endpoint)
	if err != nil || !onThisMachine(address.Hostname()) {
		return bitbucketTokenURL
	}

	token := url.URL{
		Scheme: address.Scheme,
		Host:   address.Host,
		Path:   tokenPath,
	}

	return token.String()
}

// onThisMachine reports whether host is this machine: localhost, or a loopback address such as
// 127.0.0.1 or ::1.
func onThisMachine(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

// addresses returns the API's address and the OAuth token address for the endpoint the configuration
// names, "" for none.
func addresses(endpoint string) (api, token string) {
	return cmp.Or(endpoint, bitbucketEndpoint), tokenURL(endpoint)
}

// clientOptions returns the client's options: the provider's log, the API's address and the OAuth
// token address, as addresses gives them.
func clientOptions(api, token string) []client.Option {
	return []client.Option{
		client.WithLogger(slog.New(tflogHandler{})),
		client.WithEndpoint(api),
		client.WithOAuthTokenURL(token),
	}
}

// rateLimitWayOut says what to do once the provider gave up on a 429.
const rateLimitWayOut = "The provider keeps trying after a 429 for as long as rate_limit_timeout sets. Run it again later, or " +
	"set a longer one in the provider block."

// callError is the error of a call to Bitbucket that summary names, such as "Cannot read workspace
// \"acme\"". A refused credential adds which one the provider took from where, which only the log shows
// otherwise; a 429 and a group write refused as read-only add what to do.
func callError(summary string, err error, credential string) diag.Diagnostic {
	detail := err.Error()
	var apiErr *client.APIError
	switch {
	case errors.Is(err, client.ErrLogin) || (errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized):
		detail = fmt.Sprintf("%s\n\nThe provider logged in with %s.", detail, credential)
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests:
		detail = fmt.Sprintf("%s\n\n%s", detail, rateLimitWayOut)
	case errors.Is(err, client.ErrGroupsReadOnly):
		detail = fmt.Sprintf("%s\n\n%s", detail, groupsReadOnlyWayOut)
	}

	return diag.NewErrorDiagnostic(summary, detail)
}

// withCredential returns the provider's data for a resource or data source that needs a credential,
// and an error that says how to set one when the configuration has none.
func withCredential(handedOver any, diags *diag.Diagnostics) *providerData {
	data := providerDataOf(handedOver, diags)
	if data != nil && !data.hasCredential {
		diags.AddError("No credential", noCredential)
		return nil
	}

	return data
}

// providerDataOf returns the provider's data, with or without a credential. ProviderData is nil before
// the provider is configured, as when Terraform validates a configuration.
func providerDataOf(handedOver any, diags *diag.Diagnostics) *providerData {
	if handedOver == nil {
		return nil
	}

	data, ok := handedOver.(*providerData)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Expected *providerData, got %T.", handedOver))
		return nil
	}

	return data
}
