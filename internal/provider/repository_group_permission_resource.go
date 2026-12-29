package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// repositoryGroupPermissionType is the resource's type.
const repositoryGroupPermissionType = "bitbucket_repository_group_permission"

// repositoryGroupPermissionModel is bitbucket_repository_group_permission's arguments and attributes.
type repositoryGroupPermissionModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the permission is on.
	Repository types.String `tfsdk:"repository"`
	// groupSubject is the group the permission is of.
	groupSubject
	// permissionFields are the permission's own attributes.
	permissionFields
}

func (m *repositoryGroupPermissionModel) permission() *permissionFields {
	return &m.permissionFields
}

func (m *repositoryGroupPermissionModel) ids() []string {
	return []string{m.Workspace.ValueString(), m.Repository.ValueString(), m.GroupSlug.ValueString()}
}

// newRepositoryGroupPermissionResource is bitbucket_repository_group_permission.
func newRepositoryGroupPermissionResource() resource.Resource {
	return &permissionResource[repositoryGroupPermissionModel, *repositoryGroupPermissionModel]{
		kind: permissionKind{
			typeName: repositoryGroupPermissionType,
			subject:  "group",
			parent:   "repository",
			description: "A group's explicit permission on a repository. A create takes over a permission equal to the group's " +
				"default, which Bitbucket gives the group on each new repository, so one apply can make a repository and set " +
				"a group's permission on it. It refuses a group that holds another explicit permission there already, granted " +
				"outside Terraform, and names its import id. Bitbucket answers `none` for a group without one: an import of " +
				"such a group is refused, and a permission removed outside Terraform shows in the next plan, which grants it " +
				"again. Rename the resource with a `moved` block and leave `create_before_destroy` off it: otherwise the new " +
				"resource can take over the permission that Terraform then removes with the old one. According to " +
				"[an open Atlassian issue](https://jira.atlassian.com/browse/BCLOUD-24211), Bitbucket e-mails everyone with " +
				"access to the repository each time a group's permission is granted or changed. " + needsAPIToken + "An API token needs the scope `read:repository:bitbucket` to read, and " +
				"`admin:repository:bitbucket` with `write:permission:bitbucket` to grant or change a permission and with " +
				"`delete:permission:bitbucket` to remove one.",
			permissions: repositoryPermissions(),
			attributes: map[string]schema.Attribute{
				"workspace":  workspaceAttribute(),
				"repository": repositoryAttribute(),
				"group_slug": groupSlugAttribute(),
			},
			importID: importID{
				resourceType: repositoryGroupPermissionType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "repository"},
					{attribute: "group_slug"},
				},
				drfaust92: "workspace:repo_slug:group_slug",
			},
			read: func(ctx context.Context, c *client.Client, ids []string) (permissionAnswer, error) {
				return repositoryGroupAnswer(c.Repositories.GetGroupPermission(ctx, ids[0], ids[1], ids[2]))
			},
			write: func(ctx context.Context, c *client.Client, ids []string, permission string) (permissionAnswer, error) {
				return repositoryGroupAnswer(c.Repositories.UpdateGroupPermission(ctx, ids[0], ids[1], ids[2], permission))
			},
			remove: func(ctx context.Context, c *client.Client, ids []string) error {
				return c.Repositories.DeleteGroupPermission(ctx, ids[0], ids[1], ids[2])
			},
		},
		conversion: repositoryGroupPermissionConversion(),
	}
}

// repositoryGroupPermissionConversion converts DrFaust92's bitbucket_repository_group_permission:
// repo_slug becomes repository, and its id is dropped.
func repositoryGroupPermissionConversion() drfaust92Conversion[repositoryGroupPermissionModel] {
	return drfaust92Conversion[repositoryGroupPermissionModel]{
		typeName:     repositoryGroupPermissionType,
		identifiedBy: []string{"workspace", "repository", "group_slug"},
		convert: func(ctx context.Context, old drfaust92State) (repositoryGroupPermissionModel, diag.Diagnostics) {
			return repositoryGroupPermissionModel{
				Workspace:    old.WorkspaceAt("workspace"),
				Repository:   old.StringAt("repo_slug"),
				groupSubject: groupSubject{GroupSlug: old.StringAt("group_slug")},
				permissionFields: permissionFields{
					Permission:       old.StringAt("permission"),
					resourceSettings: noSettings(ctx),
				},
			}, nil
		},
	}
}
