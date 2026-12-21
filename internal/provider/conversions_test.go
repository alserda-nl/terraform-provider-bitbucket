package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The UUIDs of the conversions' entries.
const (
	projectUUID     = "{6d1e4b2a-8c3f-4e5d-9a7b-1c2d3e4f5a6b}"
	repositoryUUID  = "{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"
	environmentUUID = "{4f9c2a71-3d8e-4b6a-9c0d-2e7f1a5b8c3d}"
	webhookUUID     = "{8a3c5e7f-2b4d-4f6a-8c1e-3d5f7a9b1c2e}"
	runnerUUID      = "{2c7e9a14-5b3d-5f8e-a6c1-9d0b3e5f7a2c}"
	memberUUID      = "{2c4e6a8b-1d3f-4b5a-9c7e-0f1a2b3c4d5e}"
)

func TestProjectConversion_ConvertsDrFaust92sProject(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected projectModel
	}{
		{
			name: "with the avatar address Bitbucket answers",
			entry: `{"description": "The website.", "has_publicly_visible_repos": true, "id": "acme/WEB", "is_private": false,
				"key": "WEB", "link": [{"avatar": [{"href": "https://bitbucket.org/account/user/acme/projects/WEB/avatar/32?ts=1"}]}],
				"name": "Website", "owner": "acme", "uuid": "` + projectUUID + `"}`,
			expected: projectModel{
				Workspace:               types.StringValue("acme"),
				Key:                     types.StringValue("WEB"),
				Name:                    types.StringValue("Website"),
				Description:             types.StringValue("The website."),
				IsPrivate:               types.BoolValue(false),
				Avatar:                  types.StringNull(),
				UUID:                    types.StringValue(projectUUID),
				HasPubliclyVisibleRepos: types.BoolValue(true),
				resourceSettings:        noSettings(t.Context()),
			},
		},
		{
			name: "without a description or a link",
			entry: `{"description": null, "has_publicly_visible_repos": false, "id": "acme/WEB", "is_private": true,
				"key": "WEB", "link": [], "name": "Website", "owner": "acme", "uuid": "` + projectUUID + `"}`,
			expected: projectModel{
				Workspace:               types.StringValue("acme"),
				Key:                     types.StringValue("WEB"),
				Name:                    types.StringValue("Website"),
				Description:             types.StringValue(""),
				IsPrivate:               types.BoolValue(true),
				Avatar:                  types.StringNull(),
				UUID:                    types.StringValue(projectUUID),
				HasPubliclyVisibleRepos: types.BoolValue(false),
				resourceSettings:        noSettings(t.Context()),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := projectConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestRepositoryConversion_ConvertsDrFaust92sRepository(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected repositoryModel
	}{
		{
			name:     "with the arguments DrFaust92 defaults",
			entry:    repositoryEntry(`"fork_policy": "allow_forks", "has_issues": false, "has_wiki": false, "language": ""`),
			expected: convertedRepository(t, "", types.BoolNull(), types.BoolNull()),
		},
		{
			name:     "with a language and the dropped arguments set",
			entry:    repositoryEntry(`"fork_policy": "allow_forks", "has_issues": true, "has_wiki": true, "language": "go"`),
			expected: convertedRepository(t, "go", types.BoolValue(true), types.BoolValue(true)),
		},
		{
			name:     "without a fork policy",
			entry:    repositoryEntry(`"fork_policy": "", "has_issues": false, "has_wiki": false, "language": ""`),
			expected: convertedRepository(t, "", types.BoolNull(), types.BoolNull()),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := repositoryConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestDeploymentEnvironmentConversion_ConvertsDrFaust92sDeployment(t *testing.T) {
	cases := []struct {
		name              string
		restrictions      string
		expectedAdminOnly bool
	}{
		{
			name:              "only admins may deploy",
			restrictions:      `[{"admin_only": true}]`,
			expectedAdminOnly: true,
		},
		{
			name:              "without restrictions",
			restrictions:      `[]`,
			expectedAdminOnly: false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			entry := `{"id": "acme/website:` + environmentUUID + `", "name": "My Review App", "repository": "acme/website",
				"restrictions": ` + testCase.restrictions + `, "stage": "Test", "uuid": "` + environmentUUID + `"}`

			actual, diags := deploymentEnvironmentConversion().convert(t.Context(), drfaust92StateOf(t, entry))

			require.Empty(t, diags)
			assert.Equal(t, deploymentEnvironmentModel{
				Workspace:        types.StringValue("acme"),
				Repository:       types.StringValue("website"),
				Name:             types.StringValue("My Review App"),
				EnvironmentType:  types.StringValue("Test"),
				Restrictions:     restrictionsOf(testCase.expectedAdminOnly),
				Slug:             types.StringValue("my-review-app"),
				Hidden:           types.BoolValue(false),
				UUID:             types.StringValue(environmentUUID),
				resourceSettings: noSettings(t.Context()),
			}, actual)
		})
	}
}

func TestCommitFileConversion_ConvertsDrFaust92sCommitFile(t *testing.T) {
	cases := []struct {
		name         string
		filename     string
		expectedPath string
	}{
		{
			name:         "a path as Bitbucket stores it",
			filename:     "docs/README.md",
			expectedPath: "docs/README.md",
		},
		{
			name:         "a path with a leading slash, which Bitbucket drops",
			filename:     "/docs/README.md",
			expectedPath: "docs/README.md",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			entry := fmt.Sprintf(`{"branch": "main", "commit_author": "Terraform <terraform@example.com>",
				"commit_message": "Add the README", "commit_sha": "7c1d4a9e3b5f2c8d6a0e4b7f1c3d5e9a2b4c6d8e", "content": "",
				"filename": %q, "id": "acme/website/main%s", "repo_slug": "website", "workspace": "Acme"}`,
				testCase.filename, testCase.filename)

			actual, diags := commitFileConversion().convert(t.Context(), drfaust92StateOf(t, entry))

			require.Empty(t, diags)
			assert.Equal(t, commitFileModel{
				Workspace:        types.StringValue("acme"),
				Repository:       types.StringValue("website"),
				Branch:           types.StringValue("main"),
				Path:             types.StringValue(testCase.expectedPath),
				Content:          types.StringValue(""),
				CommitMessage:    types.StringValue("Add the README"),
				CommitAuthor:     types.StringValue("Terraform <terraform@example.com>"),
				CommitSHA:        types.StringValue("7c1d4a9e3b5f2c8d6a0e4b7f1c3d5e9a2b4c6d8e"),
				resourceSettings: noSettings(t.Context()),
			}, actual)
		})
	}
}

func TestRepositoryBranchingModelConversion_ConvertsDrFaust92sBranchingModel(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected repositoryBranchingModelModel
	}{
		{
			name: "gitflow, with every block",
			entry: `{"branch_type": [{"enabled": true, "kind": "feature", "prefix": "feat/"}, {"enabled": false, "kind": "release", "prefix": ""}],
				"default_branch_deletion": false, "id": "acme/website", "owner": "Acme", "repository": "website",
				"development": [{"branch_does_not_exist": false, "is_valid": true, "name": "develop", "use_mainbranch": false}],
				"production": [{"branch_does_not_exist": true, "enabled": true, "is_valid": true, "name": "", "use_mainbranch": true}]}`,
			expected: repositoryBranchingModelModel{
				Workspace:            types.StringValue("acme"),
				Repository:           types.StringValue("website"),
				branchingModelFields: gitflowFields(t, types.BoolValue(false)),
			},
		},
		{
			name: "without production or branch types",
			entry: `{"branch_type": [], "id": "acme/website", "owner": "acme", "repository": "website", "production": [],
				"development": [{"branch_does_not_exist": false, "is_valid": true, "name": "", "use_mainbranch": true}]}`,
			expected: repositoryBranchingModelModel{
				Workspace:            types.StringValue("acme"),
				Repository:           types.StringValue("website"),
				branchingModelFields: mainBranchFields(t),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := repositoryBranchingModelConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestProjectBranchingModelConversion_ConvertsDrFaust92sProjectBranchingModel(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected projectBranchingModelModel
	}{
		{
			name: "gitflow, with every block",
			entry: `{"branch_type": [{"enabled": true, "kind": "feature", "prefix": "feat/"}, {"enabled": false, "kind": "release", "prefix": ""}],
				"id": "acme/WEB", "project": "WEB", "workspace": "Acme",
				"development": [{"branch_does_not_exist": false, "is_valid": false, "name": "develop", "use_mainbranch": false}],
				"production": [{"branch_does_not_exist": true, "enabled": true, "is_valid": false, "name": "", "use_mainbranch": true}]}`,
			expected: projectBranchingModelModel{
				Workspace:            types.StringValue("acme"),
				ProjectKey:           types.StringValue("WEB"),
				branchingModelFields: gitflowFields(t, types.BoolNull()),
			},
		},
		{
			name: "without production or branch types",
			entry: `{"branch_type": [], "id": "acme/WEB", "project": "WEB", "workspace": "acme", "production": [],
				"development": [{"branch_does_not_exist": false, "is_valid": false, "name": "", "use_mainbranch": true}]}`,
			expected: projectBranchingModelModel{
				Workspace:            types.StringValue("acme"),
				ProjectKey:           types.StringValue("WEB"),
				branchingModelFields: mainBranchFields(t),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := projectBranchingModelConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

// gitflowFields are a converted model with development on develop, production on the main branch,
// feature branches on feat/, release branches off, and deletion as given.
func gitflowFields(t *testing.T, deletion types.Bool) branchingModelFields {
	t.Helper()

	return branchingModelFields{
		Development: types.ObjectValueMust(developmentTypes, map[string]attr.Value{
			"name":                  types.StringValue("develop"),
			"use_mainbranch":        types.BoolValue(false),
			"branch_does_not_exist": types.BoolNull(),
		}),
		Production: types.ObjectValueMust(productionTypes, map[string]attr.Value{
			"enabled":               types.BoolValue(true),
			"name":                  types.StringNull(),
			"use_mainbranch":        types.BoolValue(true),
			"branch_does_not_exist": types.BoolValue(true),
		}),
		BranchType: types.SetValueMust(types.ObjectType{AttrTypes: branchTypeTypes}, []attr.Value{
			types.ObjectValueMust(branchTypeTypes, map[string]attr.Value{
				"kind":    types.StringValue("feature"),
				"enabled": types.BoolValue(true),
				"prefix":  types.StringValue("feat/"),
			}),
			types.ObjectValueMust(branchTypeTypes, map[string]attr.Value{
				"kind":    types.StringValue("release"),
				"enabled": types.BoolValue(false),
				"prefix":  types.StringNull(),
			}),
		}),
		DefaultBranchDeletion: deletion,
		resourceSettings:      noSettings(t.Context()),
	}
}

// mainBranchFields are a converted model with development on the main branch and nothing else.
func mainBranchFields(t *testing.T) branchingModelFields {
	t.Helper()

	return branchingModelFields{
		Development: types.ObjectValueMust(developmentTypes, map[string]attr.Value{
			"name":                  types.StringNull(),
			"use_mainbranch":        types.BoolValue(true),
			"branch_does_not_exist": types.BoolNull(),
		}),
		Production:            types.ObjectNull(productionTypes),
		BranchType:            types.SetNull(types.ObjectType{AttrTypes: branchTypeTypes}),
		DefaultBranchDeletion: types.BoolNull(),
		resourceSettings:      noSettings(t.Context()),
	}
}

func TestBranchRestrictionConversion_ConvertsDrFaust92sBranchRestriction(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected branchRestrictionModel
	}{
		{
			name: "by pattern, with a value",
			entry: `{"branch_match_kind": "glob", "branch_type": "", "groups": [], "id": "42001001", "kind": "require_approvals_to_merge",
				"owner": "Acme", "pattern": "main", "repository": "website", "users": [], "value": 2}`,
			expected: branchRestrictionModel{
				Workspace:               types.StringValue("acme"),
				Repository:              types.StringValue("website"),
				Kind:                    types.StringValue("require_approvals_to_merge"),
				BranchMatchKind:         types.StringValue("glob"),
				Pattern:                 types.StringValue("main"),
				BranchType:              types.StringNull(),
				Value:                   types.Int64Value(2),
				Users:                   types.SetNull(types.StringType),
				Groups:                  types.SetNull(types.StringType),
				PipelinesSourceBranches: types.SetNull(types.StringType),
				ID:                      types.Int64Value(42001001),
				resourceSettings:        noSettings(t.Context()),
			},
		},
		{
			name: "by branch type, with users, the 0 DrFaust92 writes for a kind without a value left out",
			entry: `{"branch_match_kind": "branching_model", "branch_type": "production", "id": "42001002", "kind": "push",
				"owner": "acme", "pattern": "", "repository": "website", "users": ["{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}"], "value": 0}`,
			expected: branchRestrictionModel{
				Workspace:               types.StringValue("acme"),
				Repository:              types.StringValue("website"),
				Kind:                    types.StringValue("push"),
				BranchMatchKind:         types.StringValue("branching_model"),
				Pattern:                 types.StringNull(),
				BranchType:              types.StringValue("production"),
				Value:                   types.Int64Null(),
				Users:                   types.SetValueMust(types.StringType, []attr.Value{types.StringValue("{0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f}")}),
				Groups:                  types.SetNull(types.StringType),
				PipelinesSourceBranches: types.SetNull(types.StringType),
				ID:                      types.Int64Value(42001002),
				resourceSettings:        noSettings(t.Context()),
			},
		},
		{
			name: "with groups, whose owner Bitbucket ignores and the move leaves out",
			entry: `{"branch_match_kind": "glob", "branch_type": "", "groups": [{"owner": "acme", "slug": "developers"}, {"owner": "", "slug": "0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f"}],
				"id": "42001004", "kind": "restrict_merges", "owner": "acme", "pattern": "main", "repository": "website", "users": [], "value": 0}`,
			expected: branchRestrictionModel{
				Workspace:       types.StringValue("acme"),
				Repository:      types.StringValue("website"),
				Kind:            types.StringValue("restrict_merges"),
				BranchMatchKind: types.StringValue("glob"),
				Pattern:         types.StringValue("main"),
				BranchType:      types.StringNull(),
				Value:           types.Int64Null(),
				Users:           types.SetNull(types.StringType),
				Groups: types.SetValueMust(types.StringType, []attr.Value{
					types.StringValue("developers"),
					types.StringValue("0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f"),
				}),
				PipelinesSourceBranches: types.SetNull(types.StringType),
				ID:                      types.Int64Value(42001004),
				resourceSettings:        noSettings(t.Context()),
			},
		},
		{
			name: "a commits-behind value of 0, which the kind takes",
			entry: `{"branch_match_kind": "glob", "branch_type": "", "id": "42001003", "kind": "require_commits_behind",
				"owner": "acme", "pattern": "main", "repository": "website", "users": [], "value": 0}`,
			expected: branchRestrictionModel{
				Workspace:               types.StringValue("acme"),
				Repository:              types.StringValue("website"),
				Kind:                    types.StringValue("require_commits_behind"),
				BranchMatchKind:         types.StringValue("glob"),
				Pattern:                 types.StringValue("main"),
				BranchType:              types.StringNull(),
				Value:                   types.Int64Value(0),
				Users:                   types.SetNull(types.StringType),
				Groups:                  types.SetNull(types.StringType),
				PipelinesSourceBranches: types.SetNull(types.StringType),
				ID:                      types.Int64Value(42001003),
				resourceSettings:        noSettings(t.Context()),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := branchRestrictionConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestPipelineScheduleConversion_ConvertsDrFaust92sPipelineSchedule(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected pipelineScheduleModel
	}{
		{
			name: "its target and selector blocks",
			entry: `{"cron_pattern": "0 0 * * * ? *", "enabled": true, "id": "Acme/website/{7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f}",
				"repository": "website", "target": [{"ref_name": "main", "ref_type": "branch", "selector": [{"pattern": "nightly", "type": "custom"}]}],
				"uuid": "{7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f}", "workspace": "Acme"}`,
			expected: pipelineScheduleModel{
				Workspace:   types.StringValue("acme"),
				Repository:  types.StringValue("website"),
				Enabled:     types.BoolValue(true),
				CronPattern: types.StringValue("0 0 * * * ? *"),
				Target: types.ObjectValueMust(targetTypes, map[string]attr.Value{
					"ref_name": types.StringValue("main"),
					"ref_type": types.StringValue("branch"),
					"selector": types.ObjectValueMust(selectorTypes, map[string]attr.Value{
						"type":    types.StringValue("custom"),
						"pattern": types.StringValue("nightly"),
					}),
				}),
				UUID:             types.StringValue("{7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f}"),
				resourceSettings: noSettings(t.Context()),
			},
		},
		{
			name: "a target without its selector, which the read fills in",
			entry: `{"cron_pattern": "0 0 * * * ? *", "enabled": false, "repository": "website",
				"target": [{"ref_name": "main", "ref_type": "branch", "selector": []}], "uuid": "{7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f}", "workspace": "acme"}`,
			expected: pipelineScheduleModel{
				Workspace:   types.StringValue("acme"),
				Repository:  types.StringValue("website"),
				Enabled:     types.BoolValue(false),
				CronPattern: types.StringValue("0 0 * * * ? *"),
				Target: types.ObjectValueMust(targetTypes, map[string]attr.Value{
					"ref_name": types.StringValue("main"),
					"ref_type": types.StringValue("branch"),
					"selector": types.ObjectNull(selectorTypes),
				}),
				UUID:             types.StringValue("{7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f}"),
				resourceSettings: noSettings(t.Context()),
			},
		},
		{
			name:  "no target, which the read fills in",
			entry: `{"cron_pattern": "0 0 * * * ? *", "enabled": true, "repository": "website", "uuid": "{7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f}", "workspace": "acme"}`,
			expected: pipelineScheduleModel{
				Workspace:        types.StringValue("acme"),
				Repository:       types.StringValue("website"),
				Enabled:          types.BoolValue(true),
				CronPattern:      types.StringValue("0 0 * * * ? *"),
				Target:           types.ObjectNull(targetTypes),
				UUID:             types.StringValue("{7c1d2e3f-4a5b-4c6d-8e9f-0a1b2c3d4e5f}"),
				resourceSettings: noSettings(t.Context()),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := pipelineScheduleConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestDeployKeyConversion_ConvertsDrFaust92sDeployKey(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected deployKeyModel
	}{
		{
			name: "a key with its comment and a label",
			entry: `{"comment": "deploy@example.com", "id": "acme/website/12345678", "key": "ssh-ed25519 AAAAC3Nza deploy@example.com",
				"key_id": "12345678", "label": "deploy", "repository": "website", "workspace": "Acme"}`,
			expected: deployKeyModel{
				Workspace:        types.StringValue("acme"),
				Repository:       types.StringValue("website"),
				Key:              types.StringValue("ssh-ed25519 AAAAC3Nza deploy@example.com"),
				Label:            types.StringValue("deploy"),
				Comment:          types.StringValue("deploy@example.com"),
				KeyID:            types.Int64Value(12345678),
				resourceSettings: noSettings(t.Context()),
			},
		},
		{
			name: "a key without a comment or a label, which DrFaust92 writes empty",
			entry: `{"comment": "", "id": "acme/website/12345679", "key": "ssh-ed25519 AAAAC3Nza", "key_id": "12345679", "label": "",
				"repository": "website", "workspace": "acme"}`,
			expected: deployKeyModel{
				Workspace:        types.StringValue("acme"),
				Repository:       types.StringValue("website"),
				Key:              types.StringValue("ssh-ed25519 AAAAC3Nza"),
				Label:            types.StringNull(),
				Comment:          types.StringValue(""),
				KeyID:            types.Int64Value(12345679),
				resourceSettings: noSettings(t.Context()),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := deployKeyConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestGroupConversion_ConvertsDrFaust92sGroup(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected groupModel
	}{
		{
			name: "a group with email forwarding turned off, and the permission and auto_add Bitbucket refuses",
			entry: `{"auto_add": true, "email_forwarding_disabled": true, "id": "acme/developers", "name": "Developers",
				"permission": "write", "slug": "developers", "workspace": "Acme"}`,
			expected: groupModel{
				Workspace:               types.StringValue("acme"),
				Name:                    types.StringValue("Developers"),
				EmailForwardingDisabled: types.BoolValue(true),
				Slug:                    types.StringValue("developers"),
				resourceSettings:        noSettings(t.Context()),
			},
		},
		{
			name:  "a group without the setting, which is then false",
			entry: `{"id": "acme/developers", "name": "Developers", "permission": "", "slug": "developers", "workspace": "acme"}`,
			expected: groupModel{
				Workspace:               types.StringValue("acme"),
				Name:                    types.StringValue("Developers"),
				EmailForwardingDisabled: types.BoolValue(false),
				Slug:                    types.StringValue("developers"),
				resourceSettings:        noSettings(t.Context()),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := groupConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestGroupMembershipConversion_ConvertsDrFaust92sMembership(t *testing.T) {
	entry := fmt.Sprintf(`{"group_slug": "developers", "id": "acme/developers/%[1]s", "slug": "", "uuid": %[1]q,
		"workspace": "Acme"}`, memberUUID)

	actual, diags := groupMembershipConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(t, groupMembershipModel{
		Workspace:        types.StringValue("acme"),
		GroupSlug:        types.StringValue("developers"),
		UUID:             types.StringValue(memberUUID),
		Slug:             types.StringValue(""),
		resourceSettings: noSettings(t.Context()),
	}, actual)
}

func TestWebhookConversion_ConvertsDrFaust92sWebhook(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected repositoryWebhookModel
	}{
		{
			name: "a webhook with its secret in state",
			entry: fmt.Sprintf(`{"active": true, "description": "Deploys", "events": ["repo:updated", "repo:push"],
				"history_enabled": false, "id": %[1]q, "owner": "Acme", "repository": "website", "secret": "first",
				"secret_set": true, "skip_cert_verification": true, "url": "https://example.com/hook", "uuid": %[1]q}`, webhookUUID),
			expected: repositoryWebhookModel{
				Workspace:  types.StringValue("acme"),
				Repository: types.StringValue("website"),
				webhookFields: webhookFields{
					URL:                  types.StringValue("https://example.com/hook"),
					Description:          types.StringValue("Deploys"),
					Events:               stringSet(t, "repo:updated", "repo:push"),
					Active:               types.BoolValue(true),
					SkipCertVerification: types.BoolValue(true),
					HistoryEnabled:       types.BoolValue(false),
					Secret:               types.StringValue("first"),
					SecretWO:             types.StringNull(),
					SecretWOVersion:      types.Int64Null(),
					SecretSet:            types.BoolValue(true),
					UUID:                 types.StringValue(webhookUUID),
					resourceSettings:     noSettings(t.Context()),
				},
			},
		},
		{
			name: "a webhook with a write-only secret, whose version DrFaust92 keeps as a string",
			entry: fmt.Sprintf(`{"active": false, "description": "", "events": ["repo:push"], "history_enabled": false,
				"id": %[1]q, "owner": "acme", "repository": "website", "secret": "", "secret_set": true,
				"secret_wo_version": "2", "skip_cert_verification": false, "url": "https://example.com/hook", "uuid": %[1]q}`, webhookUUID),
			expected: repositoryWebhookModel{
				Workspace:  types.StringValue("acme"),
				Repository: types.StringValue("website"),
				webhookFields: webhookFields{
					URL:                  types.StringValue("https://example.com/hook"),
					Description:          types.StringValue(""),
					Events:               stringSet(t, "repo:push"),
					Active:               types.BoolValue(false),
					SkipCertVerification: types.BoolValue(false),
					HistoryEnabled:       types.BoolValue(false),
					Secret:               types.StringNull(),
					SecretWO:             types.StringNull(),
					SecretWOVersion:      types.Int64Value(2),
					SecretSet:            types.BoolValue(true),
					UUID:                 types.StringValue(webhookUUID),
					resourceSettings:     noSettings(t.Context()),
				},
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := webhookConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestWorkspaceWebhookConversion_ConvertsDrFaust92sWorkspaceHook(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected workspaceWebhookModel
	}{
		{
			name: "a hook with its secret in state",
			entry: fmt.Sprintf(`{"active": true, "description": "Repositories", "events": ["repo:created"],
				"history_enabled": false, "id": %[1]q, "secret": "first", "secret_set": true,
				"skip_cert_verification": true, "url": "https://example.com/hook", "uuid": %[1]q, "workspace": "Acme"}`, webhookUUID),
			expected: workspaceWebhookModel{
				Workspace: types.StringValue("acme"),
				webhookFields: webhookFields{
					URL:                  types.StringValue("https://example.com/hook"),
					Description:          types.StringValue("Repositories"),
					Events:               stringSet(t, "repo:created"),
					Active:               types.BoolValue(true),
					SkipCertVerification: types.BoolValue(true),
					HistoryEnabled:       types.BoolValue(false),
					Secret:               types.StringValue("first"),
					SecretWO:             types.StringNull(),
					SecretWOVersion:      types.Int64Null(),
					SecretSet:            types.BoolValue(true),
					UUID:                 types.StringValue(webhookUUID),
					resourceSettings:     noSettings(t.Context()),
				},
			},
		},
		{
			name: "a hook with a write-only secret, whose version DrFaust92 keeps as a string",
			entry: fmt.Sprintf(`{"active": true, "description": "", "events": ["project:updated", "repo:created"],
				"history_enabled": false, "id": %[1]q, "secret": "", "secret_set": true, "secret_wo_version": "3",
				"skip_cert_verification": false, "url": "https://example.com/hook", "uuid": %[1]q, "workspace": "acme"}`, webhookUUID),
			expected: workspaceWebhookModel{
				Workspace: types.StringValue("acme"),
				webhookFields: webhookFields{
					URL:                  types.StringValue("https://example.com/hook"),
					Description:          types.StringValue(""),
					Events:               stringSet(t, "project:updated", "repo:created"),
					Active:               types.BoolValue(true),
					SkipCertVerification: types.BoolValue(false),
					HistoryEnabled:       types.BoolValue(false),
					Secret:               types.StringNull(),
					SecretWO:             types.StringNull(),
					SecretWOVersion:      types.Int64Value(3),
					SecretSet:            types.BoolValue(true),
					UUID:                 types.StringValue(webhookUUID),
					resourceSettings:     noSettings(t.Context()),
				},
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := workspaceWebhookConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestRepositoryDefaultReviewersConversion_ConvertsDrFaust92sDefaultReviewers(t *testing.T) {
	entry := `{"id": "Acme/website/reviewers", "owner": "Acme", "repository": "website",
		"reviewers": ["{11111111-2222-4333-8444-555555555555}"]}`
	expected := repositoryDefaultReviewersModel{
		Workspace:  types.StringValue("acme"),
		Repository: types.StringValue("website"),
		defaultReviewersFields: defaultReviewersFields{
			Reviewers:        stringSet(t, "{11111111-2222-4333-8444-555555555555}"),
			resourceSettings: noSettings(t.Context()),
		},
	}

	actual, diags := repositoryDefaultReviewersConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(t, expected, actual)
}

func TestProjectDefaultReviewersConversion_ConvertsDrFaust92sProjectDefaultReviewers(t *testing.T) {
	entry := `{"id": "acme/WEB", "project": "WEB", "workspace": "Acme",
		"reviewers": ["{11111111-2222-4333-8444-555555555555}", "{66666666-7777-4888-8999-000000000000}"]}`
	expected := projectDefaultReviewersModel{
		Workspace:  types.StringValue("acme"),
		ProjectKey: types.StringValue("WEB"),
		defaultReviewersFields: defaultReviewersFields{
			Reviewers:        stringSet(t, "{11111111-2222-4333-8444-555555555555}", "{66666666-7777-4888-8999-000000000000}"),
			resourceSettings: noSettings(t.Context()),
		},
	}

	actual, diags := projectDefaultReviewersConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(t, expected, actual)
}

func TestRepositoryUserPermissionConversion_ConvertsDrFaust92sRepositoryUserPermission(t *testing.T) {
	entry := `{"id": "Acme:website:{11111111-2222-4333-8444-555555555555}", "permission": "write", "repo_slug": "website",
		"user_id": "{11111111-2222-4333-8444-555555555555}", "workspace": "Acme"}`
	expected := repositoryUserPermissionModel{
		Workspace:   types.StringValue("acme"),
		Repository:  types.StringValue("website"),
		userSubject: userSubject{UserID: types.StringValue("{11111111-2222-4333-8444-555555555555}")},
		permissionFields: permissionFields{
			Permission:       types.StringValue("write"),
			resourceSettings: noSettings(t.Context()),
		},
	}

	actual, diags := repositoryUserPermissionConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(t, expected, actual)
}

func TestRepositoryGroupPermissionConversion_ConvertsDrFaust92sRepositoryGroupPermission(t *testing.T) {
	entry := `{"group_slug": "developers", "id": "Acme:website:developers", "permission": "read", "repo_slug": "website",
		"workspace": "Acme"}`
	expected := repositoryGroupPermissionModel{
		Workspace:    types.StringValue("acme"),
		Repository:   types.StringValue("website"),
		groupSubject: groupSubject{GroupSlug: types.StringValue("developers")},
		permissionFields: permissionFields{
			Permission:       types.StringValue("read"),
			resourceSettings: noSettings(t.Context()),
		},
	}

	actual, diags := repositoryGroupPermissionConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(t, expected, actual)
}

func TestProjectUserPermissionConversion_ConvertsDrFaust92sProjectUserPermission(t *testing.T) {
	entry := `{"id": "Acme:WEB:{11111111-2222-4333-8444-555555555555}", "permission": "create-repo", "project_key": "WEB",
		"user_id": "{11111111-2222-4333-8444-555555555555}", "workspace": "Acme"}`
	expected := projectUserPermissionModel{
		Workspace:   types.StringValue("acme"),
		ProjectKey:  types.StringValue("WEB"),
		userSubject: userSubject{UserID: types.StringValue("{11111111-2222-4333-8444-555555555555}")},
		permissionFields: permissionFields{
			Permission:       types.StringValue("create-repo"),
			resourceSettings: noSettings(t.Context()),
		},
	}

	actual, diags := projectUserPermissionConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(t, expected, actual)
}

func TestProjectGroupPermissionConversion_ConvertsDrFaust92sProjectGroupPermission(t *testing.T) {
	entry := `{"group_slug": "0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f", "id": "Acme:WEB:0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f",
		"permission": "admin", "project_key": "WEB", "workspace": "Acme"}`
	expected := projectGroupPermissionModel{
		Workspace:    types.StringValue("acme"),
		ProjectKey:   types.StringValue("WEB"),
		groupSubject: groupSubject{GroupSlug: types.StringValue("0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f")},
		permissionFields: permissionFields{
			Permission:       types.StringValue("admin"),
			resourceSettings: noSettings(t.Context()),
		},
	}

	actual, diags := projectGroupPermissionConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(t, expected, actual)
}

func TestPipelineSSHKeyPairConversion_ConvertsDrFaust92sPipelineSSHKey(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		expected pipelineSSHKeyPairModel
	}{
		{
			name: "a pair with its private key in state",
			entry: `{"id": "Acme/website", "private_key": "-----BEGIN OPENSSH PRIVATE KEY-----", "public_key": "ssh-ed25519 AAAAC3Nza",
				"repository": "website", "workspace": "Acme"}`,
			expected: pipelineSSHKeyPairModel{
				Workspace:           types.StringValue("acme"),
				Repository:          types.StringValue("website"),
				PrivateKey:          types.StringValue("-----BEGIN OPENSSH PRIVATE KEY-----"),
				PrivateKeyWO:        types.StringNull(),
				PrivateKeyWOVersion: types.Int64Null(),
				PublicKey:           types.StringValue("ssh-ed25519 AAAAC3Nza"),
				resourceSettings:    noSettings(t.Context()),
			},
		},
		{
			name: "a pair with a write-only private key, whose version DrFaust92 keeps as a string",
			entry: `{"id": "acme/website", "private_key": "", "private_key_wo_version": "3", "public_key": "ssh-ed25519 AAAAC3Nza",
				"repository": "website", "workspace": "acme"}`,
			expected: pipelineSSHKeyPairModel{
				Workspace:           types.StringValue("acme"),
				Repository:          types.StringValue("website"),
				PrivateKey:          types.StringNull(),
				PrivateKeyWO:        types.StringNull(),
				PrivateKeyWOVersion: types.Int64Value(3),
				PublicKey:           types.StringValue("ssh-ed25519 AAAAC3Nza"),
				resourceSettings:    noSettings(t.Context()),
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := pipelineSSHKeyPairConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestWorkspacePipelineRunnerConversion_ConvertsDrFaust92sWorkspaceRunner(t *testing.T) {
	cases := []struct {
		name  string
		entry string
	}{
		{
			name:  "an entry without a repository",
			entry: runnerEntry(`"id": "Acme/` + runnerUUID + `", "workspace": "Acme"`),
		},
		{
			name:  "an entry with an empty repository",
			entry: runnerEntry(`"id": "acme/` + runnerUUID + `", "workspace": "acme", "repository": ""`),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := workspacePipelineRunnerConversion().convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.Empty(t, diags)
			assert.Equal(t, workspacePipelineRunnerModel{Workspace: types.StringValue("acme"), runnerFields: convertedRunner(t)}, actual)
		})
	}
}

func TestRepositoryPipelineRunnerConversion_ConvertsDrFaust92sRepositoryRunner(t *testing.T) {
	entry := runnerEntry(`"id": "Acme/website/` + runnerUUID + `", "workspace": "Acme", "repository": "website"`)

	actual, diags := repositoryPipelineRunnerConversion().convert(t.Context(), drfaust92StateOf(t, entry))

	require.Empty(t, diags)
	assert.Equal(
		t,
		repositoryPipelineRunnerModel{
			Workspace:    types.StringValue("acme"),
			Repository:   types.StringValue("website"),
			runnerFields: convertedRunner(t),
		},
		actual,
	)
}

func TestRunnerConversions_RefuseTheOtherKindsRunner(t *testing.T) {
	cases := []struct {
		name            string
		convert         func(context.Context, drfaust92State) diag.Diagnostics
		entry           string
		expectedSummary string
		expectedDetail  string
	}{
		{
			name: "a repository's runner moved into bitbucket_workspace_pipeline_runner",
			convert: func(ctx context.Context, old drfaust92State) diag.Diagnostics {
				_, diags := workspacePipelineRunnerConversion().convert(ctx, old)
				return diags
			},
			entry:           runnerEntry(`"id": "acme/website/` + runnerUUID + `", "workspace": "acme", "repository": "website"`),
			expectedSummary: "Cannot move a repository's runner into bitbucket_workspace_pipeline_runner",
			expectedDetail: fmt.Sprintf(
				"DrFaust92's entry acme/website/%s is a repository's runner, which moves into bitbucket_repository_pipeline_runner.",
				runnerUUID,
			),
		},
		{
			name: "a workspace's runner moved into bitbucket_repository_pipeline_runner",
			convert: func(ctx context.Context, old drfaust92State) diag.Diagnostics {
				_, diags := repositoryPipelineRunnerConversion().convert(ctx, old)
				return diags
			},
			entry:           runnerEntry(`"id": "acme/` + runnerUUID + `", "workspace": "acme", "repository": ""`),
			expectedSummary: "Cannot move a workspace's runner into bitbucket_repository_pipeline_runner",
			expectedDetail:  fmt.Sprintf("DrFaust92's entry acme/%s is a workspace's runner, which moves into bitbucket_workspace_pipeline_runner.", runnerUUID),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			diags := testCase.convert(t.Context(), drfaust92StateOf(t, testCase.entry))

			require.True(t, diags.HasError())
			assert.Equal(t, testCase.expectedSummary, diags[0].Summary())
			assert.Equal(t, testCase.expectedDetail, diags[0].Detail())
		})
	}
}

func TestRunnerMoveState_WritesTheEntryInTheRunnersSchema(t *testing.T) {
	cases := []struct {
		name    string
		runners resource.Resource
		entry   string
	}{
		{
			name:    "a workspace's runner",
			runners: newWorkspacePipelineRunnerResource(),
			entry:   runnerEntry(`"id": "acme/` + runnerUUID + `", "workspace": "acme", "repository": ""`),
		},
		{
			name:    "a repository's runner",
			runners: newRepositoryPipelineRunnerResource(),
			entry:   runnerEntry(`"id": "acme/website/` + runnerUUID + `", "workspace": "acme", "repository": "website"`),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			runnerSchema := schemaOf(t, testCase.runners)
			movers := testCase.runners.(resource.ResourceWithMoveState).MoveState(t.Context())
			require.Len(t, movers, 1)
			req := resource.MoveStateRequest{
				SourceProviderAddress: "registry.terraform.io/DrFaust92/bitbucket",
				SourceTypeName:        drfaust92RunnerType,
				SourceRawState:        &tfprotov6.RawState{JSON: []byte(testCase.entry)},
			}
			noRunner := tftypes.NewValue(runnerSchema.Type().TerraformType(t.Context()), nil)
			resp := resource.MoveStateResponse{TargetState: tfsdk.State{Schema: runnerSchema, Raw: noRunner}}

			movers[0].StateMover(t.Context(), req, &resp)

			require.Empty(t, resp.Diagnostics)
			var uuid types.String
			require.Empty(t, resp.TargetState.GetAttribute(t.Context(), path.Root("uuid"), &uuid))
			assert.Equal(t, runnerUUID, uuid.ValueString())
		})
	}
}

func TestVariableConversion_CarriesAWriteOnlyValuesVersionOver(t *testing.T) {
	cases := []struct {
		name            string
		entry           string
		expectedValue   types.String
		expectedVersion types.Int64
	}{
		{
			name:            "a value in state",
			entry:           `{"key": "TOKEN", "value": "plain", "secured": false}`,
			expectedValue:   types.StringValue("plain"),
			expectedVersion: types.Int64Null(),
		},
		{
			name:            "a write-only value, whose version DrFaust92 keeps as a string",
			entry:           `{"key": "TOKEN", "value": "", "value_wo_version": "2", "secured": false}`,
			expectedValue:   types.StringNull(),
			expectedVersion: types.Int64Value(2),
		},
		{
			name:            "a write-only value whose version is not a whole number",
			entry:           `{"key": "TOKEN", "value": "", "value_wo_version": "v2", "secured": true}`,
			expectedValue:   types.StringNull(),
			expectedVersion: types.Int64Null(),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := drfaust92Variable(t.Context(), drfaust92StateOf(t, testCase.entry))

			assert.Equal(t, testCase.expectedValue, actual.Value)
			assert.Equal(t, testCase.expectedVersion, actual.ValueWOVersion)
		})
	}
}

// drfaust92StateOf reads an entry of DrFaust92's state as Terraform stores it.
func drfaust92StateOf(t *testing.T, entry string) drfaust92State {
	t.Helper()

	state, err := readDrFaust92State(&tfprotov6.RawState{JSON: []byte(entry)})
	require.NoError(t, err)

	return state
}

// runnerEntry is DrFaust92's entry of a runner, with the attributes that place it added; the OAuth
// client's secret, status and token endpoint do not move.
func runnerEntry(placing string) string {
	return `{"cordoned": false, "labels": ["self.hosted", "linux"], "name": "build-1", "oauth_audience": "api.atlassian.com",
		"oauth_client_id": "client-id", "oauth_client_secret": "", "oauth_token_endpoint": "https://auth.atlassian.com/oauth/token",
		"status": "UNREGISTERED", "uuid": "` + runnerUUID + `", ` + placing + `}`
}

// convertedRunner is runnerEntry's runner converted.
func convertedRunner(t *testing.T) runnerFields {
	t.Helper()

	return runnerFields{
		Name:             types.StringValue("build-1"),
		Labels:           stringSet(t, "self.hosted", "linux"),
		UUID:             types.StringValue(runnerUUID),
		OAuthClientID:    types.StringValue("client-id"),
		resourceSettings: noRunnerSettings(t.Context()),
	}
}

// repositoryEntry is DrFaust92's entry of a repository, with the arguments that vary added.
func repositoryEntry(varying string) string {
	return `{"clone_https": "https://bitbucket.org/acme/website.git", "clone_ssh": "git@bitbucket.org:acme/website.git",
		"description": "", "id": "acme/website", "inherit_branching_model": true, "inherit_default_merge_strategy": false,
		"is_private": true, "link": [{"avatar": [{"href": "https://bytebucket.org/ravatar/%7B0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f%7D?ts=default"}]}],
		"name": "Website", "owner": "acme", "pipelines_enabled": true, "project_key": "WEB",
		"scm": "git", "slug": "website", "uuid": "` + repositoryUUID + `", "website": "", ` + varying + `}`
}

// convertedRepository is repositoryEntry's repository converted, with the values that vary.
func convertedRepository(t *testing.T, language string, hasIssues, hasWiki types.Bool) repositoryModel {
	return repositoryModel{
		Workspace:                   types.StringValue("acme"),
		Name:                        types.StringValue("Website"),
		Slug:                        types.StringValue("website"),
		ProjectKey:                  types.StringValue("WEB"),
		IsPrivate:                   types.BoolValue(true),
		Description:                 types.StringValue(""),
		Website:                     types.StringValue(""),
		ForkPolicy:                  types.StringValue("allow_forks"),
		Language:                    types.StringValue(language),
		HasIssues:                   hasIssues,
		HasWiki:                     hasWiki,
		SCM:                         types.StringValue("git"),
		PipelinesEnabled:            types.BoolValue(true),
		InheritBranchingModel:       types.BoolValue(true),
		InheritDefaultMergeStrategy: types.BoolValue(false),
		Avatar:                      types.StringNull(),
		UUID:                        types.StringValue(repositoryUUID),
		CloneHTTPS:                  types.StringValue("https://bitbucket.org/acme/website.git"),
		CloneSSH:                    types.StringValue("git@bitbucket.org:acme/website.git"),
		resourceSettings:            noSettings(t.Context()),
	}
}
