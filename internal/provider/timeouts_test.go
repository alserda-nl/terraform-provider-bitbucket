package provider

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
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

func TestWithTimeout_BoundsTheContextByTheSettingOrTheDefault(t *testing.T) {
	cases := []struct {
		name             string
		configured       time.Duration
		rateLimitTimeout time.Duration
		expected         time.Duration
	}{
		{
			name:             "left out",
			rateLimitTimeout: time.Minute,
			expected:         5 * time.Minute,
		},
		{
			name:             "left out, with a longer rate_limit_timeout",
			rateLimitTimeout: 30 * time.Minute,
			expected:         30 * time.Minute,
		},
		{
			name:             "set, with a longer rate_limit_timeout",
			configured:       30 * time.Second,
			rateLimitTimeout: 30 * time.Minute,
			expected:         30 * time.Second,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			data := &providerData{rateLimitTimeout: testCase.rateLimitTimeout}

			ctx, cancel, diags := data.withTimeout(t.Context(), "create", fixedTimeout(testCase.configured))
			defer cancel()

			assert.Empty(t, diags)

			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			assert.WithinDuration(t, time.Now().Add(testCase.expected), deadline, time.Second)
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
						Config:      testProviderBlock() + testObject("timeouts = "+testCase.timeouts),
						ExpectError: testCase.expected,
					},
				},
			})
		})
	}
}

func TestPositiveTimeout_DescribesWhatItAccepts(t *testing.T) {
	actual := positiveTimeout{}.MarkdownDescription(t.Context())

	assert.Equal(t, "a duration of more than 0, such as 10m", actual)
}

func TestWithTimeout_NamesTheSettingThatRanOut(t *testing.T) {
	ctx, cancel, diags := new(providerData).withTimeout(t.Context(), "delete", fixedTimeout(time.Millisecond))
	defer cancel()
	require.Empty(t, diags)

	<-ctx.Done()

	require.Error(t, context.Cause(ctx))
	assert.Equal(t, "timeouts.delete of 1ms ran out", context.Cause(ctx).Error())
	assert.ErrorIs(t, context.Cause(ctx), context.DeadlineExceeded, "it ran out as a bare deadline does")
}

func TestWithTimeout_FailsACreateThatTakesTooLong(t *testing.T) {
	t.Parallel()
	store := newObjectStore()
	store.writeDelay = time.Minute

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testFactories(store),
		Steps: []resource.TestStep{
			{
				Config:      testProviderBlock() + testObject(`timeouts  = { create = "50ms" }`),
				ExpectError: regexp.MustCompile(`writing object: timeouts\.create of 50ms ran out`),
			},
		},
	})
}
