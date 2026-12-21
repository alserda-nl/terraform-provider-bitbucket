package testacc

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestWorkspaceDataSource_ReadsTheWorkspaceBySlugInAnyCase(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	workspace := b.expectedWorkspace(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock() + fmt.Sprintf(`
data "bitbucket_workspace" "test" {
  workspace = %q
}
`,
					strings.ToUpper(b.workspace),
				),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "id", workspace.UUID),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "slug", workspace.Slug),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "name", workspace.Name),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "is_private", strconv.FormatBool(workspace.IsPrivate)),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "forking_mode", workspace.ForkingMode),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "is_privacy_enforced", strconv.FormatBool(workspace.IsPrivacyEnforced)),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "is_personal", strconv.FormatBool(workspace.IsPersonal)),
					resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "enforced_signed_commits", strconv.FormatBool(workspace.EnforcedSignedCommits)),
				),
			},
		},
	})
}

func TestWorkspaceDataSource_ReadsTheWorkspaceByUUID(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	workspace := b.expectedWorkspace(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock() + fmt.Sprintf(`
data "bitbucket_workspace" "test" {
  workspace = %q
}
`,
					workspace.UUID,
				),
				Check: resource.TestCheckResourceAttr("data.bitbucket_workspace.test", "slug", workspace.Slug),
			},
		},
	})
}

func TestWorkspaceDataSource_NamesAWorkspaceThatDoesNotExist(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock() + `
data "bitbucket_workspace" "test" {
  workspace = "nobody"
}
`,
				ExpectError: regexp.MustCompile(`Error: Cannot read workspace "nobody"(?s:.*)404\s+Not\s+Found`),
			},
		},
	})
}
