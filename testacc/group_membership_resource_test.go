package testacc

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

// groupMembershipAddress is the test membership's address in the configuration.
const groupMembershipAddress = "bitbucket_group_membership.test"

func TestGroupMembership_IsAddedImportedAndRemoved(t *testing.T) {
	t.Parallel()
	b := newGroupBackend(t, "tfacc-members")
	member := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             eventually(b.groupsGone("tfacc-members")),
		Steps: []resource.TestStep{
			{
				Config: b.groupMembershipConfig("tfacc-members", member),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(groupMembershipAddress, "group_slug", "tfacc-members"),
					resource.TestCheckResourceAttr(groupMembershipAddress, "uuid", member),
					resource.TestCheckResourceAttr(groupMembershipAddress, "slug", ""),
					b.memberOf("tfacc-members", member),
				),
			},
			{
				Config:                               b.groupMembershipConfig("tfacc-members", member),
				ResourceName:                         groupMembershipAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateId:                        fmt.Sprintf("%s/tfacc-members/%s", b.workspace, member),
			},
			{
				// A new setting changes nothing in Bitbucket.
				Config: b.groupMembershipConfig("tfacc-members", member, "verify = { max_attempts = 5 }"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(groupMembershipAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.memberOf("tfacc-members", member),
			},
			{
				// The group stays; its member goes.
				Config: b.groupConfig("tfacc-members"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(groupMembershipAddress, plancheck.ResourceActionDestroy)},
				},
				Check: eventually(b.noGroupMembers("tfacc-members")),
			},
		},
	})
}

func TestGroupMembership_IsAddedAgainAfterARemovalOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newGroupBackend(t, "tfacc-members-again")
	member := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             eventually(b.groupsGone("tfacc-members-again")),
		Steps: []resource.TestStep{
			{
				Config: b.groupMembershipConfig("tfacc-members-again", member),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Groups.RemoveMember(t.Context(), b.workspace, "tfacc-members-again", member))
					untilShown(t, b.noGroupMembers("tfacc-members-again"))
				},
				Config: b.groupMembershipConfig("tfacc-members-again", member),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(groupMembershipAddress, plancheck.ResourceActionCreate)},
				},
				Check: b.memberOf("tfacc-members-again", member),
			},
		},
	})
}

func TestGroupMembership_IsAddedToItsGroupAgainAfterARename(t *testing.T) {
	t.Parallel()
	b := newGroupBackend(t, "tfacc-members-old-name", "tfacc-members-new-name")
	member := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             eventually(b.groupsGone("tfacc-members-old-name", "tfacc-members-new-name")),
		Steps: []resource.TestStep{
			{
				Config: b.groupMembershipConfig("tfacc-members-old-name", member),
				Check:  b.memberOf("tfacc-members-old-name", member),
			},
			{
				// The rename's new slug replaces the membership, which Terraform removes before the rename.
				Config: b.groupMembershipConfig("tfacc-members-new-name", member),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(groupAddress, plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction(groupMembershipAddress, plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(groupMembershipAddress, "group_slug", "tfacc-members-new-name"),
					b.memberOf("tfacc-members-new-name", member),
				),
			},
		},
	})
}

func TestGroupMembership_IsAddedAgainAfterItsGroupIsDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newGroupBackend(t, "tfacc-members-group-gone")
	member := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             eventually(b.groupsGone("tfacc-members-group-gone")),
		Steps: []resource.TestStep{
			{
				Config: b.groupMembershipConfig("tfacc-members-group-gone", member),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Groups.Delete(t.Context(), b.workspace, "tfacc-members-group-gone"))
					untilShown(t, b.groupsGone("tfacc-members-group-gone"))
				},
				Config: b.groupMembershipConfig("tfacc-members-group-gone", member),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(groupAddress, plancheck.ResourceActionCreate),
						plancheck.ExpectResourceAction(groupMembershipAddress, plancheck.ResourceActionCreate),
					},
				},
				Check: b.memberOf("tfacc-members-group-gone", member),
			},
		},
	})
}

func TestGroupMembership_IsRefusedInAWorkspaceAdministeredAtAtlassian(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	managed := b.fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("managed")))
	group := b.fake.SeedGroup(fakebitbucket.NewGroup(fakebitbucket.Group.WithWorkspace(managed)))
	member := b.fake.SeedWorkspaceMember(managed, fakebitbucket.NewAccount())
	b.fake.AdministerAtAtlassian(managed)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock() + resourceBlock("bitbucket_group_membership",
					`workspace = "managed"`,
					fmt.Sprintf("group_slug = %q", group.Slug),
					fmt.Sprintf("uuid = %q", member.UUID),
				),
				ExpectError: regexp.MustCompile(`(?s)Cannot add member .* of group .*managed in Atlassian\s+Administration` +
					`.*Make the change at\s+admin.atlassian.com instead`),
			},
		},
	})
}

func TestGroupMembership_RefusesAMemberTheGroupHasAndNamesItsImportID(t *testing.T) {
	t.Parallel()
	b := newGroupBackend(t, "tfacc-members-taken")
	member := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             eventually(b.groupsGone("tfacc-members-taken")),
		Steps: []resource.TestStep{
			{
				Config: b.groupConfig("tfacc-members-taken"),
			},
			{
				PreConfig: func() {
					untilShown(t, func(ctx context.Context) error {
						_, err := b.client.Groups.AddMember(ctx, b.workspace, "tfacc-members-taken", member)
						return err
					})
				},
				Config: b.groupMembershipConfig("tfacc-members-taken", member),
				ExpectError: regexp.MustCompile(fmt.Sprintf(
					`(?s)Bitbucket already has the member %s of group tfacc-members-taken.*'%s/tfacc-members-taken/%s'`,
					regexp.QuoteMeta(member), regexp.QuoteMeta(b.workspace), regexp.QuoteMeta(member),
				)),
			},
		},
	})
}

func TestGroupMembership_RefusesAUUIDWithoutBracesAtPlanTime(t *testing.T) {
	t.Parallel()
	b := newFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.groupMembershipConfig("developers", "0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`must be an account's UUID in braces`),
			},
		},
	})
}

// groupMembershipConfig is the test group at name, with the account uuid as its member and arguments
// added, one a line.
func (b *backend) groupMembershipConfig(name, uuid string, arguments ...string) string {
	return b.groupConfig(name) + fmt.Sprintf(`
resource "bitbucket_group_membership" "test" {
  workspace  = %q
  group_slug = bitbucket_group.test.slug
  uuid       = %q
  %s
}
`, b.workspace, uuid, strings.Join(arguments, "\n  "))
}
