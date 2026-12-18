package testacc

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// membersAddress is the test members data source's address in the configuration.
const membersAddress = "data.bitbucket_workspace_members.test"

func TestWorkspaceMembers_ListsEveryMember(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	if !b.againstTestWorkspace() {
		// More than one page of 100.
		for range 120 {
			b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())
		}
	}

	expected, err := b.client.Workspaces.ListMembers(t.Context(), b.workspace)
	require.NoError(t, err)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.membersConfig(b.workspace),
				Check:  membersAre(expected),
			},
		},
	})
}

func TestWorkspaceMembers_RefusesAWorkspaceWithCapitals(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.membersConfig("ACME"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid workspace`),
			},
		},
	})
}

func TestWorkspaceMembers_NamesAWorkspaceThatDoesNotExist(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.membersConfig("nobody"),
				ExpectError: regexp.MustCompile(`Error: Cannot read the members of workspace nobody(?s:.*)404\s+Not\s+Found`),
			},
		},
	})
}

// membersConfig is the test members data source of workspace.
func (b *backend) membersConfig(workspace string) string {
	return b.providerBlock() + fmt.Sprintf("data \"bitbucket_workspace_members\" \"test\" {\n  workspace = %q\n}\n", workspace)
}

// membersAre checks that the data source holds the expected members, naming a member that differs by its
// UUID alone: a workspace's members are people.
func membersAre(expected []models.WorkspaceMembership) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		attributes := state.RootModule().Resources[membersAddress].Primary.Attributes
		if count := attributes["workspace_members.#"]; count != strconv.Itoa(len(expected)) {
			return fmt.Errorf("the data source holds %s members, where Bitbucket lists %d", count, len(expected))
		}
		if count := attributes["members.#"]; count != strconv.Itoa(len(expected)) {
			return fmt.Errorf("members holds %s UUIDs, where Bitbucket lists %d members", count, len(expected))
		}

		held := make(map[string]map[string]string, len(expected))
		uuids := make(map[string]bool, len(expected))
		for i := range expected {
			member := map[string]string{}
			for _, field := range []string{"uuid", "account_id", "display_name", "nickname"} {
				member[field] = attributes[fmt.Sprintf("workspace_members.%d.%s", i, field)]
			}
			held[member["uuid"]] = member
			uuids[attributes[fmt.Sprintf("members.%d", i)]] = true
		}

		var problems []error
		for _, membership := range expected {
			user := membership.User
			member, found := held[user.UUID]
			switch {
			case !found:
				problems = append(problems, fmt.Errorf("the member %s is missing", user.UUID))
			case member["account_id"] != user.AccountID || member["display_name"] != user.DisplayName || member["nickname"] != user.Nickname:
				problems = append(problems, fmt.Errorf("the member %s differs from Bitbucket's", user.UUID))
			}
			if !uuids[user.UUID] {
				problems = append(problems, fmt.Errorf("members lacks %s", user.UUID))
			}
		}

		return errors.Join(problems...)
	}
}
