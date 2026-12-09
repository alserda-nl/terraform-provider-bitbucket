package testacc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// projectAddress is the test project's address in the configuration.
const projectAddress = "bitbucket_project.test"

// projectKeyRuleMessage is how the plan refuses a key Bitbucket would refuse.
const projectKeyRuleMessage = "must start with a letter and hold only ASCII letters, digits and underscores"

// onePixel is a PNG of one pixel, as a data URL.
const onePixel = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

// anotherPixel is a PNG of one pixel of another colour, as a data URL.
const anotherPixel = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNgSDsDAAGcATPhsmC5AAAAAElFTkSuQmCC"

func TestProject_IsCreatedRenamedImportedAndDestroyed(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	var uuid string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.projectGone(t, key+"_RENAMED"),
		Steps: []resource.TestStep{
			{
				Config: b.projectConfig(keyArgument(key), nameArgument(key), `description = "first"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(projectAddress, "key", key),
					resource.TestCheckResourceAttr(projectAddress, "description", "first"),
					resource.TestCheckResourceAttr(projectAddress, "is_private", "true"),
					resource.TestCheckResourceAttr(projectAddress, "has_publicly_visible_repos", "false"),
					resource.TestMatchResourceAttr(projectAddress, "uuid", regexp.MustCompile(`^\{[0-9a-f-]{36}\}$`)),
					b.projectHolds(t, key, nameOf(key), "first", true),
					keptIn(projectAddress, "uuid", &uuid),
				),
			},
			{
				// A new key renames the project, which keeps its UUID, and the old key no longer answers.
				Config: b.projectConfig(keyArgument(key+"_RENAMED"), nameArgument(key+" renamed"), "is_private = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(projectAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(projectAddress, "description", ""),
					resource.TestCheckResourceAttrPtr(projectAddress, "uuid", &uuid),
					b.projectHolds(t, key+"_RENAMED", nameOf(key+" renamed"), "", false),
					b.projectGone(t, key),
				),
			},
			{
				ResourceName:                         projectAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateId:                        b.workspace + "/" + key + "_RENAMED",
			},
		},
	})
}

func TestProject_KeepsItsRepositoriesWhenItsKeyChanges(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	moved := b.projectConfig(keyArgument(key+"_MOVED"), nameArgument(key))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.projectGone(t, key+"_MOVED"),
		Steps: []resource.TestStep{
			{
				Config: b.projectConfig(keyArgument(key), nameArgument(key)),
			},
			{
				PreConfig: func() {
					b.createRepositoryOutside(t, parents{projectKey: key}, "tfacc-rekeyed", "TFACC Rekeyed")
				},
				Config: moved,
				Check: b.repositoryHolds(t, "tfacc-rekeyed", func(read repositoryState) error {
					return expect(read.repository.Project.Key == key+"_MOVED", "the repository in the project at its new key")
				}),
			},
			{
				// Bitbucket deletes only an empty project.
				PreConfig: func() {
					require.NoError(t, b.client.Repositories.Delete(t.Context(), b.workspace, "tfacc-rekeyed"))
				},
				Config: moved,
			},
		},
	})
}

func TestProject_FindsItsKeyChangedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	config := b.projectConfig(keyArgument(key), nameArgument(key))
	var uuid string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.projectGone(t, key+"_OUTSIDE"),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  keptIn(projectAddress, "uuid", &uuid),
			},
			{
				// The refresh finds the project by its UUID, and the apply renames it back.
				PreConfig: func() {
					b.changeProjectOutside(t, key, models.ProjectUpdate{Key: new(key + "_OUTSIDE")})
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(projectAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(projectAddress, "uuid", &uuid),
					b.projectHolds(t, key, nameOf(key), "", true),
				),
			},
		},
	})
}

func TestProject_RefusesAStaleKeyWithoutARefresh(t *testing.T) {
	// Without a refresh the update would go to the old key, where Bitbucket's PUT makes a new project.
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	t.Cleanup(func() {
		b.removeProject(t, key)
		b.removeProject(t, key+"_OUTSIDE")
	})
	run := newTerraformRun(t)
	configuration := func(description string) string {
		return terraformBlock(ourProvider()) + b.projectConfig(keyArgument(key), nameArgument(key), fmt.Sprintf("description = %q", description))
	}

	run.write("main.tf", configuration("first"))
	run.terraform("init", "-input=false")
	run.terraform("apply", "-auto-approve", "-input=false")
	b.changeProjectOutside(t, key, models.ProjectUpdate{Key: new(key + "_OUTSIDE")})
	run.write("main.tf", configuration("second"))

	output := run.terraformFails("apply", "-auto-approve", "-input=false", "-refresh=false")

	require.Regexp(t, wrappedMessage(fmt.Sprintf("The key %s no longer names the project in the state", key)), output)
	require.NoError(t, b.projectGone(t, key)(nil))

	// A refresh finds the project by its UUID, and the apply renames it back.
	run.terraform("apply", "-auto-approve", "-input=false")
	require.NoError(t, b.projectHolds(t, key, nameOf(key), "second", true)(nil))
	run.terraform("destroy", "-auto-approve", "-input=false")
}

func TestProject_RefreshesPastAnotherProjectAtItsOldKey(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	var uuid, other string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			b.projectGone(t, key+"_OUTSIDE"),
			b.projectIs(t, key, &other),
		),
		Steps: []resource.TestStep{
			{
				Config: b.projectConfig(keyArgument(key), nameArgument(key)),
				Check:  keptIn(projectAddress, "uuid", &uuid),
			},
			{
				// The refresh keeps the project of the state's UUID, found at its new key.
				PreConfig: func() {
					b.changeProjectOutside(t, key, models.ProjectUpdate{Key: new(key + "_OUTSIDE")})
					other = b.createProjectOutside(t, key).UUID
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(projectAddress, "uuid", &uuid),
					resource.TestCheckResourceAttr(projectAddress, "key", key+"_OUTSIDE"),
				),
			},
		},
	})
}

func TestProject_DestroysItselfAndNotAnotherProjectAtItsOldKey(t *testing.T) {
	// Without a refresh the state still holds the old key, which now names another project.
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	t.Cleanup(func() { b.removeProject(t, key+"_OUTSIDE") })
	run := newTerraformRun(t)

	run.write("main.tf", terraformBlock(ourProvider())+b.projectConfig(keyArgument(key), nameArgument(key)))
	run.terraform("init", "-input=false")
	run.terraform("apply", "-auto-approve", "-input=false")
	b.changeProjectOutside(t, key, models.ProjectUpdate{Key: new(key + "_OUTSIDE")})
	other := b.createProjectOutside(t, key).UUID

	run.terraform("destroy", "-auto-approve", "-input=false", "-refresh=false")

	require.NoError(t, b.projectGone(t, key+"_OUTSIDE")(nil))
	require.NoError(t, b.projectIs(t, key, &other)(nil))
}

func TestProject_ShowsAChangeMadeOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	config := b.projectConfig(keyArgument(key), nameArgument(key), `description = "configured"`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					b.changeProjectOutside(t, key, models.ProjectUpdate{Description: new("changed"), IsPrivate: new(false)})
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(projectAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.projectHolds(t, key, nameOf(key), "configured", true),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Projects.Delete(t.Context(), b.workspace, key))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(projectAddress, plancheck.ResourceActionCreate)},
				},
				Check: b.projectHolds(t, key, nameOf(key), "configured", true),
			},
		},
	})
}

func TestProject_NamesTheImportIDOfAKeyBitbucketHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	_, err := b.client.Projects.Create(t.Context(), b.workspace, models.ProjectRequest{Key: key, Name: nameOf(key), IsPrivate: true})
	require.NoError(t, err)
	t.Cleanup(func() { b.removeProject(t, key) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.projectConfig(keyArgument(key), nameArgument(key+" again")),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)Bitbucket already has the project %s.*terraform import\s+'bitbucket_project.<name>'\s+'%s/%s'`, key, b.workspace, key)),
			},
		},
	})
}

func TestProject_RefusesAKeyBitbucketRefuses(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	cases := []struct {
		name string
		key  string
	}{
		{
			name: "a digit first",
			key:  "1WEB",
		},
		{
			name: "a dash",
			key:  "WEB-SITE",
		},
		{
			name: "an underscore first",
			key:  "_WEB",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.projectConfig(keyArgument(testCase.key), nameArgument(testCase.key)),
						PlanOnly:    true,
						ExpectError: wrappedMessage(projectKeyRuleMessage),
					},
				},
			})
		})
	}
}

func TestProject_SendsItsAvatarAndNeverComparesIt(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	key := testKey(t)
	config := b.projectConfig(keyArgument(key), nameArgument(key), fmt.Sprintf("avatar = %q", onePixel))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(projectAddress, "avatar", onePixel),
					b.sentAvatar(http.MethodPost, onePixel),
				),
			},
			{
				// Bitbucket answers an address of its own, which the plan does not compare.
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: b.projectConfig(keyArgument(key), nameArgument(key), fmt.Sprintf("avatar = %q", anotherPixel)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(projectAddress, "avatar", anotherPixel),
					b.sentAvatar(http.MethodPut, anotherPixel),
				),
			},
		},
	})
}

// projectConfig returns the provider block and a project named test in the backend's workspace, with
// its arguments added one a line.
func (b *backend) projectConfig(arguments ...string) string {
	lines := append([]string{fmt.Sprintf("workspace = %q", b.workspace)}, arguments...)

	return b.providerBlock() + fmt.Sprintf("resource \"bitbucket_project\" \"test\" {\n  %s\n}\n", strings.Join(lines, "\n  "))
}

// nameOf is the name a test gives the object of key: names are unique in the workspace, and a run's
// tests share the test workspace.
func nameOf(key string) string {
	return "tfacc " + strings.ToLower(key)
}

// nameArgument is a name argument made by nameOf.
func nameArgument(key string) string {
	return fmt.Sprintf("name = %q", nameOf(key))
}

// keptIn keeps an attribute of the resource at address in value, for a later step to compare.
func keptIn(address, attribute string, value *string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		resource, found := state.RootModule().Resources[address]
		if !found {
			return fmt.Errorf("the state holds no %s", address)
		}

		*value = resource.Primary.Attributes[attribute]
		return nil
	}
}

// projectHolds checks that Bitbucket holds the project with key, with the name, description and
// privacy given, waiting while it shows an older version.
func (b *backend) projectHolds(t *testing.T, key, name, description string, private bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		return untilNoError(ctx, func(ctx context.Context) error {
			project, err := b.client.Projects.Get(ctx, b.workspace, key)
			switch {
			case err != nil:
				return err
			case project.Name != name || project.Description != description || project.IsPrivate != private:
				return fmt.Errorf("Bitbucket holds the project %s as %q, %q, private %t", key, project.Name, project.Description, project.IsPrivate)
			}

			return nil
		})
	}
}

// projectGone checks that Bitbucket holds no project with key, waiting while it still shows one.
func (b *backend) projectGone(t *testing.T, key string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		return untilNoError(ctx, func(ctx context.Context) error {
			_, err := b.client.Projects.Get(ctx, b.workspace, key)
			if errors.Is(err, client.ErrNotFound) {
				return nil
			}

			return fmt.Errorf("Bitbucket still holds the project %s: %v", key, err)
		})
	}
}

// changeProjectOutside changes the project with key outside Terraform.
func (b *backend) changeProjectOutside(t *testing.T, key string, update models.ProjectUpdate) {
	t.Helper()

	_, err := b.client.Projects.Update(t.Context(), b.workspace, key, update)
	require.NoError(t, err)
}

// createProjectOutside makes a project with key outside Terraform, which the test's cleanup deletes.
func (b *backend) createProjectOutside(t *testing.T, key string) *models.Project {
	t.Helper()

	project, err := b.client.Projects.Create(t.Context(), b.workspace, models.ProjectRequest{
		Key:       key,
		Name:      "tfacc other " + strings.ToLower(key),
		IsPrivate: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { b.removeProject(t, key) })

	return project
}

// projectIs checks that key names the project whose UUID uuid points at, waiting while it does not.
func (b *backend) projectIs(t *testing.T, key string, uuid *string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		return untilNoError(ctx, func(ctx context.Context) error {
			project, err := b.client.Projects.Get(ctx, b.workspace, key)
			switch {
			case err != nil:
				return err
			case !strings.EqualFold(project.UUID, *uuid):
				return fmt.Errorf("the key %s names the project %s, not %s", key, project.UUID, *uuid)
			}

			return nil
		})
	}
}

// removeProject deletes the project with key, which a test made outside Terraform; a 404 counts as deleted.
func (b *backend) removeProject(t *testing.T, key string) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	if err := b.client.Projects.Delete(ctx, b.workspace, key); err != nil && !errors.Is(err, client.ErrNotFound) {
		t.Errorf("removing the project %s: %v", key, err)
	}
}

// sentAvatar checks the avatar the last write of method sent, as the fake recorded it; against the
// test workspace, which records nothing, it checks nothing.
func (b *backend) sentAvatar(method, avatar string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if b.againstTestWorkspace() {
			return nil
		}

		requests := b.fake.Requests()
		for i := len(requests) - 1; i >= 0; i-- {
			if requests[i].Method != method || requests[i].Body == nil {
				continue
			}

			var body struct {
				Links *models.AvatarLinks `json:"links"`
			}
			if err := json.Unmarshal(requests[i].Body, &body); err != nil {
				return err
			}
			if body.Links == nil || body.Links.Avatar.Href != avatar {
				return fmt.Errorf("the last %s sent another avatar", method)
			}

			return nil
		}

		return fmt.Errorf("no %s reached the fake", method)
	}
}
