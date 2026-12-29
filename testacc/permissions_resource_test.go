package testacc

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/stretchr/testify/assert"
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
						Config: kind.config(b, p, parent),
					},
					{
						// Bitbucket leaves a new repository's creator without admin now and then.
						PreConfig: func() {
							require.NoError(t, kind.write(t.Context(), b, parent, me, models.PermissionAdmin))
						},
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

func TestRepositoryGroupPermission_TakesOverTheGroupsDefaultOnANewRepository(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		permission     string
		expectedWrites int
	}{
		{
			name:           "lower",
			permission:     models.PermissionRead,
			expectedWrites: 1,
		},
		{
			name:           "higher",
			permission:     models.PermissionAdmin,
			expectedWrites: 1,
		},
		{
			name:           "same",
			permission:     models.PermissionWrite,
			expectedWrites: 0,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			kind := permissionKindOf(repositoryGroupPermission)
			parent := kind.parentName(testCase.name)
			group := b.groupWithDefault(models.PermissionWrite)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						// One apply makes the repository and the permission.
						Config: kind.config(b, p, parent, kind.grant(group, testCase.permission)...),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(kind.address(), "permission", testCase.permission),
							kind.holds(b, parent, group, testCase.permission),
						),
					},
				},
			})

			assert.Equal(t, testCase.expectedWrites, b.sentPermissions(), "the writes of the permission")
		})
	}
}

func TestRepositoryGroupPermission_TakesOverTheGroupsDefaultOnAnExistingRepository(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := permissionKindOf(repositoryGroupPermission)
	parent := kind.parentName("existing")
	group := b.groupWithDefault(models.PermissionWrite)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: kind.config(b, p, parent),
				Check:  kind.holds(b, parent, group, models.PermissionWrite),
			},
			{
				Config: kind.config(b, p, parent, kind.grant(group, models.PermissionRead)...),
				Check:  kind.holds(b, parent, group, models.PermissionRead),
			},
		},
	})
}

func TestRepositoryGroupPermission_RefusesAPermissionOtherThanTheGroupsDefault(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		permission string
	}{
		{
			name:       "another",
			permission: models.PermissionAdmin,
		},
		{
			name:       "as-configured",
			permission: models.PermissionRead,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			kind := permissionKindOf(repositoryGroupPermission)
			parent := kind.parentName(testCase.name)
			group := b.groupWithDefault(models.PermissionWrite)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config: kind.config(b, p, parent),
						Check:  kind.holds(b, parent, group, models.PermissionWrite),
					},
					{
						PreConfig: func() {
							require.NoError(t, kind.write(t.Context(), b, parent, group, models.PermissionRead))
						},
						Config:      kind.config(b, p, parent, kind.grant(group, testCase.permission)...),
						ExpectError: alreadyGranted(kind.importID(b, parent, group), models.PermissionRead),
					},
				},
			})
		})
	}
}

func TestProjectGroupPermission_RefusesAPermissionEqualToTheGroupsDefault(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := permissionKindOf(projectGroupPermission)
	parent := kind.parentName("default")
	group := b.groupWithDefault(models.PermissionWrite)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// Bitbucket gives a group its default on a repository only.
				Config: kind.config(b, p, parent),
				Check:  kind.holds(b, parent, group, models.PermissionNone),
			},
			{
				PreConfig: func() {
					require.NoError(t, kind.write(t.Context(), b, parent, group, models.PermissionWrite))
				},
				Config:      kind.config(b, p, parent, kind.grant(group, models.PermissionRead)...),
				ExpectError: alreadyGranted(kind.importID(b, parent, group), models.PermissionWrite),
			},
		},
	})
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

func TestPermissions_RefuseAtPlanTimeToBeChangedByAnOAuthConsumer(t *testing.T) {
	t.Parallel()

	for _, kind := range permissionKinds() {
		t.Run(kind.resourceType, func(t *testing.T) {
			t.Parallel()
			b := newFake(t)
			p := b.parents(t)
			parent := kind.parentName("login")
			subject, other := kind.subject(t, b), kind.subject(t, b)
			granted := kind.config(b, p, parent, kind.grant(subject, models.PermissionRead)...)
			consumerConfig := func(arguments ...string) string {
				return kind.config(b.asConsumer(), p, parent, arguments...)
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      consumerConfig(kind.grant(subject, models.PermissionRead)...),
						PlanOnly:    true,
						ExpectError: cannotSetWithAConsumer(),
					},
					{
						Config: granted,
					},
					{
						// The consumer may read the permission, so a plan that changes nothing goes through.
						Config: consumerConfig(kind.grant(subject, models.PermissionRead)...),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
						},
					},
					{
						// Bitbucket holds no verify, so its change sends nothing.
						Config: consumerConfig(append(kind.grant(subject, models.PermissionRead), "verify = { max_attempts = 4 }")...),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(kind.address(), plancheck.ResourceActionUpdate)},
						},
					},
					{
						Config:      consumerConfig(kind.grant(subject, models.PermissionAdmin)...),
						PlanOnly:    true,
						ExpectError: cannotSetWithAConsumer(),
					},
					{
						Config:      consumerConfig(kind.grant(other, models.PermissionRead)...),
						PlanOnly:    true,
						ExpectError: cannotSetWithAConsumer(),
					},
					{
						// Terraform names no resource in the error of one that left the configuration.
						Config:   consumerConfig(),
						PlanOnly: true,
						ExpectError: consumerRefusal(
							fmt.Sprintf("Cannot remove the %s with an OAuth consumer", kind.named(b, parent, subject)),
							"Terraform removes a resource with the provider block of its last apply.",
						),
					},
					{
						Config: granted,
					},
				},
			})

			assertConsumerOnlyRead(t, b)
		})
	}
}

func TestPermissions_RefuseInTheApplyAChangeByAnOAuthConsumerThatThePlanCouldNotSee(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	p := b.parents(t)
	kind := permissionKinds()[0]
	parent := kind.parentName("unknown")
	subject := kind.subject(t, b)
	// Any change of the input makes terraform_data's whole output unknown until the apply.
	config := func(b *backend, permission, note string) string {
		return kind.config(b, p, parent,
			fmt.Sprintf("%s = %q", kind.subjectAttribute, subject),
			"permission = terraform_data.level.output.permission",
		) + namedResourceBlock("terraform_data", "level", fmt.Sprintf("input = { permission = %q, note = %q }", permission, note))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// A create is a change, whatever the permission turns out to be.
				Config:      config(b.asConsumer(), models.PermissionRead, "new"),
				PlanOnly:    true,
				ExpectError: cannotSetWithAConsumer(),
			},
			{
				Config: config(b, models.PermissionRead, "first"),
			},
			{
				Config: config(b.asConsumer(), models.PermissionRead, "second"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectUnknownValue(kind.address(), tfjsonpath.New("permission"))},
				},
			},
			{
				Config:      config(b.asConsumer(), models.PermissionAdmin, "third"),
				ExpectError: regexp.MustCompile(fmt.Sprintf("(?s)Error running apply:.*%s", cannotSetWithAConsumer())),
			},
			{
				Config: config(b, models.PermissionRead, "fourth"),
			},
		},
	})

	assertConsumerOnlyRead(t, b)
}

func TestPermissions_RefuseAnOAuthConsumerFromTheEnvironment(t *testing.T) {
	setEnvironment(t, map[string]string{
		"BITBUCKET_EMAIL":               "",
		"BITBUCKET_API_TOKEN":           "",
		"BITBUCKET_OAUTH_CLIENT_ID":     fakebitbucket.OAuthKey,
		"BITBUCKET_OAUTH_CLIENT_SECRET": fakebitbucket.OAuthSecret,
	})
	b := newFake(t)
	kind := permissionKinds()[0]
	arguments := append(
		[]string{fmt.Sprintf("workspace = %q", b.workspace), `repository = "website"`},
		kind.grant(kind.subject(t, b), models.PermissionRead)...,
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:   b.endpointBlock() + resourceBlock(kind.resourceType, arguments...),
				PlanOnly: true,
				ExpectError: wrappedMessage("The provider logs in with an OAuth consumer: oauth_client_id from " +
					"BITBUCKET_OAUTH_CLIENT_ID, oauth_client_secret from BITBUCKET_OAUTH_CLIENT_SECRET."),
			},
		},
	})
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
