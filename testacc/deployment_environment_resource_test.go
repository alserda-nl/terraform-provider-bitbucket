package testacc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// environmentAddress is the test environment's address in the configuration.
const environmentAddress = "bitbucket_deployment_environment.test"

func TestDeploymentEnvironment_IsCreatedRenamedImportedAndDestroyed(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	var uuid string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.environmentGone(t, p.repository, &uuid),
		Steps: []resource.TestStep{
			{
				Config: b.environmentConfig(p.repository, `name = "TFACC Review"`, `environment_type = "Test"`, "restrictions = { admin_only = true }"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(environmentAddress, "slug", "tfacc-review"),
					resource.TestCheckResourceAttr(environmentAddress, "hidden", "false"),
					resource.TestMatchResourceAttr(environmentAddress, "uuid", regexp.MustCompile(`^\{[0-9a-f-]{36}\}$`)),
					keptIn(environmentAddress, "uuid", &uuid),
					b.environmentHolds(t, p.repository, &uuid, "TFACC Review", models.DeploymentEnvironmentTypeTest, true),
				),
			},
			{
				// A rename keeps the UUID and the restrictions, and moves the slug.
				Config: b.environmentConfig(p.repository, `name = "TFACC Renamed"`, `environment_type = "Test"`, "restrictions = { admin_only = true }"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(environmentAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(environmentAddress, "slug", "tfacc-renamed"),
					resource.TestCheckResourceAttrPtr(environmentAddress, "uuid", &uuid),
					b.environmentHolds(t, p.repository, &uuid, "TFACC Renamed", models.DeploymentEnvironmentTypeTest, true),
				),
			},
			{
				// Left out, the restrictions let every member deploy again.
				Config: b.environmentConfig(p.repository, `name = "TFACC Renamed"`, `environment_type = "Test"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(environmentAddress, "restrictions.admin_only", "false"),
					b.environmentHolds(t, p.repository, &uuid, "TFACC Renamed", models.DeploymentEnvironmentTypeTest, false),
				),
			},
			{
				ResourceName:                         environmentAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateIdFunc: func(*terraform.State) (string, error) {
					return b.workspace + "/" + p.repository + "/" + uuid, nil
				},
			},
			{
				ResourceName:                         environmentAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateId:                        b.workspace + "/" + p.repository + "/TFACC Renamed",
			},
		},
	})
}

func TestDeploymentEnvironment_ReplacesAnEnvironmentWhoseTypeChanges(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	var uuid string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.environmentConfig(p.repository, `name = "TFACC Type"`, `environment_type = "Test"`),
				Check:  keptIn(environmentAddress, "uuid", &uuid),
			},
			{
				Config: b.environmentConfig(p.repository, `name = "TFACC Type"`, `environment_type = "Staging"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(environmentAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					b.environmentGone(t, p.repository, &uuid),
					keptIn(environmentAddress, "uuid", &uuid),
					b.environmentHolds(t, p.repository, &uuid, "TFACC Type", models.DeploymentEnvironmentTypeStaging, false),
				),
			},
		},
	})
}

func TestDeploymentEnvironment_ShowsAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	config := b.environmentConfig(p.repository, `name = "TFACC Outside"`, `environment_type = "Staging"`)
	var uuid string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  keptIn(environmentAddress, "uuid", &uuid),
			},
			{
				PreConfig: func() {
					b.changeEnvironmentOutside(t, p.repository, uuid, "TFACC Outside Renamed", true)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(environmentAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.environmentHolds(t, p.repository, &uuid, "TFACC Outside", models.DeploymentEnvironmentTypeStaging, false),
			},
			{
				PreConfig: func() {
					b.removeEnvironment(t, p.repository, uuid)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(environmentAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestDeploymentEnvironment_NamesTheImportIDOfANameWhoseSlugBitbucketHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	taken := b.createEnvironmentOutside(t, p.repository, "TFACC Taken")
	b.hideFromTwoLists(*taken)

	// Slugs are unique regardless of case, so tfacc taken has the slug of TFACC Taken.
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.environmentConfig(p.repository, `name = "tfacc taken"`, `environment_type = "Test"`),
				ExpectError: regexp.MustCompile(fmt.Sprintf(
					`(?s)Bitbucket already has the deployment environment tfacc taken.*terraform import\s+'bitbucket_deployment_environment.<name>'\s+'%s'`,
					regexp.QuoteMeta(b.workspace+"/"+p.repository+"/"+taken.UUID),
				)),
			},
		},
	})
}

func TestDeploymentEnvironment_TakesOverAHiddenDefaultOfItsType(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	repository := "tfacc-takeover"
	b.createRepositoryOutside(t, p, repository, "")
	defaults := b.switchPipelinesOn(t, repository)
	production, found := environmentNamed(defaults, models.DeploymentEnvironmentTypeProduction)
	require.True(t, found, "Bitbucket made no hidden Production environment")
	uuid := production.UUID

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// The hidden Staging is of another type, so the create does not take it over.
				Config:      b.environmentConfig(repository, `name = "Staging"`, `environment_type = "Test"`),
				ExpectError: wrappedMessage("one of the hidden environments Bitbucket adds when pipelines are switched on, of the type Staging"),
			},
			{
				PreConfig: func() { b.hideFromTwoLists(production) },
				Config:    b.environmentConfig(repository, `name = "production"`, `environment_type = "Production"`, "restrictions = { admin_only = true }"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(environmentAddress, "uuid", uuid),
					resource.TestCheckResourceAttr(environmentAddress, "slug", "production"),
					resource.TestCheckResourceAttr(environmentAddress, "hidden", "true"),
					b.environmentHolds(t, repository, &uuid, "production", models.DeploymentEnvironmentTypeProduction, true),
				),
			},
		},
	})
}

func TestDeploymentEnvironment_RefusesANameOrTypeBitbucketRefuses(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	cases := []struct {
		name          string
		arguments     []string
		expectedError *regexp.Regexp
	}{
		{
			name:          "a slash in the name",
			arguments:     []string{`name = "TFACC/Review"`, `environment_type = "Test"`},
			expectedError: wrappedMessage("must hold only letters, digits, spaces, dashes and underscores"),
		},
		{
			name:          "a type in lower case",
			arguments:     []string{`name = "TFACC Review"`, `environment_type = "test"`},
			expectedError: wrappedMessage("value must be one of:"),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.environmentConfig("tfacc", testCase.arguments...),
						PlanOnly:    true,
						ExpectError: testCase.expectedError,
					},
				},
			})
		})
	}
}

// environmentConfig returns the provider block and an environment named test in the repository, with
// its arguments added one a line.
func (b *backend) environmentConfig(repository string, arguments ...string) string {
	lines := append([]string{fmt.Sprintf("workspace = %q", b.workspace), fmt.Sprintf("repository = %q", repository)}, arguments...)

	return b.providerBlock() + resourceBlock("bitbucket_deployment_environment", lines...)
}

// environmentHolds checks that Bitbucket holds the environment with the UUID uuid points at, with the
// name, type and restrictions given, waiting while it shows an older version.
func (b *backend) environmentHolds(t *testing.T, repository string, uuid *string, name, environmentType string, adminOnly bool) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		environment, err := b.client.Deployments.GetEnvironment(ctx, b.workspace, repository, *uuid)
		switch {
		case err != nil:
			return err
		case environment.Name != name || environment.EnvironmentType.Name != environmentType || environment.Restrictions.AdminOnly != adminOnly:
			return fmt.Errorf("Bitbucket holds the environment as %q, %s, admin only %t", environment.Name, environment.EnvironmentType.Name, environment.Restrictions.AdminOnly)
		}

		return nil
	})
}

// environmentGone checks that Bitbucket holds no environment with the UUID uuid points at, waiting
// while it still shows one.
func (b *backend) environmentGone(t *testing.T, repository string, uuid *string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		_, err := b.client.Deployments.GetEnvironment(ctx, b.workspace, repository, *uuid)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}

		return fmt.Errorf("Bitbucket still holds the environment %s: %v", *uuid, err)
	})
}

// changeEnvironmentOutside renames the environment and sets its restrictions outside Terraform, and
// waits until Bitbucket shows the change, which it answers with 202.
func (b *backend) changeEnvironmentOutside(t *testing.T, repository, uuid, name string, adminOnly bool) {
	t.Helper()

	err := b.client.Deployments.UpdateEnvironment(t.Context(), b.workspace, repository, uuid, models.DeploymentEnvironmentChange{
		Name:         &name,
		Restrictions: &models.DeploymentEnvironmentRestrictionsRequest{AdminOnly: adminOnly},
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), checkTimeout)
	defer cancel()

	err = untilNoError(ctx, func(ctx context.Context) error {
		environment, err := b.client.Deployments.GetEnvironment(ctx, b.workspace, repository, uuid)
		switch {
		case err != nil:
			return err
		case environment.Name != name || environment.Restrictions.AdminOnly != adminOnly:
			return errors.New("Bitbucket does not show the change yet")
		}

		return nil
	})
	require.NoError(t, err)
}

// removeEnvironment deletes the environment outside Terraform and waits until Bitbucket no longer
// shows it.
func (b *backend) removeEnvironment(t *testing.T, repository, uuid string) {
	t.Helper()

	require.NoError(t, b.client.Deployments.DeleteEnvironment(t.Context(), b.workspace, repository, uuid))
	require.NoError(t, b.environmentGone(t, repository, &uuid)(nil))
}

// createEnvironmentOutside makes a Test environment named name outside Terraform, and deletes it after
// the test.
func (b *backend) createEnvironmentOutside(t *testing.T, repository, name string) *models.DeploymentEnvironment {
	t.Helper()

	environment, err := b.client.Deployments.CreateEnvironment(t.Context(), b.workspace, repository, models.DeploymentEnvironmentRequest{
		Name:            name,
		EnvironmentType: models.DeploymentEnvironmentTypeName{Name: models.DeploymentEnvironmentTypeTest},
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		if err := b.client.Deployments.DeleteEnvironment(ctx, b.workspace, repository, environment.UUID); err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing the environment %s: %v", name, err)
		}
	})

	return environment
}

// hideFromTwoLists keeps the environment out of the fake's next two lists, as Bitbucket's list can leave
// out an environment created moments before; against the test workspace it does nothing.
func (b *backend) hideFromTwoLists(environment models.DeploymentEnvironment) {
	if !b.againstTestWorkspace() {
		b.fake.HideEnvironment(environment, 2)
	}
}

// switchPipelinesOn switches the repository's pipelines on outside Terraform, and returns its
// environments once the three hidden ones Bitbucket then adds show, a few seconds later.
func (b *backend) switchPipelinesOn(t *testing.T, repository string) []models.DeploymentEnvironment {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), checkTimeout)
	defer cancel()

	// A new repository's first switch can answer 404 for a moment, as its read can.
	require.NoError(t, untilNoError(ctx, func(ctx context.Context) error {
		_, err := b.client.Pipelines.UpdateConfig(ctx, b.workspace, repository, models.PipelinesConfigRequest{Enabled: true})
		return err
	}))

	var environments []models.DeploymentEnvironment
	err := untilNoError(ctx, func(ctx context.Context) error {
		var err error
		environments, err = b.client.Deployments.ListEnvironments(ctx, b.workspace, repository)
		if err == nil && len(environments) < 3 {
			err = fmt.Errorf("the repository has %d environments, not the three hidden ones yet", len(environments))
		}

		return err
	})
	require.NoError(t, err)

	return environments
}

// environmentNamed returns the environment of the name among environments.
func environmentNamed(environments []models.DeploymentEnvironment, name string) (models.DeploymentEnvironment, bool) {
	for _, environment := range environments {
		if environment.Name == name {
			return environment, true
		}
	}

	return models.DeploymentEnvironment{}, false
}
