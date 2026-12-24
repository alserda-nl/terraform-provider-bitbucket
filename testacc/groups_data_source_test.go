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

// groupsAddress is the test groups data source's address in the configuration.
const groupsAddress = "data.bitbucket_groups.test"

func TestGroups_ListsEveryGroupWithItsMembers(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	if !b.againstTestWorkspace() {
		b.seedGroup(t, "developers", fakebitbucket.NewAccount(), fakebitbucket.NewAccount())
		b.seedGroup(t, "guests")
	}

	expected, err := b.client.Groups.List(t.Context(), b.workspace)
	require.NoError(t, err)
	require.NotEmpty(t, expected)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.groupsConfig(b.workspace),
				Check:  groupsAre(expected),
			},
		},
	})
}

func TestGroups_IsEmptyInAWorkspaceWithoutGroups(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.groupsConfig(b.workspace),
				Check:  resource.TestCheckResourceAttr(groupsAddress, "groups.#", "0"),
			},
		},
	})
}

func TestGroups_NamesAWorkspaceThatDoesNotExist(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.groupsConfig("nobody"),
				ExpectError: regexp.MustCompile(`Error: Cannot list the groups of workspace nobody(?s:.*)404\s+Not\s+Found`),
			},
		},
	})
}

// groupsConfig is the test groups data source of workspace.
func (b *backend) groupsConfig(workspace string) string {
	return b.providerBlock() + fmt.Sprintf("data \"bitbucket_groups\" \"test\" {\n  workspace = %q\n}\n", workspace)
}

// seedGroup makes a group named slug, with members, in the fake's workspace.
func (b *backend) seedGroup(t *testing.T, slug string, members ...models.Account) {
	t.Helper()

	b.fake.SeedGroup(fakebitbucket.NewGroup(
		fakebitbucket.Group.WithWorkspace(b.seeded),
		fakebitbucket.Group.WithName(slug),
		fakebitbucket.Group.WithSlug(slug),
	))
	for _, member := range members {
		b.fake.SeedWorkspaceMember(b.seeded, member)
		_, err := b.client.Groups.AddMember(t.Context(), b.workspace, slug, member.UUID)
		require.NoError(t, err)
	}
}

// groupsAre checks that the data source holds the expected groups with their members, naming a group by
// its slug and a member by its UUID alone.
func groupsAre(expected []models.GroupV1) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		attributes := state.RootModule().Resources[groupsAddress].Primary.Attributes
		problems := []error{countIs(attributes, "groups", len(expected))}

		held := make(map[string]string, len(expected))
		for i := range expected {
			group := fmt.Sprintf("groups.%d", i)
			held[attributes[group+".slug"]] = group
		}

		for _, group := range expected {
			address, found := held[group.Slug]
			if !found {
				problems = append(problems, fmt.Errorf("the group %s is missing", group.Slug))
				continue
			}

			problems = append(problems, groupIs(attributes, address, group))
		}

		return errors.Join(problems...)
	}
}

// groupIs checks that the state's attributes hold group and its members at address.
func groupIs(attributes map[string]string, address string, group models.GroupV1) error {
	permission := ""
	if group.Permission != nil {
		permission = *group.Permission
	}
	forwardingDisabled := group.EmailForwardingDisabled != nil && *group.EmailForwardingDisabled

	problems := []error{countIs(attributes, address+".members", len(group.Members))}
	for field, value := range map[string]string{
		"name":                      group.Name,
		"permission":                permission,
		"auto_add":                  strconv.FormatBool(group.AutoAdd),
		"email_forwarding_disabled": strconv.FormatBool(forwardingDisabled),
	} {
		if attributes[address+"."+field] != value {
			problems = append(problems, fmt.Errorf("the group %s has another %s than Bitbucket's", group.Slug, field))
		}
	}

	held := make(map[string]string, len(group.Members))
	for i := range group.Members {
		member := fmt.Sprintf("%s.members.%d", address, i)
		held[attributes[member+".uuid"]] = member
	}

	for _, member := range group.Members {
		at, found := held[member.UUID]
		switch {
		case !found:
			problems = append(problems, fmt.Errorf("the group %s lacks the member %s", group.Slug, member.UUID))
		case attributes[at+".account_id"] != member.AccountID || attributes[at+".display_name"] != member.DisplayName ||
			attributes[at+".nickname"] != member.Nickname:
			problems = append(problems, fmt.Errorf("the member %s differs from Bitbucket's", member.UUID))
		}
	}

	return errors.Join(problems...)
}

// countIs checks that the state's attributes hold count elements of the set at address.
func countIs(attributes map[string]string, address string, count int) error {
	if held := attributes[address+".#"]; held != strconv.Itoa(count) {
		return fmt.Errorf("%s holds %s elements, where Bitbucket lists %d", address, held, count)
	}

	return nil
}
