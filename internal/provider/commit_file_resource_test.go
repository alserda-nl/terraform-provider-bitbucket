package provider

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"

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

func TestSplitBranch_SaysTheRepositoryReadFailedRatherThanBlameTheID(t *testing.T) {
	fake := fakebitbucket.New(t)
	// The fake knows no branch feature, and the read of the repository is refused.
	answering := clientWithAnswer(t, fake, func(r *http.Request) bool { return r.URL.Path == "/2.0/repositories/acme/website" },
		http.StatusForbidden, `{"type": "error", "error": {"message": "Your credentials lack one or more required privilege scopes."}}`)
	resource := &commitFileResource{data: &providerData{client: answering, credential: "the fake's API token"}}

	branch, filePath, err := resource.splitBranch(t.Context(), "acme", "website", "feature/README.md")

	assert.Empty(t, branch)
	assert.Empty(t, filePath)
	assert.ErrorContains(t, err, "reading repository website: ")
	assert.ErrorContains(t, err, "403")
}
