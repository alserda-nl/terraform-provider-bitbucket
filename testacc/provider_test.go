package testacc

import (
	"fmt"
	"regexp"
	"testing"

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
		ProtoV6ProviderFactories: factories(),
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
		ProtoV6ProviderFactories: factories(),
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
		ProtoV6ProviderFactories: factories(),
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
				ProtoV6ProviderFactories: factories(),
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
		ProtoV6ProviderFactories: factories(),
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
		ProtoV6ProviderFactories: factories(),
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
		ProtoV6ProviderFactories: factories(),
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

func TestProvider_ShowsBitbucketsRefusal(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(),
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
				ExpectError: regexp.MustCompile(`Error: Cannot read workspace "acme"(?s:.*)401\s+Unauthorized:\s+Invalid\s+credentials`),
			},
		},
	})
}

func TestBackend_RefusesAWorkspaceThatIsNotEmpty(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		keys     []string
		expected string
	}{
		{
			name:     "one project",
			keys:     []string{"ABC"},
			expected: "the test workspace is not empty: acme holds the project ABC",
		},
		{
			name:     "three projects, the newest first",
			keys:     []string{"DEF", "GHI", "ABC"},
			expected: "the test workspace is not empty: acme holds 3 projects, such as ABC",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			for _, key := range testCase.keys {
				b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(key)))
			}

			err := b.checkEmpty(t.Context())

			assert.EqualError(t, err, testCase.expected)
		})
	}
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
