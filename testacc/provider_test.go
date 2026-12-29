package testacc

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

// workspaceConfig reads the fake's workspace, which every scenario here needs a credential for.
const workspaceConfig = `
data "bitbucket_workspace" "test" {
  workspace = "acme"
}
`

func TestProvider_LogsInWithAnOAuthConsumer(t *testing.T) {
	b := newFake(t)
	setEnvironment(t, map[string]string{
		"BITBUCKET_EMAIL":               "",
		"BITBUCKET_API_TOKEN":           "",
		"BITBUCKET_OAUTH_CLIENT_ID":     fakebitbucket.OAuthKey,
		"BITBUCKET_OAUTH_CLIENT_SECRET": fakebitbucket.OAuthSecret,
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.endpointBlock() + workspaceConfig,
				Check:  resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "slug", "acme"),
			},
		},
	})

	credentials := map[string][]string{}
	for _, request := range b.fake.Requests() {
		credentials[request.Path] = append(credentials[request.Path], request.Credential)
	}

	assert.Contains(t, credentials, fakebitbucket.TokenPath, "the OAuth consumer's token comes from the endpoint's host")

	require.NotEmpty(t, credentials["/2.0/workspaces/acme"])
	for _, credential := range credentials["/2.0/workspaces/acme"] {
		assert.Equal(t, fakebitbucket.CredentialBearer, credential, "every read of the workspace carries the access token")
	}
}

func TestProvider_LogsInWithTheProviderBlocksArguments(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "bitbucket" {
  endpoint  = %q
  email     = %q
  api_token = %q
}
`,
					b.fake.URL,
					fakebitbucket.Email,
					fakebitbucket.APIToken,
				) + workspaceConfig,
				Check: resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "slug", "acme"),
			},
		},
	})

	for _, request := range b.fake.Requests() {
		assert.Equal(
			t,
			fakebitbucket.CredentialBasic,
			request.Credential,
			"%s %s",
			request.Method,
			request.Path,
		)
	}
}

func TestProvider_TakesTheEndpointAndAnAPITokenFromTheEnvironment(t *testing.T) {
	b := newFake(t)
	setEnvironment(t, map[string]string{
		"BITBUCKET_ENDPOINT":            b.fake.URL,
		"BITBUCKET_EMAIL":               fakebitbucket.Email,
		"BITBUCKET_API_TOKEN":           fakebitbucket.APIToken,
		"BITBUCKET_OAUTH_CLIENT_ID":     "",
		"BITBUCKET_OAUTH_CLIENT_SECRET": "",
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: "provider \"bitbucket\" {}\n" + workspaceConfig,
				Check:  resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "slug", "acme"),
			},
		},
	})
}

func TestProvider_RefusesNoCredentialTwoOrHalfOfOne(t *testing.T) {
	cases := []struct {
		name        string
		environment map[string]string
		expected    *regexp.Regexp
	}{
		{
			name: "no credential",
			environment: map[string]string{
				"BITBUCKET_EMAIL":               "",
				"BITBUCKET_API_TOKEN":           "",
				"BITBUCKET_OAUTH_CLIENT_ID":     "",
				"BITBUCKET_OAUTH_CLIENT_SECRET": "",
			},
			expected: regexp.MustCompile(`Error: No credential`),
		},
		{
			name: "an API token and an OAuth consumer",
			environment: map[string]string{
				"BITBUCKET_EMAIL":               fakebitbucket.Email,
				"BITBUCKET_API_TOKEN":           fakebitbucket.APIToken,
				"BITBUCKET_OAUTH_CLIENT_ID":     fakebitbucket.OAuthKey,
				"BITBUCKET_OAUTH_CLIENT_SECRET": fakebitbucket.OAuthSecret,
			},
			expected: regexp.MustCompile(`Error: Two credentials(?s:.*)The\s+environment\s+sets\s+variables\s+of\s+both`),
		},
		{
			name: "an email without its API token",
			environment: map[string]string{
				"BITBUCKET_EMAIL":               fakebitbucket.Email,
				"BITBUCKET_API_TOKEN":           "",
				"BITBUCKET_OAUTH_CLIENT_ID":     "",
				"BITBUCKET_OAUTH_CLIENT_SECRET": "",
			},
			expected: regexp.MustCompile(`Error: Missing api_token(?s:.*)email\s+comes\s+from\s+BITBUCKET_EMAIL`),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			b := newFake(t)
			setEnvironment(t, testCase.environment)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.endpointBlock() + workspaceConfig,
						ExpectError: testCase.expected,
					},
				},
			})
		})
	}
}

func TestProvider_RefusesAnEndpointThatIsNotAnAddress(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "bitbucket" {
  endpoint  = "api.bitbucket.org"
  email     = %q
  api_token = %q
}
`,
					fakebitbucket.Email,
					fakebitbucket.APIToken,
				) + workspaceConfig,
				ExpectError: regexp.MustCompile(`Error: Invalid endpoint(?s:.*)the\s+endpoint\s+"api\.bitbucket\.org"`),
			},
		},
	})
}

func TestProvider_RefusesAnEndpointTerraformDoesNotKnowYet(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "terraform_data" "endpoint" {
  input = %q
}

provider "bitbucket" {
  endpoint  = terraform_data.endpoint.output
  email     = %q
  api_token = %q
}
`,
					b.fake.URL,
					fakebitbucket.Email,
					fakebitbucket.APIToken,
				) + workspaceConfig,
				ExpectError: regexp.MustCompile(`Error: Unknown endpoint`),
			},
		},
	})
}

func TestProvider_RefusesAVerifyTerraformDoesNotKnowYet(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: `
resource "terraform_data" "verify" {
  input = { interval = "1ms", max_attempts = 4 }
}
` + b.providerBlock("verify = terraform_data.verify.output") + workspaceConfig,
				ExpectError: regexp.MustCompile(`Error: Unknown verify`),
			},
		},
	})
}

func TestProvider_RefusesARequestRateBelowZero(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      "provider \"bitbucket\" {\n  requests_per_second = -1\n}\n" + workspaceConfig,
				ExpectError: wrappedMessage("Attribute requests_per_second value must be at least 0, got: -1"),
			},
		},
	})
}

func TestProvider_RefusesARateLimitTimeoutBelowZero(t *testing.T) {
	t.Parallel()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      "provider \"bitbucket\" {\n  rate_limit_timeout = \"-1m\"\n}\n" + workspaceConfig,
				ExpectError: wrappedMessage(`"-1m" is not a duration of 0 or more, such as 3s or 500ms.`),
			},
		},
	})
}

func TestProvider_GivesUpOnA429OnceTheRateLimitTimeoutIsOver(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	variable := resourceBlock("bitbucket_repository_variable",
		fmt.Sprintf("workspace = %q", b.workspace),
		fmt.Sprintf("repository = %q", p.repository),
		`key = "LIMITED"`,
		`value = "x"`,
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// The first try after a 429 comes after about 1 second, the second one when the 2 are over.
				PreConfig:   func() { b.fake.FailNext(http.StatusTooManyRequests, 3) },
				Config:      b.providerBlock(noWaits, `rate_limit_timeout = "2s"`) + variable,
				ExpectError: wrappedMessage("(after 3 attempts) The provider keeps trying after a 429 for as long as rate_limit_timeout sets."),
			},
			{
				Config: b.providerBlock(noWaits, `rate_limit_timeout = "2s"`) + variable,
				Check:  resource.TestCheckResourceAttr("bitbucket_repository_variable.test", "key", "LIMITED"),
			},
		},
	})
}

func TestProvider_AWaitAfterA429EndsWithTheResourcesTimeout(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// The first wait is about 1 second and the second about 2, so the timeout ends the second.
				PreConfig: func() { b.fake.FailNext(http.StatusTooManyRequests, 2) },
				Config: b.providerBlock(noWaits) + resourceBlock("bitbucket_repository_variable",
					fmt.Sprintf("workspace = %q", b.workspace),
					fmt.Sprintf("repository = %q", p.repository),
					`key = "LIMITED"`,
					`value = "x"`,
					`timeouts = { create = "2s" }`,
				),
				ExpectError: wrappedMessage("to send it again after a 429: timeouts.create of 2s ran out"),
			},
		},
	})
}

func TestProvider_APlanGetsThroughBrokenConnections(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// The read's fourth and last attempt is the first with an answer.
				PreConfig: func() { b.fake.DropNext(3) },
				Config:    b.providerBlock(noWaits) + workspaceConfig,
				Check:     resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "slug", "acme"),
			},
			{
				PreConfig:   func() { b.fake.DropNext(4) },
				Config:      b.providerBlock(noWaits) + workspaceConfig,
				ExpectError: wrappedMessage("GET /2.0/workspaces/acme: attempt 4:"),
			},
		},
	})
}

func TestProvider_ACreateWhoseConnectionBreaksIsNotSentAgain(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { b.fake.DropNext(1) },
				Config: b.providerBlock(noWaits) + resourceBlock("bitbucket_repository_variable",
					fmt.Sprintf("workspace = %q", b.workspace),
					fmt.Sprintf("repository = %q", p.repository),
					`key = "SENT_ONCE"`,
					`value = "x"`,
				),
				ExpectError: wrappedMessage("connection reset by peer"),
			},
		},
	})

	assert.Equal(t, 1, b.sentCreates())
}

func TestProvider_ManyCreatesAtOnceRideOutARateLimit(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { b.fake.FailNext(http.StatusTooManyRequests, 3) },
				// Terraform creates 10 of the 12 at once.
				Config: b.providerBlock(noWaits) + resourceBlock("bitbucket_repository_variable",
					"count = 12",
					fmt.Sprintf("workspace = %q", b.workspace),
					fmt.Sprintf("repository = %q", p.repository),
					`key = "LIMITED_${count.index}"`,
					`value = "x"`,
				),
				Check: resource.TestCheckResourceAttr("bitbucket_repository_variable.test.11", "key", "LIMITED_11"),
			},
		},
	})
}

func TestProvider_ShowsBitbucketsRefusal(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "bitbucket" {
  endpoint  = %q
  email     = %q
  api_token = "revoked"
}
`,
					b.fake.URL,
					fakebitbucket.Email,
				) + workspaceConfig,
				ExpectError: regexp.MustCompile(`Error: Cannot read workspace "acme"(?s:.*)401\s+Unauthorized:\s+Invalid\s+credentials(?s:.*)The provider logged in with an API token: email from the provider\s+block,\s+api_token\s+from\s+the\s+provider\s+block\.`),
			},
		},
	})
}

func TestBackend_RefusesAWorkspaceThatIsNotEmpty(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		seed     func(b *backend)
		expected string
	}{
		{
			name: "one project",
			seed: func(b *backend) {
				seedProjects(b, "ABC")
			},
			expected: "the test workspace is not empty: acme holds the project ABC",
		},
		{
			name: "three projects, the newest first",
			seed: func(b *backend) {
				seedProjects(b, "DEF", "GHI", "ABC")
			},
			expected: "the test workspace is not empty: acme holds 3 projects, such as ABC",
		},
		{
			name: "a workspace variable",
			seed: func(b *backend) {
				b.fake.SeedWorkspaceVariable(b.seeded, fakebitbucket.NewVariable(fakebitbucket.Variable.WithKey("TOKEN")))
			},
			expected: "the test workspace is not empty: acme holds the workspace variable TOKEN",
		},
		{
			name: "a webhook and two runners",
			seed: func(b *backend) {
				b.fake.SeedWorkspaceWebhook(b.seeded, fakebitbucket.NewWebhook())
				b.fake.SeedWorkspaceRunner(b.seeded, fakebitbucket.NewRunner())
				b.fake.SeedWorkspaceRunner(b.seeded, fakebitbucket.NewRunner())
			},
			expected: "the test workspace is not empty: acme holds the webhook description-1, and 2 runners, such as runner-",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			testCase.seed(b)

			err := b.checkEmpty(t.Context())

			require.Error(t, err)
			assert.Contains(t, err.Error(), testCase.expected)
		})
	}
}

// seedProjects stores a project with each of keys in the backend's fake.
func seedProjects(b *backend, keys ...string) {
	for _, key := range keys {
		b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(key)))
	}
}

func TestWarningsRecorder_FailsTheTestOnAnApplysWarningThatIsNotAllowed(t *testing.T) {
	t.Parallel()
	server := warnedServer{
		warning: &tfprotov6.Diagnostic{
			Severity: tfprotov6.DiagnosticSeverityWarning,
			Summary:  "Bitbucket answers the variable with other values",
		},
	}
	reported := &reports{}
	recorder := warningsRecorder{
		ProviderServer: server,
		test:           reported,
		recorded:       &recordedWarnings{},
	}

	_, err := recorder.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{TypeName: "bitbucket_repository_variable"})

	require.NoError(t, err)
	assert.Equal(t, []string{"the apply of bitbucket_repository_variable warned: Bitbucket answers the variable with other values: "}, reported.errors)
}

func TestWarningsRecorder_RecordsAnAllowedWarning(t *testing.T) {
	t.Parallel()
	server := warnedServer{
		warning: &tfprotov6.Diagnostic{
			Severity: tfprotov6.DiagnosticSeverityWarning,
			Summary:  "Branch type switched off",
		},
	}
	reported := &reports{}
	recorder := warningsRecorder{
		ProviderServer: server,
		test:           reported,
		allowed:        []string{"Branch type switched off"},
		recorded:       &recordedWarnings{},
	}

	_, err := recorder.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{TypeName: "bitbucket_branch_restriction"})

	require.NoError(t, err)
	assert.Empty(t, reported.errors)
	assert.True(t, recorder.recorded.has("Branch type switched off"))
}

// warnedServer is a provider server whose applies all return warning.
type warnedServer struct {
	// ProviderServer answers every other call: nil, as the test makes none.
	tfprotov6.ProviderServer
	// warning is what each apply returns.
	warning *tfprotov6.Diagnostic
}

func (s warnedServer) ApplyResourceChange(context.Context, *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: []*tfprotov6.Diagnostic{s.warning}}, nil
}

// reports keeps what a test was failed with, in place of a *testing.T.
type reports struct {
	// errors are the messages, in order.
	errors []string
}

func (r *reports) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func TestBackend_SaysWhenItCannotCheckTheWorkspace(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	revoked, err := client.New(client.APIToken{Email: fakebitbucket.Email, Token: "revoked"}, client.WithEndpoint(b.fake.URL))
	require.NoError(t, err)
	b.client = revoked

	err = b.checkEmpty(t.Context())

	assert.EqualError(t, err, "checking that the test workspace is empty: bitbucket: GET /2.0/workspaces/acme/projects: 401 Unauthorized: Invalid credentials")
}

func TestBackend_MakesAndRemovesTheParents(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	made, err := b.makeParents()
	require.NoError(t, err)
	require.NotEmpty(t, made.environment)

	require.NoError(t, b.removeParents(made))

	// A second removal finds every parent gone, which counts as removed.
	require.NoError(t, b.removeParents(made))
	assert.NoError(t, b.checkEmpty(t.Context()))
}
