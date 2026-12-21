package testacc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

// envGroupTestWorkspace names a workspace that takes group writes, which the test workspace does not:
// the group tests write there, with the credential the environment holds, in groups whose slugs start
// with tfacc-, and fail when one of theirs is there before them or after them.
const envGroupTestWorkspace = "BITBUCKET_GROUP_TEST_WORKSPACE"

// groupAddress is the test group's address in the configuration.
const groupAddress = "bitbucket_group.test"

func TestGroup_IsCreatedImportedChangedRenamedAndDeleted(t *testing.T) {
	t.Parallel()
	b := newGroupBackend(t, "tfacc-group", "tfacc-group-renamed")
	var sent int

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             eventually(b.groupsGone("tfacc-group", "tfacc-group-renamed")),
		Steps: []resource.TestStep{
			{
				Config: b.groupConfig("tfacc-group"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(groupAddress, "slug", "tfacc-group"),
					resource.TestCheckResourceAttr(groupAddress, "email_forwarding_disabled", "false"),
					b.groupHolds("tfacc-group", "tfacc-group", false),
				),
			},
			{
				Config:                               b.groupConfig("tfacc-group"),
				ResourceName:                         groupAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "slug",
				ImportStateId:                        b.workspace + "/tfacc-group",
			},
			{
				Config: b.groupConfig("tfacc-group", "email_forwarding_disabled = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(groupAddress, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(groupAddress, tfjsonpath.New("slug"), knownvalue.StringExact("tfacc-group")),
					},
				},
				Check: b.groupHolds("tfacc-group", "tfacc-group", true),
			},
			{
				// A new setting sends nothing to Bitbucket and keeps the slug.
				PreConfig: func() { sent = b.sentUpdates() },
				Config:    b.groupConfig("tfacc-group", "email_forwarding_disabled = true", "verify = { max_attempts = 5 }"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(groupAddress, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(groupAddress, tfjsonpath.New("slug"), knownvalue.StringExact("tfacc-group")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					func(*terraform.State) error {
						if updates := b.sentUpdates() - sent; updates != 0 {
							return fmt.Errorf("a new setting sent %d updates", updates)
						}

						return nil
					},
					b.groupHolds("tfacc-group", "tfacc-group", true),
				),
			},
			{
				// A new name gives the group a new slug, and the update keeps email_forwarding_disabled.
				Config: b.groupConfig("tfacc-group-renamed", "email_forwarding_disabled = true"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(groupAddress, plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue(groupAddress, tfjsonpath.New("slug")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(groupAddress, "slug", "tfacc-group-renamed"),
					b.groupHolds("tfacc-group-renamed", "tfacc-group-renamed", true),
					eventually(b.groupsGone("tfacc-group")),
				),
			},
		},
	})
}

func TestGroup_IsCreatedWithEmailForwardingDisabledInOneApply(t *testing.T) {
	t.Parallel()
	b := newGroupBackend(t, "tfacc-group-no-forwarding")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             eventually(b.groupsGone("tfacc-group-no-forwarding")),
		Steps: []resource.TestStep{
			{
				Config: b.groupConfig("tfacc-group-no-forwarding", "email_forwarding_disabled = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(groupAddress, "email_forwarding_disabled", "true"),
					b.groupHolds("tfacc-group-no-forwarding", "tfacc-group-no-forwarding", true),
				),
			},
		},
	})
}

func TestGroup_IsCreatedAgainAfterADeleteOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newGroupBackend(t, "tfacc-group-again")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             eventually(b.groupsGone("tfacc-group-again")),
		Steps: []resource.TestStep{
			{
				Config: b.groupConfig("tfacc-group-again"),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Groups.Delete(t.Context(), b.workspace, "tfacc-group-again"))
					untilShown(t, b.groupsGone("tfacc-group-again"))
				},
				Config: b.groupConfig("tfacc-group-again"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(groupAddress, plancheck.ResourceActionCreate)},
				},
				Check: b.groupHolds("tfacc-group-again", "tfacc-group-again", false),
			},
		},
	})
}

func TestGroup_RefusesANameTheWorkspaceHasAndNamesItsImportID(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	b.fake.SeedGroup(fakebitbucket.NewGroup(
		fakebitbucket.Group.WithWorkspace(b.seeded),
		fakebitbucket.Group.WithName("developers"),
		fakebitbucket.Group.WithSlug("developers"),
	))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.groupConfig("developers"),
				ExpectError: regexp.MustCompile(`(?s)Bitbucket already has the group developers.*terraform import 'bitbucket_group.<name>' 'acme/developers'`),
			},
		},
	})
}

func TestGroup_IsRefusedInAWorkspaceAdministeredAtAtlassian(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	workspace := b.workspace
	if !b.againstTestWorkspace() {
		managed := b.fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("managed")))
		b.fake.AdministerAtAtlassian(managed)
		workspace = managed.Slug
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock() + fmt.Sprintf(`
resource "bitbucket_group" "test" {
  workspace = %q
  name      = "tfacc-group-refused"
}
`, workspace),
				ExpectError: regexp.MustCompile(`(?s)Cannot create group tfacc-group-refused.*managed in Atlassian\s+Administration` +
					`.*Make the change at\s+admin.atlassian.com instead`),
			},
		},
	})
}

// newGroupBackend returns the workspace BITBUCKET_GROUP_TEST_WORKSPACE names, once none of slugs names
// a group there. Without it the test runs on a fake of its own, and skips against the test workspace.
func newGroupBackend(t *testing.T, slugs ...string) *backend {
	t.Helper()

	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("Terraform tests skipped unless env '%s' set", resource.EnvTfAcc)
	}

	workspace := os.Getenv(envGroupTestWorkspace)
	if workspace == "" {
		if os.Getenv(envTestWorkspace) != "" {
			t.Skipf("the test workspace takes no group write; %s names a workspace that does", envGroupTestWorkspace)
		}

		return newFake(t)
	}

	b, err := testWorkspace(workspace)
	require.NoError(t, err)
	require.NoError(t, b.groupsGone(slugs...)(t.Context()), "before the test")

	return b
}

// groupConfig is the test group with name and arguments added, one a line.
func (b *backend) groupConfig(name string, arguments ...string) string {
	return b.providerBlock() + fmt.Sprintf(`
resource "bitbucket_group" "test" {
  workspace = %q
  name      = %q
  %s
}
`, b.workspace, name, strings.Join(arguments, "\n  "))
}

// groupHolds checks that Bitbucket holds the group at slug with name and the email forwarding setting.
func (b *backend) groupHolds(slug, name string, forwardingDisabled bool) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		group, err := b.client.Groups.Get(ctx, b.workspace, slug)
		if err != nil {
			return err
		}

		held := group.EmailForwardingDisabled != nil && *group.EmailForwardingDisabled

		return errors.Join(
			expect(group.Name == name, fmt.Sprintf("the name %s, not %s", name, group.Name)),
			expect(held == forwardingDisabled, fmt.Sprintf("email_forwarding_disabled %t", forwardingDisabled)),
		)
	})
}

// groupsGone returns a check that none of slugs names a group of the workspace.
func (b *backend) groupsGone(slugs ...string) func(context.Context) error {
	return func(ctx context.Context) error {
		var held []string
		for _, slug := range slugs {
			_, err := b.client.Groups.Get(ctx, b.workspace, slug)
			switch {
			case err == nil:
				held = append(held, slug)
			case !errors.Is(err, client.ErrNotFound):
				return err
			}
		}

		if len(held) > 0 {
			return fmt.Errorf("the workspace %s holds the groups %s, which a run stopped before its cleanup "+
				"leaves; delete them", b.workspace, strings.Join(held, ", "))
		}

		return nil
	}
}

// noGroupMembers checks that the group at slug has no member, as a group whose memberships are gone.
func (b *backend) noGroupMembers(slug string) func(context.Context) error {
	return func(ctx context.Context) error {
		members, err := b.client.Groups.ListMembers(ctx, b.workspace, slug)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		return expect(len(members) == 0, fmt.Sprintf("no member in the group %s, not %d", slug, len(members)))
	}
}

// memberOf returns a check that the group at slug lists the account uuid.
func (b *backend) memberOf(slug, uuid string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		members, err := b.client.Groups.ListMembers(ctx, b.workspace, slug)
		if err != nil {
			return err
		}

		for _, member := range members {
			if strings.EqualFold(member.UUID, uuid) {
				return nil
			}
		}

		return expect(false, fmt.Sprintf("the member %s in the group %s", uuid, slug))
	})
}
