package testacc

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The test data sources' addresses in the configuration.
const (
	oidcConfigAddress = "data.bitbucket_pipeline_oidc_config.test"
	oidcKeysAddress   = "data.bitbucket_pipeline_oidc_config_keys.test"
)

// unknownWorkspaceUUID is a UUID no workspace has.
const unknownWorkspaceUUID = "{11111111-2222-4333-8444-555555555555}"

func TestPipelineOIDCDataSources_ReadTheWorkspacesConfigurationAndKeys(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		workspace func(*testing.T, *backend) string
	}{
		{
			name: "by its slug",
			workspace: func(_ *testing.T, b *backend) string {
				return b.workspace
			},
		},
		{
			name: "by its UUID, with the issuer still naming the slug",
			workspace: func(t *testing.T, b *backend) string {
				return b.expectedWorkspace(t).UUID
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
						Config: b.providerBlock() + oidcConfig(testCase.workspace(t, b)),
						Check:  b.oidcDataSourcesAreTheWorkspaces(),
					},
				},
			})
		})
	}
}

func TestPipelineOIDCDataSources_ReadWithoutACredential(t *testing.T) {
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
				Config: b.endpointBlock() + oidcConfig(b.workspace),
				Check:  b.oidcDataSourcesAreTheWorkspaces(),
			},
		},
	})
}

func TestPipelineOIDCDataSources_NameAWorkspaceThatIsNotThere(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		dataSource    string
		expectedError string
	}{
		{
			name:          "the configuration",
			dataSource:    "bitbucket_pipeline_oidc_config",
			expectedError: "Cannot read the OpenID Connect configuration of workspace",
		},
		{
			name:          "the keys",
			dataSource:    "bitbucket_pipeline_oidc_config_keys",
			expectedError: "Cannot read the OpenID Connect keys of workspace",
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
						Config: fmt.Sprintf("%sdata %q \"test\" {\n  workspace = %q\n}\n", b.providerBlock(), testCase.dataSource, unknownWorkspaceUUID),
						ExpectError: regexp.MustCompile(fmt.Sprintf(
							"%s(?s:.*)%s",
							wrappedMessage(fmt.Sprintf("Error: %s %s", testCase.expectedError, unknownWorkspaceUUID)),
							wrappedMessage("404 Not Found: Resource not found"),
						)),
					},
				},
			})
		})
	}
}

func TestPipelineOIDCDataSources_RefuseAWorkspaceInCapitals(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.providerBlock() + oidcConfig("ACME"),
				PlanOnly:    true,
				ExpectError: wrappedMessage(`a workspace's slug and UUID are lowercase, such as "acme".`),
			},
		},
	})
}

// oidcConfig is both test OpenID Connect data sources of workspace, with an output of the keys that is
// not marked sensitive, which Terraform refuses for a sensitive value.
func oidcConfig(workspace string) string {
	return fmt.Sprintf(`data "bitbucket_pipeline_oidc_config" "test" {
  workspace = %[1]q
}

data "bitbucket_pipeline_oidc_config_keys" "test" {
  workspace = %[1]q
}

output "keys" {
  value = data.bitbucket_pipeline_oidc_config_keys.test.keys
}
`, workspace)
}

// oidcDataSourcesAreTheWorkspaces checks that both OpenID Connect data sources hold what the client reads
// for the test's workspace by its slug. Its errors name the attribute, never a value.
func (b *backend) oidcDataSourcesAreTheWorkspaces() resource.TestCheckFunc {
	return func(state *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		configuration, err := b.client.Pipelines.GetOIDCConfiguration(ctx, b.workspace)
		if err != nil {
			return err
		}

		keys, err := b.client.Pipelines.GetOIDCKeys(ctx, b.workspace)
		if err != nil {
			return err
		}

		config := state.RootModule().Resources[oidcConfigAddress].Primary.Attributes
		expected := map[string]string{
			"oidc_config": string(configuration.Raw),
			"issuer":      configuration.Issuer,
			"jwks_uri":    configuration.JWKSURI,
		}

		for name, value := range expected {
			if value == "" || config[name] != value {
				return fmt.Errorf("the configuration's %s is not the one Bitbucket answers", name)
			}
		}

		read := state.RootModule().Resources[oidcKeysAddress].Primary.Attributes["keys"]
		if len(keys.Keys) == 0 || read != string(keys.Raw) {
			return fmt.Errorf("the keys are not the %d Bitbucket answers", len(keys.Keys))
		}

		return nil
	}
}
