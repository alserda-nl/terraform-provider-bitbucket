package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// projectUserPermissionType is the resource's type.
const projectUserPermissionType = "bitbucket_project_user_permission"

// projectUserPermissionModel is bitbucket_project_user_permission's arguments and attributes.
type projectUserPermissionModel struct {
	// Workspace is the workspace the project is in.
	Workspace types.String `tfsdk:"workspace"`
	// ProjectKey is the key of the project the permission is on.
	ProjectKey types.String `tfsdk:"project_key"`
	// userSubject is the user the permission is of.
	userSubject
	// permissionFields are the permission's own attributes.
	permissionFields
}

func (m *projectUserPermissionModel) permission() *permissionFields {
	return &m.permissionFields
}

func (m *projectUserPermissionModel) ids() []string {
	return []string{m.Workspace.ValueString(), m.ProjectKey.ValueString(), m.UserID.ValueString()}
}

// newProjectUserPermissionResource is bitbucket_project_user_permission.
func newProjectUserPermissionResource() resource.Resource {
	return &permissionResource[projectUserPermissionModel, *projectUserPermissionModel]{
		kind: permissionKind{
			typeName: projectUserPermissionType,
			subject:  "user",
			parent:   "project",
			description: "A user's explicit permission on a project; the user must be a member of the workspace. A create refuses a " +
				"user who holds an explicit permission there already, granted outside Terraform, and names its import id. " +
				"Bitbucket gives a project's creator an explicit `admin` permission on it, so the account that made the " +
				"project is imported, not created. Bitbucket answers `none` for a user without an explicit permission: an " +
				"import of such a user is refused, and a permission removed outside Terraform shows in the next plan, which " +
				"grants it again. Bitbucket lets no OAuth consumer grant or change a permission. An API token needs the " +
				"scope `read:project:bitbucket` to read, and " +
				"`admin:project:bitbucket` with `write:permission:bitbucket` to grant or change a permission and with " +
				"`delete:permission:bitbucket` to remove one.",
			permissions: projectPermissions(),
			attributes: map[string]schema.Attribute{
				"workspace":   workspaceAttribute(),
				"project_key": projectKeyAttribute("The key of the project the permission is on."),
				"user_id":     userIDAttribute(),
				"account_id":  accountIDAttribute(),
			},
			importID: importID{
				resourceType: projectUserPermissionType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "project_key"},
					{attribute: "user_id", uuid: true},
				},
				drfaust92: "workspace:project_key:user_id",
			},
			read: func(ctx context.Context, c *client.Client, ids []string) (permissionAnswer, error) {
				return userAnswer(c.Projects.GetUserPermission(ctx, ids[0], ids[1], ids[2]))
			},
			write: func(ctx context.Context, c *client.Client, ids []string, permission string) (permissionAnswer, error) {
				return userAnswer(c.Projects.UpdateUserPermission(ctx, ids[0], ids[1], ids[2], permission))
			},
			remove: func(ctx context.Context, c *client.Client, ids []string) error {
				return c.Projects.DeleteUserPermission(ctx, ids[0], ids[1], ids[2])
			},
		},
		conversion: projectUserPermissionConversion(),
	}
}

// projectUserPermissionConversion converts DrFaust92's bitbucket_project_user_permission, whose
// arguments keep their names; its id is dropped.
func projectUserPermissionConversion() drfaust92Conversion[projectUserPermissionModel] {
	return drfaust92Conversion[projectUserPermissionModel]{
		typeName:     projectUserPermissionType,
		identifiedBy: []string{"workspace", "project_key", "user_id"},
		convert: func(ctx context.Context, old drfaust92State) (projectUserPermissionModel, diag.Diagnostics) {
			return projectUserPermissionModel{
				Workspace:   old.WorkspaceAt("workspace"),
				ProjectKey:  old.StringAt("project_key"),
				userSubject: userSubject{UserID: old.StringAt("user_id")},
				permissionFields: permissionFields{
					Permission:       old.StringAt("permission"),
					resourceSettings: noSettings(ctx),
				},
			}, nil
		},
	}
}
