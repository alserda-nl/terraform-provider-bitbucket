package testacc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestGroups_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			slug := fmt.Sprintf("tfacc-moved-group-%s", strings.ReplaceAll(release.version, ".", "-"))
			b := newGroupBackend(t, slug)
			member := b.loginAccount(t)
			state := b.drfaust92GroupsState(t, release.version, slug, member)

			var last *terraformRun
			for _, route := range routes() {
				last = newTerraformRun(t)
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), groupsOurs(b.workspace, slug, member))
			}

			last.terraform("destroy", "-auto-approve", "-input=false")
			untilShown(t, b.groupsGone(slug))
		})
	}
}

// groupsOurs are the moved group and its member in our arguments.
func groupsOurs(workspace, slug, member string) []migrated {
	return []migrated{
		{
			resourceType: "bitbucket_group",
			name:         "group",
			arguments: []string{
				fmt.Sprintf("workspace = %q", workspace),
				fmt.Sprintf("name      = %q", slug),
			},
		},
		{
			resourceType: "bitbucket_group_membership",
			name:         "member",
			arguments: []string{
				fmt.Sprintf("workspace  = %q", workspace),
				fmt.Sprintf("group_slug = %q", slug),
				fmt.Sprintf("uuid       = %q", member),
			},
		},
	}
}

// drfaust92GroupsState returns DrFaust92's state of a group named slug with member in it: in the group
// workspace, the state release writes there, checked to hold what drfaust92GroupsStateOf writes; in the
// fake, drfaust92GroupsStateOf's, with the group and member seeded.
func (b *backend) drfaust92GroupsState(t *testing.T, release, slug, member string) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		b.fake.SeedGroup(fakebitbucket.NewGroup(
			fakebitbucket.Group.WithWorkspace(b.seeded),
			fakebitbucket.Group.WithName(slug),
			fakebitbucket.Group.WithSlug(slug),
		))
		_, err := b.client.Groups.AddMember(t.Context(), b.workspace, slug, member)
		require.NoError(t, err)

		return drfaust92GroupsStateOf(t, b.workspace, slug, member)
	}

	t.Cleanup(func() { b.removeGroup(t, slug) })

	run := newTerraformRun(t)
	run.installDrFaust92(release)
	run.write("main.tf", drfaust92GroupsConfiguration(release, b.workspace, slug, member))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	data, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	state := string(data)

	written := drfaust92GroupsStateOf(t, b.workspace, slug, member)
	for _, resourceType := range []string{"bitbucket_group", "bitbucket_group_membership"} {
		differing := differingAttributes(stateAttributes(t, written, resourceType), stateAttributes(t, state, resourceType))
		require.Empty(t, differing, "DrFaust92 %s writes these attributes of %s otherwise than the fake's state", release, resourceType)
	}

	return state
}

// drfaust92GroupsConfiguration is DrFaust92's configuration of a group named slug with member in it.
func drfaust92GroupsConfiguration(release, workspace, slug, member string) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: release,
	}

	return terraformBlock(drfaust92) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_group" "group" {
  workspace = %[1]q
  name      = %[2]q
}

resource "bitbucket_group_membership" "member" {
  workspace  = %[1]q
  group_slug = bitbucket_group.group.slug
  uuid       = %[3]q
}
`, workspace, slug, member)
}

// drfaust92GroupsStateOf returns the state DrFaust92's releases write for a group named slug with member
// in it, as their reads set it: a group's permission as "", as Bitbucket answers null, and a
// membership's slug, which they never set, as null.
func drfaust92GroupsStateOf(t *testing.T, workspace, slug, member string) string {
	t.Helper()

	entry := func(resourceType, name string, attributes map[string]any) map[string]any {
		return map[string]any{
			"mode":     "managed",
			"type":     resourceType,
			"name":     name,
			"provider": fmt.Sprintf("provider[%q]", drfaust92Address),
			"instances": []any{map[string]any{
				"schema_version":          0,
				"attributes":              attributes,
				"sensitive_attributes":    []any{},
				"identity_schema_version": 0,
			}},
		}
	}

	state, err := json.Marshal(map[string]any{
		"version":           4,
		"terraform_version": "1.16.1",
		"serial":            3,
		"lineage":           "00000000-0000-4000-8000-000000000001",
		"outputs":           map[string]any{},
		"resources": []any{
			entry("bitbucket_group", "group", map[string]any{
				"auto_add":                  false,
				"email_forwarding_disabled": false,
				"id":                        fmt.Sprintf("%s/%s", workspace, slug),
				"name":                      slug,
				"permission":                "",
				"slug":                      slug,
				"workspace":                 workspace,
			}),
			entry("bitbucket_group_membership", "member", map[string]any{
				"group_slug": slug,
				"id":         fmt.Sprintf("%s/%s/%s", workspace, slug, member),
				"slug":       nil,
				"uuid":       member,
				"workspace":  workspace,
			}),
		},
		"check_results": nil,
	})
	require.NoError(t, err)

	return string(state)
}

// differingAttributes names the attributes one of two state entries has and the other lacks or holds
// otherwise; only their names, as their values can hold an account.
func differingAttributes(expected, actual map[string]any) []string {
	all := maps.Clone(expected)
	maps.Copy(all, actual)

	return slices.DeleteFunc(slices.Sorted(maps.Keys(all)), func(attribute string) bool {
		expectedValue, expectedHas := expected[attribute]
		actualValue, actualHas := actual[attribute]

		return expectedHas == actualHas && reflect.DeepEqual(expectedValue, actualValue)
	})
}

// removeGroup deletes what a migration test left in the group workspace: its group, with its members.
func (b *backend) removeGroup(t *testing.T, slug string) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	if err := b.client.Groups.Delete(ctx, b.workspace, slug); err != nil && !errors.Is(err, client.ErrNotFound) {
		t.Errorf("removing the group %s: %v", slug, err)
	}
}
