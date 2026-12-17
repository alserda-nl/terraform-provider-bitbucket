package provider

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

func TestDeleteBranch_ListsTheCommitsOfTheBranchsHeadCommitNotOfItsName(t *testing.T) {
	fake := fakebitbucket.New(t)
	repository := seedWebsite(fake)
	fake.SeedCommit(repository, models.CommitFiles{Branch: "develop", Files: map[string]string{"a.txt": "a"}})
	branches := &branchResource{data: &providerData{client: fakeClient(t, fake), credential: "the fake's API token"}}
	head, err := branches.data.client.Refs.GetBranch(t.Context(), "acme", "website", "develop")
	require.NoError(t, err)

	resp := deleteBranch(t, branches, "acme", "website", "develop")

	require.Len(t, resp.Diagnostics, 1, "develop holds a commit main lacks")
	listed := slices.IndexFunc(fake.Requests(), func(request fakebitbucket.Request) bool {
		return strings.HasSuffix(request.Path, fmt.Sprintf("/commits/%s", head.Target.Hash))
	})
	assert.GreaterOrEqual(t, listed, 0, "the commits list names the head commit")
}

func TestDeleteBranch_FailsForARepositoryAnsweredWithoutItsMainBranch(t *testing.T) {
	fake := fakebitbucket.New(t)
	repository := seedWebsite(fake)
	fake.SeedCommit(repository, models.CommitFiles{Branch: "develop", Files: map[string]string{"a.txt": "a"}})
	answering := clientWithAnswer(t, fake, func(r *http.Request) bool { return r.URL.Path == "/2.0/repositories/acme/website" },
		http.StatusOK, `{"type": "repository", "slug": "website"}`)
	branches := &branchResource{data: &providerData{client: answering, credential: "the fake's API token"}}

	resp := deleteBranch(t, branches, "acme", "website", "develop")

	require.Len(t, resp.Diagnostics, 1)
	assert.Contains(t, resp.Diagnostics[0].Detail(), "Bitbucket answered repository website without its main branch")
}

func TestDeleteBranch_FailsForABranchAnsweredWithoutItsHeadCommit(t *testing.T) {
	fake := fakebitbucket.New(t)
	repository := seedWebsite(fake)
	fake.SeedCommit(repository, models.CommitFiles{Branch: "develop", Files: map[string]string{"a.txt": "a"}})
	answering := clientWithAnswer(t, fake, func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/refs/branches/develop") },
		http.StatusOK, `{"type": "branch", "name": "develop"}`)
	branches := &branchResource{data: &providerData{client: answering, credential: "the fake's API token"}}

	resp := deleteBranch(t, branches, "acme", "website", "develop")

	require.Len(t, resp.Diagnostics, 1)
	assert.Equal(t, "Bitbucket answered branch develop without its head commit.", resp.Diagnostics[0].Detail())
}

func TestCommitsLacking_CountsUpToItsLimit(t *testing.T) {
	cases := []struct {
		name     string
		lacking  int
		expected string
	}{
		{
			name:     "one commit",
			lacking:  1,
			expected: "lacks 1 of its commits",
		},
		{
			name:     "as many as it counts",
			lacking:  100,
			expected: "lacks 100 of its commits",
		},
		{
			name:     "more than it counts",
			lacking:  101,
			expected: "lacks more than 100 of its commits",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := commitsLacking("Cannot delete branch develop", "main", testCase.lacking)

			assert.Contains(t, actual.Detail(), testCase.expected)
		})
	}
}

func TestBranchNameProblem_TakesTheNamesNextToTheOnesItRefuses(t *testing.T) {
	cases := []struct {
		name   string
		branch string
	}{
		{
			name:   "an @ without a brace",
			branch: "a@b",
		},
		{
			name:   "dots apart",
			branch: "release/1.0.2",
		},
		{
			name:   "a dash after the start",
			branch: "a-b",
		},
		{
			name:   "a part that holds .lock before its end",
			branch: "feature/x.locked",
		},
		{
			name:   "as many characters as Bitbucket takes",
			branch: strings.Repeat("b", 244),
		},
		{
			name:   "a part of as many bytes as Bitbucket takes",
			branch: strings.Repeat("é", 127) + "b/x",
		},
		{
			name:   "a last part of as many bytes as Bitbucket takes",
			branch: strings.Repeat("é", 125),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Empty(t, branchNameProblem(testCase.branch))
		})
	}
}

// seedWebsite seeds the repository acme/website with its first commit on its main branch.
func seedWebsite(fake *fakebitbucket.Server) models.Repository {
	workspace := fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	project := fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(workspace), fakebitbucket.Project.WithKey("WEB")))
	repository := fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(workspace),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug("website"),
	))
	fake.SeedCommit(repository, models.CommitFiles{Files: map[string]string{"README.md": "# Website\n"}})

	return repository
}

func TestDeleteBranch_CallsABranchGoneOnlyWhenItsOwnReadAnswers404(t *testing.T) {
	cases := []struct {
		name          string
		seedBranch    bool
		expectedError string
	}{
		{
			name:          "a branch Bitbucket still has stays, and the delete fails",
			seedBranch:    true,
			expectedError: "Cannot delete branch develop",
		},
		{
			name:       "a branch Bitbucket no longer has is gone",
			seedBranch: false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := fakebitbucket.New(t)
			repository := seedWebsite(fake)
			if testCase.seedBranch {
				fake.SeedCommit(repository, models.CommitFiles{Branch: "develop", Files: map[string]string{"a.txt": "a"}})
			}
			// Every commits list answers 404, as Bitbucket's can while the branch is there.
			answering404 := clientWithAnswer(t, fake, func(r *http.Request) bool { return strings.Contains(r.URL.Path, "/commits/") },
				http.StatusNotFound, `{"type": "error", "error": {"message": "Commit not found"}}`)
			resource := &branchResource{data: &providerData{client: answering404, credential: "the fake's API token"}}

			resp := deleteBranch(t, resource, "acme", "website", "develop")

			if testCase.expectedError == "" {
				assert.Empty(t, resp.Diagnostics)
				return
			}

			require.Len(t, resp.Diagnostics, 1)
			assert.Equal(t, testCase.expectedError, resp.Diagnostics[0].Summary())

			_, err := fakeClient(t, fake).Refs.GetBranch(t.Context(), "acme", "website", "develop")
			assert.NoError(t, err, "the branch is still there")
		})
	}
}

// deleteBranch runs bitbucket_branch's Delete as Terraform would, on a state naming the branch.
func deleteBranch(t *testing.T, branches *branchResource, workspace, repository, name string) *resource.DeleteResponse {
	t.Helper()

	schemaResp := &resource.SchemaResponse{}
	branches.Schema(t.Context(), resource.SchemaRequest{}, schemaResp)
	objectType := schemaResp.Schema.Type().TerraformType(t.Context()).(tftypes.Object)

	state := tfsdk.State{
		Schema: schemaResp.Schema,
		Raw: nullsBut(objectType, map[string]tftypes.Value{
			"workspace":  tftypes.NewValue(tftypes.String, workspace),
			"repository": tftypes.NewValue(tftypes.String, repository),
			"name":       tftypes.NewValue(tftypes.String, name),
		}),
	}
	resp := &resource.DeleteResponse{State: state}
	branches.Delete(t.Context(), resource.DeleteRequest{State: state}, resp)

	return resp
}
