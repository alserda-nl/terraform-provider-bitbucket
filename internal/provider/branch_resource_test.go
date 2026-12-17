package provider

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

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
			workspace := fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
			project := fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(workspace), fakebitbucket.Project.WithKey("WEB")))
			repository := fake.SeedRepository(fakebitbucket.NewRepository(
				fakebitbucket.Repository.WithWorkspace(workspace),
				fakebitbucket.Repository.WithProject(project),
				fakebitbucket.Repository.WithSlug("website"),
			))
			fake.SeedCommit(repository, models.CommitFiles{Files: map[string]string{"README.md": "# Website\n"}})
			if testCase.seedBranch {
				fake.SeedCommit(repository, models.CommitFiles{Branch: "develop", Files: map[string]string{"a.txt": "a"}})
			}
			resource := &branchResource{data: &providerData{client: commitsListAnswering404(t, fake), credential: "the fake's API token"}}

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

// commitsListAnswering404 returns a client on fake whose every commits list answers 404.
func commitsListAnswering404(t *testing.T, fake *fakebitbucket.Server) *client.Client {
	t.Helper()

	target, err := url.Parse(fake.URL)
	require.NoError(t, err)

	proxy := httputil.NewSingleHostReverseProxy(target)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/commits/") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type": "error", "error": {"message": "Commit not found"}}`))

			return
		}

		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	apiClient, err := client.New(
		client.APIToken{Email: fakebitbucket.Email, Token: fakebitbucket.APIToken},
		clientOptions(addresses(server.URL))...,
	)
	require.NoError(t, err)

	return apiClient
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
