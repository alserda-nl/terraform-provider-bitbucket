package provider

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCronProblem_TakesOnlyWhatBitbucketTakesAsConfigured(t *testing.T) {
	cases := []struct {
		name     string
		pattern  string
		expected string
	}{
		{
			name:     "every hour, with a year",
			pattern:  "0 0 * * * ? *",
			expected: "",
		},
		{
			name:     "Mondays at three, without a year",
			pattern:  "0 0 3 ? * MON",
			expected: "",
		},
		{
			name:     "the last day of the month, with steps and ranges",
			pattern:  "0 0/15 8-17 L * ? 2027",
			expected: "",
		},
		{
			name:     "a Unix pattern of five fields",
			pattern:  "0 * * * *",
			expected: "has 5 fields",
		},
		{
			name:     "eight fields",
			pattern:  "0 0 * * * ? * *",
			expected: "has 8 fields",
		},
		{
			name:     `no "?" in either day`,
			pattern:  "0 0 * * * * *",
			expected: `has "?" in neither day of month nor day of week`,
		},
		{
			name:     "two question marks",
			pattern:  "0 0 * ? * ? *",
			expected: `has "?" in both day of month and day of week`,
		},
		{
			name:     "a space after it",
			pattern:  "0 0 * * * ? * ",
			expected: "starts or ends with a space",
		},
		{
			name:     "empty",
			pattern:  "",
			expected: "has 0 fields",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.expected, cronProblem(testCase.pattern), "cronProblem(%q)", testCase.pattern)
		})
	}
}
