package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
)

// testObject is a bitbucket_test_object named deploy in acme, with lines added to its block.
func testObject(lines ...string) string {
	block := `
resource "bitbucket_test_object" "test" {
  workspace = "acme"
  name      = "deploy"
`
	for _, line := range lines {
		block += "  " + line + "\n"
	}

	return block + "}\n"
}

func TestResource_RefusesVerifySettingsThatAreNotReads(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		verify   string
		expected *regexp.Regexp
	}{
		{
			name:     "an interval that is not a duration",
			verify:   `{ interval = "soon" }`,
			expected: regexp.MustCompile(`"soon" is not a duration of 0 or more`),
		},
		{
			name:     "no reads at all",
			verify:   `{ max_attempts = 0 }`,
			expected: regexp.MustCompile(`must be at least 1`),
		},
		{
			name:     "more reads than a 32-bit build counts",
			verify:   `{ max_attempts = 2147483648 }`,
			expected: regexp.MustCompile(`must be at most 2147483647`),
		},
	}

	places := []struct {
		name   string
		config func(verify string) string
	}{
		{
			name: "in the provider block",
			config: func(verify string) string {
				return testProviderBlock("verify = "+verify) + testObject()
			},
		},
		{
			name: "in a resource",
			config: func(verify string) string {
				return testProviderBlock() + testObject("verify = "+verify)
			},
		},
	}

	for _, place := range places {
		for _, testCase := range cases {
			t.Run(fmt.Sprintf("%s, %s", testCase.name, place.name), func(t *testing.T) {
				t.Parallel()

				resource.UnitTest(t, resource.TestCase{
					ProtoV6ProviderFactories: testFactories(newObjectStore()),
					Steps: []resource.TestStep{
						{
							Config:      place.config(testCase.verify),
							ExpectError: testCase.expected,
						},
					},
				})
			})
		}
	}
}

func TestResource_RefusesToRunWithoutACredential(t *testing.T) {
	clearEnvironment(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(newObjectStore()),
		Steps: []resource.TestStep{
			{
				Config:      testObject(),
				ExpectError: regexp.MustCompile(`No credential`),
			},
		},
	})
}

func TestResource_RefusesToRefreshWithoutACredentialAndKeepsTheState(t *testing.T) {
	clearEnvironment(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(newObjectStore()),
		Steps: []resource.TestStep{
			{
				Config: testProviderBlock() + testObject(),
			},
			{
				Config:      testObject(),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`No credential`),
			},
			{
				// The object is still in the state, so with the credential back the plan is empty.
				Config:   testProviderBlock() + testObject(),
				PlanOnly: true,
			},
		},
	})
}

func TestSettingsOnly_AnUpdateOfTheSettingsAloneSendsNothing(t *testing.T) {
	t.Parallel()
	store := newObjectStore()
	const timeouts = `timeouts = { update = "1m" }`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(store),
		Steps: []resource.TestStep{
			{
				Config: testProviderBlock() + testObject(),
				Check:  writesAre(store, 1),
			},
			{
				Config: testProviderBlock() + testObject(timeouts),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("bitbucket_test_object.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					writesAre(store, 1),
					resource.TestCheckResourceAttr("bitbucket_test_object.test", "timeouts.update", "1m"),
				),
			},
			{
				Config: testProviderBlock() + testObject(timeouts, "verify = { max_attempts = 2 }"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("bitbucket_test_object.test", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					writesAre(store, 1),
					resource.TestCheckResourceAttr("bitbucket_test_object.test", "verify.max_attempts", "2"),
				),
			},
			{
				Config: testProviderBlock() + `
resource "bitbucket_test_object" "test" {
  workspace = "acme"
  name      = "release"
  ` + timeouts + `
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					writesAre(store, 2),
					readsAre(store, 1),
					resource.TestCheckResourceAttr("bitbucket_test_object.test", "name", "release"),
				),
			},
		},
	})
}

func TestNoSettings_LeavesBothSettingsOut(t *testing.T) {
	actual := noSettings(t.Context())

	assert.True(t, actual.Verify.IsNull())
	assert.Equal(t, resourceVerifyAttribute().GetType(), actual.Verify.Type(t.Context()))

	assert.True(t, actual.Timeouts.IsNull())
	assert.Equal(t, timeoutsAttribute(t.Context(), true).GetType(), actual.Timeouts.Type(t.Context()))
}

// writesAre checks, right after the apply, that the store took expected writes.
func writesAre(store *objectStore, expected int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if writes, _ := store.counts(); writes != expected {
			return fmt.Errorf("the store took %d writes, not %d", writes, expected)
		}

		return nil
	}
}

func TestCodeList_ListsValuesAsCodeWithOrBeforeTheLast(t *testing.T) {
	cases := []struct {
		name     string
		values   []string
		expected string
	}{
		{
			name:     "one value",
			values:   []string{"push"},
			expected: "`push`",
		},
		{
			name:     "two values",
			values:   []string{"push", "restrict_merges"},
			expected: "`push` or `restrict_merges`",
		},
		{
			name:     "three values",
			values:   []string{"bugfix", "feature", "hotfix"},
			expected: "`bugfix`, `feature` or `hotfix`",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.expected, codeList(testCase.values))
		})
	}
}
