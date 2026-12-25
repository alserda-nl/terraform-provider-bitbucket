// Package testacc runs Terraform against the provider: against a fake Bitbucket of each test's own,
// or against the test workspace when BITBUCKET_TEST_WORKSPACE and a credential are in the environment.
// That workspace must hold no project, and so no repository, no pipeline variable, webhook or runner,
// and the account the tests log in with no SSH key, before the tests and after them, or the run fails.
package testacc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
	"github.com/alserda-nl/terraform-provider-bitbucket/internal/provider"
)

// envTestWorkspace names the test workspace; without it the tests run against the fake.
const envTestWorkspace = "BITBUCKET_TEST_WORKSPACE"

// checkTimeout bounds each check of the test workspace, which go test's -timeout does not cover.
const checkTimeout = 5 * time.Minute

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

	b, err := checkedTestWorkspace(workspace)
	if err != nil {
		fmt.Fprintf(os.Stderr, "testacc: no test ran: %v\n", err)
		return 1
	}

	code := 1
	made, err := b.makeParents()
	workspaceParents = made
	if err == nil {
		code = m.Run()
	} else {
		fmt.Fprintf(os.Stderr, "testacc: no test ran: %v\n", err)
	}

	if err := b.removeParents(made); err != nil {
		fmt.Fprintf(os.Stderr, "testacc: after the tests: %v\n", err)
		return 1
	}
	if err := b.waitUntilEmpty(); err != nil {
		fmt.Fprintf(os.Stderr, "testacc: after the tests: %v\n", err)
		return 1
	}

	return code
}

// waitUntilEmpty waits until the workspace is empty, as Bitbucket can show a delete late.
func (b *backend) waitUntilEmpty() error {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	if err := untilNoError(ctx, b.checkEmpty); err != nil {
		return fmt.Errorf("after the tests, within %s: %w", checkTimeout, err)
	}

	return nil
}

// eventually is a check that passes once check returns no error, called until checkTimeout runs out.
func eventually(check func(context.Context) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		return untilNoError(ctx, check)
	}
}

// untilNoError calls call through client.Verify until it returns no error, and returns its last
// error when the calls run out.
func untilNoError(ctx context.Context, call func(context.Context) error) error {
	var last error
	err := client.Verify(ctx, func(ctx context.Context) (bool, error) {
		last = call(ctx)
		return last == nil, last
	})
	if err != nil && last != nil {
		return last
	}

	return err
}

// untilShown waits until get reads an object the test made outside Terraform: Bitbucket can answer 404
// for one for a moment after its create, to a clean-up's delete too, and a new fork 403.
func untilShown(t *testing.T, get func(context.Context) error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), checkTimeout)
	defer cancel()

	require.NoError(t, untilNoError(ctx, get))
}

// checkedTestWorkspace returns the backend of the workspace BITBUCKET_TEST_WORKSPACE names, once it
// has checked that the workspace holds no project.
func checkedTestWorkspace(workspace string) (*backend, error) {
	// The test workspace is on Bitbucket's own API, where the check reads it too.
	if err := os.Unsetenv("BITBUCKET_ENDPOINT"); err != nil {
		return nil, err
	}

	b, err := testWorkspace(workspace)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	if err := b.checkEmpty(ctx); err != nil {
		return nil, err
	}

	return b, nil
}

// factories serve the provider in the tests' own process, and fail t on a warning an apply returns:
// terraform-plugin-testing checks a step's errors, but not its warnings.
func factories(t *testing.T) map[string]func() (tfprotov6.ProviderServer, error) {
	providers, _ := recordWarnings(t)

	return providers
}

// recordWarnings returns factories that record the summary of every warning a data source's
// validation, a read, a plan or an apply returns, and fail the test on an apply's warning whose
// summary is not one of allowed.
func recordWarnings(t *testing.T, allowed ...string) (map[string]func() (tfprotov6.ProviderServer, error), *recordedWarnings) {
	recorded := &recordedWarnings{}

	return map[string]func() (tfprotov6.ProviderServer, error){
		"bitbucket": func() (tfprotov6.ProviderServer, error) {
			server, err := providerserver.NewProtocol6WithError(provider.New("test")())()

			return warningsRecorder{
				ProviderServer: server,
				test:           t,
				allowed:        allowed,
				recorded:       recorded,
			}, err
		},
	}, recorded
}

// recordedWarnings are the summaries of the warnings validations, reads, plans and applies returned.
type recordedWarnings struct {
	// mutex guards summaries, as the provider's calls come in on Terraform's goroutines.
	mutex sync.Mutex
	// summaries are the warnings' summaries, in the order they came.
	summaries []string
}

// has reports whether a validation, a read, a plan or an apply warned with summary.
func (r *recordedWarnings) has(summary string) bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	return slices.Contains(r.summaries, summary)
}

// add records the warnings among diagnostics.
func (r *recordedWarnings) add(diagnostics []*tfprotov6.Diagnostic) {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == tfprotov6.DiagnosticSeverityWarning {
			r.summaries = append(r.summaries, diagnostic.Summary)
		}
	}
}

// warningsRecorder is the provider's server, recording the warnings recordWarnings names.
type warningsRecorder struct {
	// ProviderServer is the provider's own server, which answers every call.
	tfprotov6.ProviderServer
	// test is what an apply's warning not allowed fails.
	test interface {
		Errorf(format string, args ...any)
	}
	// allowed are the summaries of the warnings an apply may return.
	allowed []string
	// recorded is where the warnings go.
	recorded *recordedWarnings
}

func (s warningsRecorder) ValidateDataResourceConfig(ctx context.Context, req *tfprotov6.ValidateDataResourceConfigRequest) (*tfprotov6.ValidateDataResourceConfigResponse, error) {
	resp, err := s.ProviderServer.ValidateDataResourceConfig(ctx, req)
	if resp != nil {
		s.recorded.add(resp.Diagnostics)
	}

	return resp, err
}

func (s warningsRecorder) PlanResourceChange(ctx context.Context, req *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	resp, err := s.ProviderServer.PlanResourceChange(ctx, req)
	if resp != nil {
		s.recorded.add(resp.Diagnostics)
	}

	return resp, err
}

func (s warningsRecorder) ReadResource(ctx context.Context, req *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	resp, err := s.ProviderServer.ReadResource(ctx, req)
	if resp != nil {
		s.recorded.add(resp.Diagnostics)
	}

	return resp, err
}

func (s warningsRecorder) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	resp, err := s.ProviderServer.ApplyResourceChange(ctx, req)
	if resp != nil {
		s.recorded.add(resp.Diagnostics)
		for _, diagnostic := range resp.Diagnostics {
			if diagnostic.Severity == tfprotov6.DiagnosticSeverityWarning && !slices.Contains(s.allowed, diagnostic.Summary) {
				s.test.Errorf("the apply of %s warned: %s: %s", req.TypeName, diagnostic.Summary, diagnostic.Detail)
			}
		}
	}

	return resp, err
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
	// consumer says whether the provider blocks log in to the fake with its OAuth consumer.
	consumer bool
}

// newBackend returns the test workspace when BITBUCKET_TEST_WORKSPACE is set, with the credential
// the environment holds, and a fake of the test's own otherwise. Without TF_ACC the test skips.
func newBackend(t *testing.T) *backend {
	t.Helper()

	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("Terraform tests skipped unless env '%s' set", resource.EnvTfAcc)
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
		client.WithRateLimit(0),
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
	credential, err := provider.CredentialFromEnvironment()
	if err != nil {
		return nil, fmt.Errorf("the test workspace's credential: %w", err)
	}

	apiClient, err := client.New(credential)
	if err != nil {
		return nil, err
	}

	return &backend{workspace: workspace, client: apiClient}, nil
}

// expectedWorkspace returns the workspace bitbucket_workspace should read: the one seeded in the
// fake, so a field the fake leaves out of its answer fails a test, or the test workspace as the
// client reads it.
func (b *backend) expectedWorkspace(t *testing.T) models.Workspace {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seeded
	}

	workspace, err := b.client.Workspaces.Get(t.Context(), b.workspace)
	require.NoError(t, err)

	return *workspace
}

// checkEmpty returns an error naming what the workspace holds: its projects, which every repository
// sits in, its pipeline variables, its webhooks and its runners, and the login account's SSH keys.
func (b *backend) checkEmpty(ctx context.Context) error {
	held, err := b.held(ctx)
	if err != nil {
		return fmt.Errorf("checking that the test workspace is empty: %w", err)
	}
	if len(held) == 0 {
		return nil
	}

	return fmt.Errorf(
		"the test workspace is not empty: %s holds %s. A run stopped before its cleanup leaves the project %s with "+
			"the repository %s and repositories whose slugs start with tfacc-, projects whose keys start with TFACC_, "+
			"workspace variables whose keys start with TFACC_, and SSH keys of the login account whose labels start with "+
			"tfacc- or are empty; delete the repositories before their projects",
		b.workspace, strings.Join(held, ", and "), testProjectKey, testRepository,
	)
}

// held names what the workspace holds of what a run could leave: projects, which every repository
// sits in, workspace variables, webhooks and runners, and what the login account holds: SSH keys.
func (b *backend) held(ctx context.Context) ([]string, error) {
	projects, err := b.client.Workspaces.ListProjects(ctx, b.workspace)
	if err != nil {
		return nil, err
	}
	variables, err := b.client.Pipelines.ListWorkspaceVariables(ctx, b.workspace)
	if err != nil {
		return nil, err
	}
	webhooks, err := b.client.Webhooks.ListWorkspaceWebhooks(ctx, b.workspace)
	if err != nil {
		return nil, err
	}
	runners, err := b.client.Pipelines.ListWorkspaceRunners(ctx, b.workspace)
	if err != nil {
		return nil, err
	}
	keys, err := b.loginSSHKeys(ctx)
	if err != nil {
		return nil, err
	}

	var held []string
	held = appendHeld(held, "the project", "projects", namesOf(projects, func(p models.Project) string { return p.Key }))
	held = appendHeld(held, "the workspace variable", "workspace variables", namesOf(variables, func(v models.PipelineVariable) string { return v.Key }))
	held = appendHeld(held, "the webhook", "webhooks", namesOf(webhooks, func(w models.WebhookSubscription) string { return cmp.Or(w.Description, w.UUID) }))
	held = appendHeld(held, "the runner", "runners", namesOf(runners, func(r models.PipelineRunner) string { return r.Name }))
	held = appendHeld(held, "the login account's SSH key", "SSH keys of the login account", namesOf(keys, func(k models.SSHKey) string { return cmp.Or(k.Label, k.UUID) }))

	return held, nil
}

// loginSSHKeys returns the SSH keys of the account BITBUCKET_EMAIL names, the one the tests log in with,
// which the workspace's members show; none without the address, as with another kind of credential.
func (b *backend) loginSSHKeys(ctx context.Context) ([]models.SSHKey, error) {
	address := os.Getenv("BITBUCKET_EMAIL")
	if address == "" {
		return nil, nil
	}

	members, err := b.client.Workspaces.ListMembersByEmail(ctx, b.workspace, []string{address})
	if err != nil {
		return nil, err
	}
	if len(members) != 1 {
		return nil, errors.New("the account the tests log in with is not a member of the test workspace")
	}

	return b.client.SSH.ListKeys(ctx, members[0].User.UUID)
}

// appendHeld adds to held what a workspace holds of one kind, named one for one object and many for
// more: "the project ABC", or "3 projects, such as ABC".
func appendHeld(held []string, one, many string, names []string) []string {
	switch len(names) {
	case 0:
		return held
	case 1:
		return append(held, fmt.Sprintf("%s %s", one, names[0]))
	default:
		return append(held, fmt.Sprintf("%d %s, such as %s", len(names), many, names[0]))
	}
}

// namesOf returns the name of each of items.
func namesOf[T any](items []T, name func(T) string) []string {
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = name(item)
	}

	return names
}

// parents are the project, repository and deployment environment the variables' tests are in.
type parents struct {
	// projectKey is the project's key.
	projectKey string
	// repository is the repository's slug.
	repository string
	// environment is the deployment environment's UUID, in braces.
	environment models.UUID
	// seeded is the repository as the fake stores it, empty against the test workspace.
	seeded models.Repository
}

// The parents' names in the test workspace, which is empty before the run.
const (
	testProjectKey  = "TFACC"
	testRepository  = "tfacc"
	testEnvironment = "tfacc"
)

// The file of the parents' repository's first commit, which gives it its main branch.
const (
	testReadme        = "README.md"
	testReadmeContent = "# terraform-provider-bitbucket tests\n"
)

// workspaceParents are the parents TestMain made in the test workspace, which every test shares with
// keys of its own; nil against the fake.
//
//nolint:gochecknoglobals // made once per run by TestMain, read by the tests
var workspaceParents *parents

// againstTestWorkspace reports whether the run is against the test workspace rather than the fake.
func (b *backend) againstTestWorkspace() bool {
	return b.fake == nil
}

// parents returns the parents the test's variables go in: those TestMain made in the test workspace,
// or a project, repository and environment seeded in the test's own fake.
func (b *backend) parents(t *testing.T) parents {
	t.Helper()

	if b.againstTestWorkspace() {
		require.NotNil(t, workspaceParents, "TestMain made no parents in the test workspace")
		return *workspaceParents
	}

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(testProjectKey)))
	repository := b.fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(testRepository),
	))
	environment := b.fake.SeedEnvironment(repository, fakebitbucket.NewEnvironment(fakebitbucket.Environment.WithName(testEnvironment)))
	b.fake.SeedCommit(repository, models.CommitFiles{Files: map[string]string{testReadme: testReadmeContent}})

	return parents{
		projectKey:  project.Key,
		repository:  repository.Slug,
		environment: environment.UUID,
		seeded:      repository,
	}
}

// makeParents makes the parents in the test workspace, each once the one before it reads back: a
// repository's create is refused in a project Bitbucket does not show yet, and a new repository's
// endpoints can answer 404. It returns what it made, for removeParents, also when a step fails.
func (b *backend) makeParents() (*parents, error) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	made := &parents{}

	_, err := b.client.Projects.Create(ctx, b.workspace, models.ProjectRequest{
		Key:       testProjectKey,
		Name:      "terraform-provider-bitbucket tests",
		IsPrivate: true,
	})
	if err != nil {
		return made, fmt.Errorf("making the tests' project: %w", err)
	}
	made.projectKey = testProjectKey

	err = untilNoError(ctx, func(ctx context.Context) error {
		_, err := b.client.Projects.Get(ctx, b.workspace, testProjectKey)
		return err
	})
	if err != nil {
		return made, fmt.Errorf("reading the tests' project back: %w", err)
	}

	_, err = b.client.Repositories.Create(ctx, b.workspace, testRepository, models.RepositoryRequest{
		SCM:       "git",
		IsPrivate: true,
		Project:   &models.ProjectKey{Key: testProjectKey},
	})
	if err != nil {
		return made, fmt.Errorf("making the tests' repository: %w", err)
	}
	made.repository = testRepository

	err = untilNoError(ctx, func(ctx context.Context) error {
		_, err := b.client.Repositories.Get(ctx, b.workspace, testRepository)
		return err
	})
	if err != nil {
		return made, fmt.Errorf("reading the tests' repository back: %w", err)
	}

	err = untilNoError(ctx, func(ctx context.Context) error {
		_, err := b.client.Source.CommitFiles(ctx, b.workspace, testRepository, models.CommitFiles{
			Files: map[string]string{testReadme: testReadmeContent},
		})
		return err
	})
	if err != nil {
		return made, fmt.Errorf("committing the tests' repository's first file: %w", err)
	}

	environment, err := b.client.Deployments.CreateEnvironment(ctx, b.workspace, testRepository, models.DeploymentEnvironmentRequest{
		Name:            testEnvironment,
		EnvironmentType: models.DeploymentEnvironmentTypeName{Name: models.DeploymentEnvironmentTypeTest},
	})
	if err != nil {
		return made, fmt.Errorf("making the tests' environment: %w", err)
	}
	made.environment = environment.UUID

	return made, nil
}

// removeParents deletes what makeParents made, the environment first and the project last, which
// Bitbucket refuses with 403 while it still shows the repository in it. A 404 counts as deleted.
func (b *backend) removeParents(made *parents) error {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	if made.environment != "" {
		if err := b.client.Deployments.DeleteEnvironment(ctx, b.workspace, made.repository, made.environment); err != nil && !errors.Is(err, client.ErrNotFound) {
			return fmt.Errorf("deleting the tests' environment: %w", err)
		}
	}
	if made.repository != "" {
		if err := b.client.Repositories.Delete(ctx, b.workspace, made.repository); err != nil && !errors.Is(err, client.ErrNotFound) {
			return fmt.Errorf("deleting the tests' repository: %w", err)
		}
	}
	if made.projectKey == "" {
		return nil
	}

	return client.Verify(ctx, func(ctx context.Context) (bool, error) {
		err := b.client.Projects.Delete(ctx, b.workspace, made.projectKey)
		var apiErr *client.APIError
		switch {
		case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden:
			// Not wrapped, so Verify tries again: the repository's delete has not shown yet.
			return false, fmt.Errorf("the tests' project still holds the repository: %s", err.Error())
		case errors.Is(err, client.ErrNotFound):
			return true, nil
		}

		return err == nil, err
	})
}

// providerBlock returns the provider block with arguments added, one a line. Against the fake it has
// the fake's address and made-up API token, so the shell running the tests changes nothing; against
// the test workspace no credential, which stays in the environment: a test run can print its block.
func (b *backend) providerBlock(arguments ...string) string {
	block := "provider \"bitbucket\" {\n"
	if !b.againstTestWorkspace() {
		login := fmt.Sprintf("  email     = %q\n  api_token = %q\n", fakebitbucket.Email, fakebitbucket.APIToken)
		if b.consumer {
			login = fmt.Sprintf("  oauth_client_id     = %q\n  oauth_client_secret = %q\n", fakebitbucket.OAuthKey, fakebitbucket.OAuthSecret)
		}

		block += fmt.Sprintf("  endpoint = %q\n%s  requests_per_second = 0\n", b.fake.URL, login)
	}
	for _, argument := range arguments {
		block += "  " + argument + "\n"
	}

	return block + "}\n"
}

// asConsumer returns the backend with provider blocks that log in with the fake's OAuth consumer.
func (b *backend) asConsumer() *backend {
	consumer := *b
	consumer.consumer = true

	return &consumer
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
