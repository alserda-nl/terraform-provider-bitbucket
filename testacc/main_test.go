// Package testacc runs Terraform against the provider: against a fake Bitbucket of each test's own by
// default, and against the test workspace when BITBUCKET_TEST_WORKSPACE and a credential are in the
// environment. That workspace must be empty when the tests start, and is empty again once they end.
package testacc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
	"github.com/alserda-nl/terraform-provider-bitbucket/internal/provider"
)

// envTestWorkspace names the test workspace; without it the tests run against the fake.
const envTestWorkspace = "BITBUCKET_TEST_WORKSPACE"

// TestMain runs the tests, and against the test workspace checks that it is empty before them and
// waits until it is empty again after them. Without TF_ACC the tests skip, and nothing reads Bitbucket.
func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run runs the tests and returns their exit code, or 1 when the test workspace cannot be checked or
// is not empty, before the tests or after them.
func run(m *testing.M) int {
	workspace := os.Getenv(envTestWorkspace)
	if os.Getenv(resource.EnvTfAcc) == "" || workspace == "" {
		return m.Run()
	}

	b, err := emptyTestWorkspace(workspace)
	if err != nil {
		fmt.Fprintf(os.Stderr, "testacc: no test ran: %v\n", err)
		return 1
	}

	code := m.Run()

	err = client.Verify(context.Background(), func(ctx context.Context) (bool, error) {
		err := b.checkEmpty(ctx)
		return err == nil, err
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "testacc: after the tests: %v\n", err)
		return 1
	}

	return code
}

// emptyTestWorkspace returns the backend of the workspace BITBUCKET_TEST_WORKSPACE names, once it has
// checked that the workspace is empty.
func emptyTestWorkspace(workspace string) (*backend, error) {
	// The test workspace is on Bitbucket's own API, where the check reads it too.
	if err := os.Unsetenv("BITBUCKET_ENDPOINT"); err != nil {
		return nil, err
	}

	b, err := testWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	if err := b.checkEmpty(context.Background()); err != nil {
		return nil, err
	}

	return b, nil
}

// factories serve the provider in the tests' own process.
func factories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"bitbucket": providerserver.NewProtocol6WithError(provider.New("test")()),
	}
}

// backend is where a test's Terraform runs go: a fake Bitbucket of the test's own, or the test workspace.
type backend struct {
	// workspace is the slug of the workspace the test reads and writes in.
	workspace string
	// fake is the test's fake Bitbucket, nil against the test workspace.
	fake *fakebitbucket.Server
	// seeded is the workspace seeded in the fake, empty against the test workspace.
	seeded models.Workspace
	// client reads the workspace for the check that it is empty and for a test's expected values.
	client *client.Client
}

// newBackend returns the test workspace when BITBUCKET_TEST_WORKSPACE is set, with the credential
// the environment holds, and a fake of the test's own otherwise. Without TF_ACC the test skips.
func newBackend(t *testing.T) *backend {
	t.Helper()

	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("Acceptance tests skipped unless env '%s' set", resource.EnvTfAcc)
	}

	workspace := os.Getenv(envTestWorkspace)
	if workspace == "" {
		return newFake(t)
	}

	b, err := testWorkspace(workspace)
	require.NoError(t, err)

	return b
}

// newFake returns a fake Bitbucket of the test's own, with one workspace, acme, and skips the test
// when the run is against the test workspace: a test only the fake can run, such as one with a
// credential Bitbucket refuses, starts with it.
func newFake(t *testing.T) *backend {
	t.Helper()

	if os.Getenv(envTestWorkspace) != "" {
		t.Skip("runs against the fake Bitbucket only")
	}

	fake := fakebitbucket.New(t)
	workspace := fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))

	apiClient, err := client.New(
		client.APIToken{Email: fakebitbucket.Email, Token: fakebitbucket.APIToken},
		client.WithEndpoint(fake.URL),
	)
	require.NoError(t, err)

	return &backend{
		workspace: workspace.Slug,
		fake:      fake,
		seeded:    workspace,
		client:    apiClient,
	}
}

// testWorkspace returns the backend of the workspace BITBUCKET_TEST_WORKSPACE names, which reads it
// with the credential the environment holds, the one the tests' Terraform runs take.
func testWorkspace(workspace string) (*backend, error) {
	credential, err := environmentCredential()
	if err != nil {
		return nil, err
	}

	apiClient, err := client.New(credential)
	if err != nil {
		return nil, err
	}

	return &backend{workspace: workspace, client: apiClient}, nil
}

// environmentCredential returns the API token or the OAuth consumer the environment holds, and refuses
// both, or half of one, as the provider refuses them.
func environmentCredential() (client.Credential, error) {
	email, token := os.Getenv("BITBUCKET_EMAIL"), os.Getenv("BITBUCKET_API_TOKEN")
	key, secret := os.Getenv("BITBUCKET_OAUTH_CLIENT_ID"), os.Getenv("BITBUCKET_OAUTH_CLIENT_SECRET")

	switch {
	case (email != "" || token != "") && (key != "" || secret != ""):
		return nil, errors.New("two credentials: the environment sets both an API token (BITBUCKET_EMAIL and " +
			"BITBUCKET_API_TOKEN) and an OAuth consumer (BITBUCKET_OAUTH_CLIENT_ID and BITBUCKET_OAUTH_CLIENT_SECRET), " +
			"which the provider refuses too; keep one")
	case email != "" && token != "":
		return client.APIToken{Email: email, Token: token}, nil
	case key != "" && secret != "":
		return client.OAuthConsumer{Key: key, Secret: secret}, nil
	}

	return nil, errors.New("BITBUCKET_TEST_WORKSPACE is set without a whole credential: set BITBUCKET_EMAIL and " +
		"BITBUCKET_API_TOKEN, or BITBUCKET_OAUTH_CLIENT_ID and BITBUCKET_OAUTH_CLIENT_SECRET")
}

// expectedWorkspace returns the workspace bitbucket_workspace should read: the one seeded in the
// fake, so a field the fake leaves out of its answer fails a test, or the test workspace as the
// client reads it.
func (b *backend) expectedWorkspace(t *testing.T) models.Workspace {
	t.Helper()

	if b.fake != nil {
		return b.seeded
	}

	workspace, err := b.client.Workspaces.Get(t.Context(), b.workspace)
	require.NoError(t, err)

	return *workspace
}

// checkEmpty returns an error naming what the workspace holds of what the tests may not start with:
// a repository, project, workspace webhook, pipeline variable or runner. It lists the projects, which
// every repository sits in; a resource whose tests make another kind of object adds its list here.
func (b *backend) checkEmpty(ctx context.Context) error {
	projects, err := b.client.Workspaces.ListProjects(ctx, b.workspace)
	if err != nil {
		return fmt.Errorf("checking that the test workspace is empty: %w", err)
	}

	switch len(projects) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("the test workspace is not empty: %s holds the project %s", b.workspace, projects[0].Key)
	default:
		return fmt.Errorf("the test workspace is not empty: %s holds %d projects, such as %s", b.workspace, len(projects), projects[0].Key)
	}
}

// providerBlock returns the provider block with arguments added, one a line. Against the fake it has
// the fake's address and made-up API token, so the shell running the tests changes nothing; against
// the test workspace no credential, which stays in the environment: a test run can print its block.
func (b *backend) providerBlock(arguments ...string) string {
	block := "provider \"bitbucket\" {\n"
	if b.fake != nil {
		block += fmt.Sprintf("  endpoint  = %q\n  email     = %q\n  api_token = %q\n", b.fake.URL, fakebitbucket.Email, fakebitbucket.APIToken)
	}
	for _, argument := range arguments {
		block += "  " + argument + "\n"
	}

	return block + "}\n"
}

// endpointBlock returns a provider block that names only the fake's address, for the tests that take
// the credential from the environment.
func (b *backend) endpointBlock() string {
	return fmt.Sprintf("provider \"bitbucket\" {\n  endpoint = %q\n}\n", b.fake.URL)
}

// setEnvironment sets the provider's environment variables for the test, "" for one the shell running
// it must not set. A test that calls it cannot run in parallel.
func setEnvironment(t *testing.T, environment map[string]string) {
	t.Helper()

	for name, value := range environment {
		t.Setenv(name, value)
	}
}
