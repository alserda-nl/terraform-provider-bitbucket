package testacc

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// noExplicitPermission matches the refusal of an import of a user or group Bitbucket answers none for.
var noExplicitPermission = regexp.MustCompile(`holds\s+no\s+explicit\s+permission`)

func TestPermissions_AreGrantedImportedChangedAndRemoved(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)
			parent := kind.parentName("lifecycle")
			subject := kind.subject(t, b)
			accountID := resource.TestCheckNoResourceAttr(kind.address(), "account_id")
			if kind.subjectAttribute == "user_id" {
				accountID = resource.TestMatchResourceAttr(kind.address(), "account_id", regexp.MustCompile(`.`))
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(b, p, parent, kind.grant(subject, models.PermissionRead)...),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(kind.address(), "permission", models.PermissionRead),
							accountID,
							kind.holds(b, parent, subject, models.PermissionRead),
						),
					},
					{
						Config:                               kind.config(b, p, parent, kind.grant(subject, models.PermissionRead)...),
						ResourceName:                         kind.address(),
						ImportState:                          true,
						ImportStateVerify:                    true,
						ImportStateVerifyIdentifierAttribute: kind.subjectAttribute,
						ImportStateId:                        kind.importID(b, parent, subject),
					},
					{
						Config: kind.config(b, p, parent, kind.grant(subject, models.PermissionAdmin)...),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(kind.address(), plancheck.ResourceActionUpdate)},
						},
						Check: kind.holds(b, parent, subject, models.PermissionAdmin),
					},
					{
						Config: kind.config(b, p, parent),
						Check:  kind.holds(b, parent, subject, models.PermissionNone),
					},
				},
			})
		})
	}
}

func TestPermissions_TakeBackChangesMadeOutsideTerraform(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)
			parent := kind.parentName("outside")
			subject := kind.subject(t, b)
			config := kind.config(b, p, parent, kind.grant(subject, models.PermissionWrite)...)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: config,
					},
					{
						PreConfig: func() {
							require.NoError(t, kind.write(t.Context(), b, parent, subject, models.PermissionRead))
						},
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(kind.address(), plancheck.ResourceActionUpdate)},
						},
						Check: kind.holds(b, parent, subject, models.PermissionWrite),
					},
					{
						PreConfig: func() {
							require.NoError(t, kind.remove(t.Context(), b, parent, subject))
						},
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(kind.address(), plancheck.ResourceActionCreate)},
						},
						Check: kind.holds(b, parent, subject, models.PermissionWrite),
					},
				},
			})
		})
	}
}

func TestPermissions_RefuseToImportNoneOrToTakeOverAPermissionGrantedOutsideTerraform(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)
			parent := kind.parentName("refused")
			subject := kind.subject(t, b)
			config := kind.config(b, p, parent, kind.grant(subject, models.PermissionWrite)...)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(b, p, parent),
					},
					{
						Config:        config,
						ResourceName:  kind.address(),
						ImportState:   true,
						ImportStateId: kind.importID(b, parent, subject),
						ExpectError:   noExplicitPermission,
					},
					{
						PreConfig: func() {
							// The repository or project made in the first step can answer 404 for a while.
							untilShown(t, func(ctx context.Context) error {
								return kind.write(ctx, b, parent, subject, models.PermissionRead)
							})
						},
						Config:      config,
						ExpectError: alreadyGranted(kind.importID(b, parent, subject), models.PermissionRead),
					},
				},
			})
		})
	}
}

func TestUserPermissions_TakeOverTheCreatorsAdminByImport(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKindsOf("user_id") {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)
			parent := kind.parentName("creator")
			me := b.loginAccount(t)
			importID := kind.importID(b, parent, me)
			importBlock := fmt.Sprintf("import {\n  to = %s\n  id = %q\n}\n", kind.address(), importID)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						// The creator holds admin, which a read right after the create can still miss.
						Config: kind.config(b, p, parent),
						Check:  kind.holds(b, parent, me, models.PermissionAdmin),
					},
					{
						Config:      kind.config(b, p, parent, kind.grant(me, models.PermissionAdmin)...),
						ExpectError: alreadyGranted(importID, models.PermissionAdmin),
					},
					{
						Config: kind.config(b, p, parent, kind.grant(me, models.PermissionAdmin)...) + importBlock,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(kind.address(), plancheck.ResourceActionNoop)},
						},
						Check: kind.holds(b, parent, me, models.PermissionAdmin),
					},
					{
						Config: kind.config(b, p, parent, kind.grant(me, models.PermissionWrite)...),
						Check:  kind.holds(b, parent, me, models.PermissionWrite),
					},
					{
						Config: kind.config(b, p, parent),
						Check:  kind.holds(b, parent, me, models.PermissionNone),
					},
					{
						Config:        kind.config(b, p, parent, kind.grant(me, models.PermissionWrite)...),
						ResourceName:  kind.address(),
						ImportState:   true,
						ImportStateId: importID,
						ExpectError:   noExplicitPermission,
					},
				},
			})
		})
	}
}

func TestUserPermissions_GrantAnotherMemberAndTakeTheirAccountID(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKindsOf("user_id") {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			parent := kind.parentName("member")
			member := b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(b, p, parent, kind.grant(member.UUID, models.PermissionWrite)...),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(kind.address(), "account_id", member.AccountID),
							kind.holds(b, parent, member.UUID, models.PermissionWrite),
						),
					},
				},
			})
		})
	}
}

func TestUserPermissions_PassOnTheRefusalOfAUserWhoIsNotAMember(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKindsOf("user_id") {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			other := b.fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("other")))
			outsider := b.fake.SeedWorkspaceMember(other, fakebitbucket.NewAccount())

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      kind.config(b, p, kind.parentName("outsider"), kind.grant(outsider.UUID, models.PermissionRead)...),
						ExpectError: regexp.MustCompile(`The\s+user\s+must\s+be\s+a\s+member\s+of\s+the\s+workspace`),
					},
				},
			})
		})
	}
}

func TestUserPermissions_RefuseAnAccountThatDoesNotExist(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKindsOf("user_id") {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			nobody := fakebitbucket.NewAccount()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      kind.config(b, p, kind.parentName("nobody"), kind.grant(nobody.UUID, models.PermissionRead)...),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)does\s+not\s+find\s+the.*user\s+%s`, regexp.QuoteMeta(nobody.UUID))),
					},
				},
			})
		})
	}
}

func TestGroupPermissions_PassOnTheRefusalOfAGroupNamedOtherwiseThanByItsUUID(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKindsOf("group_slug") {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      kind.config(b, p, kind.parentName("named"), kind.grant("developers", models.PermissionRead)...),
						ExpectError: regexp.MustCompile(`developers\s+is\s+not\s+a\s+valid\s+UUID`),
					},
				},
			})
		})
	}
}

func TestGroupPermissions_RefuseAGroupThatDoesNotExist(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKindsOf("group_slug") {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			nothing := "0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f"

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      kind.config(b, p, kind.parentName("nothing"), kind.grant(nothing, models.PermissionRead)...),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)does\s+not\s+find\s+the.*group\s+%s`, nothing)),
					},
				},
			})
		})
	}
}

func TestPermissions_RefuseAtPlanTimeWhatBitbucketRefuses(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	block := func(resourceType string, arguments ...string) string {
		return b.providerBlock() + resourceBlock(resourceType, append([]string{fmt.Sprintf("workspace = %q", b.workspace)}, arguments...)...)
	}
	notOneOf := regexp.MustCompile(`(?s)Attribute\s+permission\s+value\s+must\s+be\s+one\s+of`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      block(repositoryUserPermission, `repository = "website"`, `user_id = "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"`, `permission = "none"`),
				ExpectError: notOneOf,
			},
			{
				Config:      block(repositoryGroupPermission, `repository = "website"`, `group_slug = "developers"`, `permission = "create-repo"`),
				ExpectError: notOneOf,
			},
			{
				Config:      block(projectGroupPermission, `project_key = "WEB"`, `group_slug = "developers"`, `permission = "CREATE-REPO"`),
				ExpectError: notOneOf,
			},
			{
				Config:      block(projectUserPermission, `project_key = "WEB"`, `user_id = "557058:0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f"`, `permission = "read"`),
				ExpectError: regexp.MustCompile(`must\s+be\s+an\s+account's\s+UUID\s+in\s+braces`),
			},
		},
	})
}

// alreadyGranted matches the refusal of a create that finds permission granted outside Terraform, with
// the import id it names.
func alreadyGranted(importID, permission string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`(?s)Bitbucket\s+already\s+has\s+the\s+permission.*:\s+%s.*%s`, permission, regexp.QuoteMeta(importID)))
}
