package testacc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// runnerAddress is the test runner's address in the configuration.
const runnerAddress = "bitbucket_workspace_runner.test"

func TestWorkspaceRunner_IsImportedUpdatedAndDeleted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	runner := b.addRunnerOutside(t, "tfacc build", "self.hosted", "linux", "tfacc.one")
	updated := b.runnerConfig(b.workspace, "tfacc deploy", `["linux", "self.hosted", "tfacc.two", "tfacc.three"]`)
	heldAsUpdated := b.runnerHolds(runner.UUID, func(held *models.PipelineRunner) error {
		return errors.Join(
			expect(held.Name == "tfacc deploy", fmt.Sprintf("the new name, not %s", held.Name)),
			expect(sameLabels(held.Labels, "self.hosted", "linux", "tfacc.two", "tfacc.three"), fmt.Sprintf("the new labels, not %v", held.Labels)),
		)
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.runnerGone(runner.UUID),
		Steps: []resource.TestStep{
			{
				Config: b.runnerConfig(b.workspace, "tfacc build", `["self.hosted", "linux", "tfacc.one"]`) + b.runnerImport(runner.UUID),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(runnerAddress, plancheck.ResourceActionNoop)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(runnerAddress, "uuid", runner.UUID),
					resource.TestCheckResourceAttr(runnerAddress, "oauth_client_id", runner.OAuthClient.ID),
					resource.TestCheckResourceAttr(runnerAddress, "labels.#", "3"),
				),
			},
			{
				Config: updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(runnerAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(runnerAddress, "oauth_client_id", runner.OAuthClient.ID),
					heldAsUpdated,
				),
			},
			{
				// Changed outside Terraform, the runner gets the configuration's name and labels back.
				PreConfig: func() { b.changeRunnerOutside(t, runner.UUID) },
				Config:    updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(runnerAddress, plancheck.ResourceActionUpdate)},
				},
				Check: heldAsUpdated,
			},
		},
	})
}

func TestWorkspaceRunner_RefusesToCreateARunnerAndSaysWhy(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.runnerConfig(b.workspace, "tfacc refused", `["self.hosted", "linux"]`),
				ExpectError: wrappedMessage("keeps no secret in state. Create the runner in Bitbucket and import it"),
			},
		},
	})
}

func TestWorkspaceRunner_AsksForAnImportOfANewRunnerOnceItsRunnerIsDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	runner := b.addRunnerOutside(t, "tfacc deleted", "self.hosted", "linux")
	config := b.runnerConfig(b.workspace, "tfacc deleted", `["self.hosted", "linux"]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.runnerGone(runner.UUID),
		Steps: []resource.TestStep{
			{
				Config: config + b.runnerImport(runner.UUID),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Pipelines.DeleteWorkspaceRunner(t.Context(), b.workspace, runner.UUID))
					require.NoError(t, b.runnerGone(runner.UUID)(nil))
				},
				Config:      config,
				ExpectError: wrappedMessage("Cannot create a runner"),
			},
		},
	})
}

func TestWorkspaceRunner_RefusesToMoveARunnerToAnotherWorkspace(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	other := b.fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("other")))
	runner := b.addRunnerOutside(t, "tfacc moved", "self.hosted", "linux")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.runnerGone(runner.UUID),
		Steps: []resource.TestStep{
			{
				Config:             b.runnerConfig(b.workspace, "tfacc moved", `["self.hosted", "linux"]`),
				ResourceName:       runnerAddress,
				ImportState:        true,
				ImportStateId:      fmt.Sprintf("%s/%s", b.workspace, runner.UUID),
				ImportStatePersist: true,
			},
			{
				Config:      b.runnerConfig(other.Slug, "tfacc moved", `["self.hosted", "linux"]`),
				ExpectError: wrappedMessage("Cannot move a runner to another workspace"),
			},
		},
	})
}

func TestWorkspaceRunner_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	cases := []struct {
		name       string
		runnerName string
		labels     string
		expected   string
	}{
		{
			name:       "an empty name",
			runnerName: "",
			labels:     `["self.hosted", "linux"]`,
			expected:   `name\s+is\s+empty`,
		},
		{
			name:       "a name of 26 emoji",
			runnerName: strings.Repeat("\U0001F600", 26),
			labels:     `["self.hosted", "linux"]`,
			expected:   `52\s+characters\s+long`,
		},
		{
			name:       "labels without self.hosted",
			runnerName: "tfacc refused",
			labels:     `["linux"]`,
			expected:   `does\s+not\s+hold\s+self\.hosted`,
		},
		{
			name:       "labels without a platform",
			runnerName: "tfacc refused",
			labels:     `["self.hosted"]`,
			expected:   `holds\s+no\s+platform\s+label`,
		},
		{
			name:       "two platform labels",
			runnerName: "tfacc refused",
			labels:     `["self.hosted", "windows", "linux"]`,
			expected:   `platform\s+labels\s+linux\s+and\s+windows`,
		},
		{
			name:       "a custom label with a capital",
			runnerName: "tfacc refused",
			labels:     `["self.hosted", "linux", "Build"]`,
			expected:   `holds\s+"Build";\s+a\s+custom\s+label`,
		},
		{
			name:       "eleven custom labels",
			runnerName: "tfacc refused",
			labels:     `["self.hosted", "linux", "c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9", "c10"]`,
			expected:   `holds\s+11\s+custom\s+labels`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.runnerConfig(b.workspace, testCase.runnerName, testCase.labels),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(testCase.expected),
					},
				},
			})
		})
	}
}

// runnerConfig is the test runner in workspace, with name and labels, these in HCL.
func (b *backend) runnerConfig(workspace, name, labels string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) + resourceBlock(
		"bitbucket_workspace_runner",
		fmt.Sprintf("workspace = %q", workspace),
		fmt.Sprintf("name = %q", name),
		fmt.Sprintf("labels = %s", labels),
	)
}

// runnerImport is an import block of the workspace's runner at uuid into the test runner.
func (b *backend) runnerImport(uuid string) string {
	return fmt.Sprintf("import {\n  to = %s\n  id = %q\n}\n", runnerAddress, fmt.Sprintf("%s/%s", b.workspace, uuid))
}

// addRunnerOutside creates a runner outside Terraform, as the provider only imports runners, waits
// until it shows and deletes it after the test.
func (b *backend) addRunnerOutside(t *testing.T, name string, labels ...string) models.PipelineRunner {
	t.Helper()

	request := models.PipelineRunnerRequest{
		Name:   name,
		Labels: labels,
	}
	created, err := b.client.Pipelines.CreateWorkspaceRunner(t.Context(), b.workspace, request)
	require.NoError(t, err)
	t.Cleanup(func() {
		err := b.client.Pipelines.DeleteWorkspaceRunner(context.Background(), b.workspace, created.UUID)
		if err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing runner %s: %v", created.UUID, err)
		}
	})
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Pipelines.GetWorkspaceRunner(ctx, b.workspace, created.UUID)
		return err
	})

	return *created
}

// changeRunnerOutside renames the runner at uuid and drops its custom labels outside Terraform, and
// waits until Bitbucket shows the change.
func (b *backend) changeRunnerOutside(t *testing.T, uuid string) {
	t.Helper()

	changed := models.PipelineRunnerRequest{
		Name:   "tfacc changed",
		Labels: []string{"self.hosted", "linux"},
	}
	_, err := b.client.Pipelines.UpdateWorkspaceRunner(t.Context(), b.workspace, uuid, changed)
	require.NoError(t, err)
	untilShown(t, func(ctx context.Context) error {
		held, err := b.client.Pipelines.GetWorkspaceRunner(ctx, b.workspace, uuid)
		if err != nil {
			return err
		}

		return expect(held.Name == changed.Name, "the name changed outside Terraform")
	})
}

// runnerHolds checks the runner Bitbucket holds at uuid.
func (b *backend) runnerHolds(uuid string, check func(*models.PipelineRunner) error) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		held, err := b.client.Pipelines.GetWorkspaceRunner(ctx, b.workspace, uuid)
		if err != nil {
			return err
		}

		return check(held)
	})
}

// runnerGone checks that Bitbucket holds no runner at uuid.
func (b *backend) runnerGone(uuid string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		_, err := b.client.Pipelines.GetWorkspaceRunner(ctx, b.workspace, uuid)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		return errors.New("the runner is still there")
	})
}

// sameLabels reports whether labels are expected, in any order.
func sameLabels(labels []string, expected ...string) bool {
	return slices.Equal(slices.Sorted(slices.Values(labels)), slices.Sorted(slices.Values(expected)))
}
