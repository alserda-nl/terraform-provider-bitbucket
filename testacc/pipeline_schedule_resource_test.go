package testacc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// scheduleAddress is the test schedule's address in the configuration.
const scheduleAddress = "bitbucket_pipeline_schedule.test"

// hourly is the test schedules' cron pattern: every hour.
const hourly = "0 0 * * * ? *"

func TestPipelineSchedule_IsCreatedDisabledImportedAndReplaced(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	pipeline := testBranch(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.schedulesGone(p, pipeline),
		Steps: []resource.TestStep{
			{
				Config: b.scheduleConfig(p, pipeline, "enabled = true", fmt.Sprintf("cron_pattern = %q", hourly)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(scheduleAddress, "uuid"),
					b.scheduleHolds(t, p, func(schedule *models.PipelineSchedule) error {
						return errors.Join(
							expect(schedule.Enabled, "an enabled schedule"),
							expect(schedule.CronPattern == hourly, fmt.Sprintf("the pattern %s, not %s", hourly, schedule.CronPattern)),
							expect(schedule.Target.RefName == "main" && schedule.Target.RefType == "branch", "a schedule of main"),
							expect(schedule.Target.Selector.Type == "custom" && schedule.Target.Selector.Pattern == pipeline, "the custom pipeline"),
						)
					}),
				),
			},
			{
				// Turning it off changes it in place.
				Config: b.scheduleConfig(p, pipeline, "enabled = false", fmt.Sprintf("cron_pattern = %q", hourly)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scheduleAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.scheduleHolds(t, p, func(schedule *models.PipelineSchedule) error {
					return expect(!schedule.Enabled, "a disabled schedule")
				}),
			},
			{
				Config:                               b.scheduleConfig(p, pipeline, "enabled = false", fmt.Sprintf("cron_pattern = %q", hourly)),
				ResourceName:                         scheduleAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return b.workspace + "/" + p.repository + "/" + state.RootModule().Resources[scheduleAddress].Primary.Attributes["uuid"], nil
				},
			},
			{
				// A new pattern makes a new schedule: Bitbucket changes only whether one is enabled.
				Config: b.scheduleConfig(p, pipeline, "enabled = false", `cron_pattern = "0 30 * * * ? *"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scheduleAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: b.scheduleHolds(t, p, func(schedule *models.PipelineSchedule) error {
					return expect(!schedule.Enabled && schedule.CronPattern == "0 30 * * * ? *", "the disabled schedule at half past")
				}),
			},
		},
	})
}

func TestPipelineSchedule_IsCreatedDisabled(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	pipeline := testBranch(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.schedulesGone(p, pipeline),
		Steps: []resource.TestStep{
			{
				Config: b.scheduleConfig(p, pipeline, "enabled = false", fmt.Sprintf("cron_pattern = %q", hourly)),
				Check: b.scheduleHolds(t, p, func(schedule *models.PipelineSchedule) error {
					return expect(!schedule.Enabled, "a disabled schedule")
				}),
			},
		},
	})
}

func TestPipelineSchedule_ShowsAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	pipeline := testBranch(t)
	config := b.scheduleConfig(p, pipeline, "enabled = true", fmt.Sprintf("cron_pattern = %q", hourly))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					_, err := b.client.Pipelines.UpdateSchedule(t.Context(), b.workspace, p.repository, b.scheduleUUID(t, p, pipeline),
						models.PipelineScheduleUpdate{Enabled: false})
					require.NoError(t, err)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scheduleAddress, plancheck.ResourceActionUpdate)},
				},
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Pipelines.DeleteSchedule(t.Context(), b.workspace, p.repository, b.scheduleUUID(t, p, pipeline)))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scheduleAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestPipelineSchedule_RefusesAtPlanTimeWhatBitbucketWouldRefuse(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	cases := []struct {
		name      string
		arguments []string
		expected  string
	}{
		{
			name:      "a pattern of five fields",
			arguments: []string{"enabled = true", `cron_pattern = "0 * * * *"`},
			expected:  `which has 5 fields`,
		},
		{
			name:      `a pattern without a "?"`,
			arguments: []string{"enabled = true", `cron_pattern = "0 0 * * * * *"`},
			expected:  `which has "?" in neither day of month nor day of week`,
		},
		{
			name:      "a pattern with two question marks",
			arguments: []string{"enabled = true", `cron_pattern = "0 0 * ? * ? *"`},
			expected:  `which has "?" in both day of month and day of week`,
		},
		{
			name:      "a pattern with a space around it",
			arguments: []string{"enabled = true", `cron_pattern = " 0 0 * * * ? *"`},
			expected:  `which starts or ends with a space`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.scheduleConfig(p, "nightly", testCase.arguments...),
						PlanOnly:    true,
						ExpectError: wrappedMessage(testCase.expected),
					},
				},
			})
		})
	}
}

func TestPipelineSchedule_RefusesAtPlanTimeAReferenceThatIsNotABranch(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.repositoryResource(p, "bitbucket_pipeline_schedule", "enabled = true", fmt.Sprintf("cron_pattern = %q", hourly),
					`target = { ref_name = "v1.0", ref_type = "tag", selector = { type = "custom", pattern = "nightly" } }`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`value must be one of: \["branch"\]`),
			},
		},
	})
}

func TestPipelineSchedule_PassesOnBitbucketsRefusalOfTheHundredAndFirst(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	for range 100 {
		b.fake.SeedSchedule(p.seeded, fakebitbucket.NewSchedule())
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.scheduleConfig(p, "nightly", "enabled = true", fmt.Sprintf("cron_pattern = %q", hourly)),
				ExpectError: wrappedMessage("Maximum number of 100 schedules per repository reached"),
			},
		},
	})
}

// scheduleConfig is the test schedule of the custom pipeline in the parents' repository's main branch.
func (b *backend) scheduleConfig(p parents, pipeline string, arguments ...string) string {
	return b.repositoryResource(p, "bitbucket_pipeline_schedule", slices.Concat(arguments, []string{
		fmt.Sprintf(`target = { ref_name = "main", ref_type = "branch", selector = { type = "custom", pattern = %q } }`, pipeline),
	})...)
}

// scheduleHolds checks the schedule Bitbucket holds at the state's UUID.
func (b *backend) scheduleHolds(t *testing.T, p parents, check func(*models.PipelineSchedule) error) resource.TestCheckFunc {
	t.Helper()

	return func(state *terraform.State) error {
		uuid := state.RootModule().Resources[scheduleAddress].Primary.Attributes["uuid"]

		return eventually(func(ctx context.Context) error {
			schedule, err := b.client.Pipelines.GetSchedule(ctx, b.workspace, p.repository, uuid)
			if err != nil {
				return err
			}

			return check(schedule)
		})(state)
	}
}

// schedulesGone checks that the repository holds no schedule of the custom pipeline.
func (b *backend) schedulesGone(p parents, pipeline string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		schedules, err := b.client.Pipelines.ListSchedules(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		if slices.ContainsFunc(schedules, func(schedule models.PipelineSchedule) bool { return schedule.Target.Selector.Pattern == pipeline }) {
			return fmt.Errorf("a schedule of %s is still there", pipeline)
		}

		return nil
	})
}

// scheduleUUID returns the UUID of the repository's schedule of the custom pipeline, waiting while its
// list leaves it out.
func (b *backend) scheduleUUID(t *testing.T, p parents, pipeline string) string {
	t.Helper()

	var uuid string
	untilShown(t, func(ctx context.Context) error {
		schedules, err := b.client.Pipelines.ListSchedules(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		index := slices.IndexFunc(schedules, func(schedule models.PipelineSchedule) bool { return schedule.Target.Selector.Pattern == pipeline })
		if index < 0 {
			return fmt.Errorf("no schedule of %s yet", pipeline)
		}

		uuid = schedules[index].UUID
		return nil
	})

	return uuid
}
