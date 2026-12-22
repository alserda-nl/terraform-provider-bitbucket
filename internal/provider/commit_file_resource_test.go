package provider

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestFilePathRules_TakeThePathsNextToTheOnesTheyRefuse(t *testing.T) {
	cases := []struct {
		name     string
		filePath string
	}{
		{
			name:     "a part that starts with a dot",
			filePath: ".github/workflows/ci.yml",
		},
		{
			name:     "dots inside a part",
			filePath: "docs/a.b.c.md",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			resp := &validator.StringResponse{}

			filePathRules{}.ValidateString(t.Context(), validator.StringRequest{
				Path:        path.Root("path"),
				ConfigValue: types.StringValue(testCase.filePath),
			}, resp)

			assert.Empty(t, resp.Diagnostics)
		})
	}
}

func TestReadFile_FailsForABranchAnsweredWithoutItsHeadCommit(t *testing.T) {
	fake := fakebitbucket.New(t)
	answering := clientWithAnswer(t, fake, func(r *http.Request) bool { return r.Method == http.MethodGet },
		http.StatusOK, `{"type": "branch", "name": "feature/a"}`)
	resource := &commitFileResource{data: &providerData{client: answering, credential: "the fake's API token"}}

	file, err := resource.readFile(t.Context(), "acme", "website", "feature/a", "README.md", "")

	assert.Nil(t, file)
	assert.EqualError(t, err, "bitbucket answered branch feature/a without its head commit")
}

func TestSplitBranch_SaysWhichReadFailedRatherThanBlameTheID(t *testing.T) {
	cases := []struct {
		name     string
		refused  string
		expected string
	}{
		{
			name:     "the read of a branch",
			refused:  "/2.0/repositories/acme/website/refs/branches/feature",
			expected: "Cannot read branch feature",
		},
		{
			// The fake knows no branch feature, so the read of the repository follows.
			name:     "the read of the repository",
			refused:  "/2.0/repositories/acme/website",
			expected: "Cannot read repository website",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := fakebitbucket.New(t)
			answering := clientWithAnswer(t, fake, func(r *http.Request) bool { return r.URL.Path == testCase.refused },
				http.StatusUnauthorized, `{"type": "error", "error": {"message": "Unauthorized"}}`)
			resource := &commitFileResource{data: &providerData{client: answering, credential: "the fake's API token"}}

			branch, filePath, failure := resource.splitBranch(t.Context(), "acme", "website", "feature/README.md")

			assert.Empty(t, branch)
			assert.Empty(t, filePath)
			require.NotNil(t, failure)
			assert.Equal(t, testCase.expected, failure.Summary())
			assert.Contains(t, failure.Detail(), "The provider logged in with the fake's API token.")
		})
	}
}
