package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestTakeOver_ShowsTheListsOwnErrorWhenTheListKeepsAnswering404(t *testing.T) {
	fake := fakebitbucket.New(t)
	fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("acme")))
	resource := &deploymentEnvironmentResource{data: &providerData{client: fakeClient(t, fake), credential: "the fake's API token"}}
	// The fake has no repository website, so its environments list answers 404.
	plan := deploymentEnvironmentModel{
		Workspace:       types.StringValue("acme"),
		Repository:      types.StringValue("website"),
		Name:            types.StringValue("Test"),
		EnvironmentType: types.StringValue("Test"),
	}
	var diags diag.Diagnostics

	taken, tookOver := resource.takeOver(t.Context(), fastVerify(), plan, &diags)

	assert.Nil(t, taken)
	assert.False(t, tookOver)
	require.Len(t, diags, 1)
	assert.Equal(t, "Cannot create deployment environment Test", diags[0].Summary())
	assert.NotContains(t, diags[0].Detail(), "Import it instead of creating it")
}
