package provider

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixedTimeout is a timeouts method that gives configured, or the default when configured is 0.
func fixedTimeout(configured time.Duration) timeoutOf {
	return func(_ context.Context, defaultTimeout time.Duration) (time.Duration, diag.Diagnostics) {
		if configured == 0 {
			return defaultTimeout, nil
		}

		return configured, nil
	}
}

func TestWithTimeout_BoundsTheContextByTheSettingOr5Minutes(t *testing.T) {
	cases := []struct {
		name       string
		configured time.Duration
		expected   time.Duration
	}{
		{
			name:       "left out",
			configured: 0,
			expected:   5 * time.Minute,
		},
		{
			name:       "set",
			configured: 30 * time.Second,
			expected:   30 * time.Second,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, cancel, diags := withTimeout(t.Context(), "create", fixedTimeout(testCase.configured))
			defer cancel()

			assert.Empty(t, diags)

			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			assert.WithinDuration(t, time.Now().Add(testCase.expected), deadline, time.Second)
		})
	}
}

func TestWithTimeout_RefusesATimeoutOfZeroOrLess(t *testing.T) {
	cases := []struct {
		name           string
		configured     time.Duration
		expectedDetail string
	}{
		{
			name:           "zero",
			configured:     0,
			expectedDetail: "timeouts.update is 0s; a timeout must be more than 0, such as 10m.",
		},
		{
			name:           "less",
			configured:     -time.Minute,
			expectedDetail: "timeouts.update is -1m0s; a timeout must be more than 0, such as 10m.",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			timeout := func(context.Context, time.Duration) (time.Duration, diag.Diagnostics) {
				return testCase.configured, nil
			}

			_, cancel, diags := withTimeout(t.Context(), "update", timeout)
			defer cancel()

			require.Len(t, diags, 1)
			assert.Equal(t, "Invalid timeout", diags[0].Summary())
			assert.Equal(t, testCase.expectedDetail, diags[0].Detail())
			assert.Equal(t, path.Root("timeouts").AtName("update"), pathOf(diags[0]))
		})
	}
}

func TestTimeoutsAttribute_RefusesATimeoutOfZeroOrLessBeforeTheApply(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		timeouts string
		expected *regexp.Regexp
	}{
		{
			name:     "zero",
			timeouts: `{ delete = "0s" }`,
			expected: regexp.MustCompile(`Invalid timeout(?s:.*)timeouts\.delete\s+is\s+0s;\s+a\s+timeout\s+must\s+be\s+more\s+than\s+0`),
		},
		{
			name:     "less",
			timeouts: `{ update = "-1m" }`,
			expected: regexp.MustCompile(`Invalid timeout(?s:.*)timeouts\.update\s+is\s+-1m0s;`),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testFactories(newObjectStore()),
				Steps: []resource.TestStep{
					{
						Config: testProviderBlock() + `
resource "bitbucket_test_object" "test" {
  workspace = "acme"
  name      = "deploy"
  timeouts  = ` + testCase.timeouts + `
}
`,
						ExpectError: testCase.expected,
					},
				},
			})
		})
	}
}

func TestWithTimeout_NamesTheSettingThatRanOut(t *testing.T) {
	ctx, cancel, diags := withTimeout(t.Context(), "delete", fixedTimeout(time.Millisecond))
	defer cancel()
	require.Empty(t, diags)

	<-ctx.Done()

	require.Error(t, context.Cause(ctx))
	assert.Equal(t, "timeouts.delete of 1ms ran out", context.Cause(ctx).Error())
}

func TestWithTimeout_FailsACreateThatTakesTooLong(t *testing.T) {
	t.Parallel()
	store := newObjectStore()
	store.writeDelay = time.Minute

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(store),
		Steps: []resource.TestStep{
			{
				Config: testProviderBlock() + `
resource "bitbucket_test_object" "test" {
  workspace = "acme"
  name      = "deploy"
  timeouts  = { create = "50ms" }
}
`,
				ExpectError: regexp.MustCompile(`writing object: timeouts\.create of 50ms ran out`),
			},
		},
	})
}
