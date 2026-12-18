package testacc

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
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

func TestWorkspaceMembers_FindsTheLoginAccountByItsAddressInAnyCase(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	address := b.loginEmail(t)

	expected, err := b.client.Workspaces.ListMembersByEmail(t.Context(), b.workspace, []string{address})
	require.NoError(t, err)
	require.Len(t, expected, 1)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.membersConfig(b.workspace, strings.ToUpper(address), "nobody@example.org"),
				Check:  membersAre(expected),
			},
		},
	})
}

func TestWorkspaceMembers_ListsOnlyTheMembersWithTheAddresses(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	jane := b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())
	john := b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())
	b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())

	expected, err := b.client.Workspaces.ListMembersByEmail(t.Context(), b.workspace, []string{jane.Email, john.Email})
	require.NoError(t, err)
	require.Len(t, expected, 2)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.membersConfig(b.workspace, strings.ToUpper(jane.Email), john.Email),
				Check:  membersAre(expected),
			},
		},
	})
}

func TestWorkspaceMembers_RefusesNoAddressMoreThan90AndAnEmptyOne(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	tooMany := make([]string, 0, 91)
	for i := range 91 {
		tooMany = append(tooMany, fmt.Sprintf("nobody-%d@example.org", i))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.membersConfig(b.workspace, tooMany...),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Attribute emails set must contain at least 1 elements and at most 90\s+elements, got: 91`),
			},
			{
				Config:      b.providerBlock() + fmt.Sprintf("data \"bitbucket_workspace_members\" \"test\" {\n  workspace = %q\n  emails    = []\n}\n", b.workspace),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Attribute emails set must contain at least 1 elements and at most 90\s+elements, got: 0`),
			},
			{
				Config:      b.membersConfig(b.workspace, ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`string length must be at least 1, got: 0`),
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

// membersConfig is the test members data source of workspace, filtered by emails when there are any.
func (b *backend) membersConfig(workspace string, emails ...string) string {
	filter := ""
	if len(emails) > 0 {
		quoted := make([]string, 0, len(emails))
		for _, email := range emails {
			quoted = append(quoted, strconv.Quote(email))
		}

		filter = fmt.Sprintf("  emails    = [%s]\n", strings.Join(quoted, ", "))
	}

	return b.providerBlock() + fmt.Sprintf("data \"bitbucket_workspace_members\" \"test\" {\n  workspace = %q\n%s}\n", workspace, filter)
}

// loginEmail returns the address the test's API token logs in with, and skips a test whose credential
// has none.
func (b *backend) loginEmail(t *testing.T) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return fakebitbucket.Email
	}

	address := os.Getenv("BITBUCKET_EMAIL")
	if address == "" {
		t.Skip("needs BITBUCKET_EMAIL, the address of the API token the test workspace is reached with")
	}

	return address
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
		withEmail := make(map[string]bool, len(expected))
		uuids := make(map[string]bool, len(expected))
		for i := range expected {
			member := map[string]string{}
			for _, field := range []string{"uuid", "account_id", "display_name", "nickname", "email"} {
				member[field] = attributes[fmt.Sprintf("workspace_members.%d.%s", i, field)]
			}
			held[member["uuid"]] = member
			_, withEmail[member["uuid"]] = attributes[fmt.Sprintf("workspace_members.%d.email", i)]
			uuids[attributes[fmt.Sprintf("members.%d", i)]] = true
		}

		var problems []error
		for _, membership := range expected {
			user := membership.User
			member, found := held[user.UUID]
			switch {
			case !found:
				problems = append(problems, fmt.Errorf("the member %s is missing", user.UUID))
			case member["account_id"] != user.AccountID || member["display_name"] != user.DisplayName ||
				member["nickname"] != user.Nickname || member["email"] != user.Email:
				problems = append(problems, fmt.Errorf("the member %s differs from Bitbucket's", user.UUID))
			case user.Email == "" && withEmail[user.UUID]:
				problems = append(problems, fmt.Errorf("the member %s has an email where Bitbucket answered none", user.UUID))
			}
			if !uuids[user.UUID] {
				problems = append(problems, fmt.Errorf("members lacks %s", user.UUID))
			}
		}

		return errors.Join(problems...)
	}
}
