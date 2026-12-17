package provider

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestReadFile_FailsForABranchAnsweredWithoutItsHeadCommit(t *testing.T) {
	fake := fakebitbucket.New(t)
	answering := clientWithAnswer(t, fake, func(r *http.Request) bool { return r.Method == http.MethodGet },
		http.StatusOK, `{"type": "branch", "name": "feature/a"}`)
	resource := &commitFileResource{data: &providerData{client: answering, credential: "the fake's API token"}}

	file, err := resource.readFile(t.Context(), "acme", "website", "feature/a", "README.md", "")

	assert.Nil(t, file)
	assert.EqualError(t, err, "bitbucket answered branch feature/a without its head commit")
}
