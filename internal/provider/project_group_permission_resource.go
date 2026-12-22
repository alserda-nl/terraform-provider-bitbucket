package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// projectGroupPermissionType is the resource's type.
const projectGroupPermissionType = "bitbucket_project_group_permission"

// projectGroupPermissionModel is bitbucket_project_group_permission's arguments and attributes.
type projectGroupPermissionModel struct {
	// Workspace is the workspace the project is in.
	Workspace types.String `tfsdk:"workspace"`
	// ProjectKey is the key of the project the permission is on.
	ProjectKey types.String `tfsdk:"project_key"`
	// groupSubject is the group the permission is of.
	groupSubject
	// permissionFields are the permission's own attributes.
	permissionFields
}

func (m *projectGroupPermissionModel) permission() *permissionFields {
	return &m.permissionFields
}

func (m *projectGroupPermissionModel) ids() []string {
	return []string{m.Workspace.ValueString(), m.ProjectKey.ValueString(), m.GroupSlug.ValueString()}
}

// newProjectGroupPermissionResource is bitbucket_project_group_permission.
func newProjectGroupPermissionResource() resource.Resource {
	return &permissionResource[projectGroupPermissionModel, *projectGroupPermissionModel]{
		kind: permissionKind{
			typeName: projectGroupPermissionType,
			subject:  "group",
			parent:   "project",
			description: "A group's explicit permission on a project. A create refuses a group that holds an explicit permission there " +
				"already, granted outside Terraform, and names its import id. Bitbucket answers `none` for a group without " +
				"one: an import of such a group is refused, and a permission removed outside Terraform shows in the next " +
				"plan, which grants it again. Bitbucket lets no OAuth consumer grant or change a permission. An API token " +
				"needs the scope `read:project:bitbucket` to read, and " +
				"`admin:project:bitbucket` with `write:permission:bitbucket` to grant or change a permission and with " +
				"`delete:permission:bitbucket` to remove one.",
			permissions: projectPermissions(),
			attributes: map[string]schema.Attribute{
				"workspace":   workspaceAttribute(),
				"project_key": projectKeyAttribute("The key of the project the permission is on."),
				"group_slug":  groupSlugAttribute(),
			},
			importID: importID{
				resourceType: projectGroupPermissionType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "project_key"},
					{attribute: "group_slug"},
				},
				drfaust92: "workspace:project_key:group_slug",
			},
			read: func(ctx context.Context, c *client.Client, ids []string) (permissionAnswer, error) {
				return groupAnswer(c.Projects.GetGroupPermission(ctx, ids[0], ids[1], ids[2]))
			},
			write: func(ctx context.Context, c *client.Client, ids []string, permission string) (permissionAnswer, error) {
				return groupAnswer(c.Projects.UpdateGroupPermission(ctx, ids[0], ids[1], ids[2], permission))
			},
			remove: func(ctx context.Context, c *client.Client, ids []string) error {
				return c.Projects.DeleteGroupPermission(ctx, ids[0], ids[1], ids[2])
			},
		},
		conversion: projectGroupPermissionConversion(),
	}
}

// projectGroupPermissionConversion converts DrFaust92's bitbucket_project_group_permission, whose
// arguments keep their names; its id is dropped.
func projectGroupPermissionConversion() drfaust92Conversion[projectGroupPermissionModel] {
	return drfaust92Conversion[projectGroupPermissionModel]{
		typeName:     projectGroupPermissionType,
		identifiedBy: []string{"workspace", "project_key", "group_slug"},
		convert: func(ctx context.Context, old drfaust92State) (projectGroupPermissionModel, diag.Diagnostics) {
			return projectGroupPermissionModel{
				Workspace:    old.WorkspaceAt("workspace"),
				ProjectKey:   old.StringAt("project_key"),
				groupSubject: groupSubject{GroupSlug: old.StringAt("group_slug")},
				permissionFields: permissionFields{
					Permission:       old.StringAt("permission"),
					resourceSettings: noSettings(ctx),
				},
			}, nil
		},
	}
}
