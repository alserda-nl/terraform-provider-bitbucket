package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// repositoryUserPermissionType is the resource's type.
const repositoryUserPermissionType = "bitbucket_repository_user_permission"

// repositoryUserPermissionModel is bitbucket_repository_user_permission's arguments and attributes.
type repositoryUserPermissionModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the permission is on.
	Repository types.String `tfsdk:"repository"`
	// userSubject is the user the permission is of.
	userSubject
	// permissionFields are the permission's own attributes.
	permissionFields
}

func (m *repositoryUserPermissionModel) permission() *permissionFields {
	return &m.permissionFields
}

func (m *repositoryUserPermissionModel) ids() []string {
	return []string{m.Workspace.ValueString(), m.Repository.ValueString(), m.UserID.ValueString()}
}

// newRepositoryUserPermissionResource is bitbucket_repository_user_permission.
func newRepositoryUserPermissionResource() resource.Resource {
	return &permissionResource[repositoryUserPermissionModel, *repositoryUserPermissionModel]{
		kind: permissionKind{
			typeName: repositoryUserPermissionType,
			subject:  "user",
			parent:   "repository",
			description: "A user's explicit permission on a repository; the user must be a member of the workspace. A create refuses a " +
				"user who holds an explicit permission there already, granted outside Terraform, and names its import id. " +
				"Bitbucket gives a repository's creator an explicit `admin` permission on it, so the account that made the " +
				"repository is imported, not created. Now and then Bitbucket leaves that permission out, and a create then " +
				"grants the configured one. Bitbucket answers `none` for a user without an explicit permission: an import of " +
				"such a user is refused, and a permission removed outside Terraform shows in the next plan, which grants it " +
				"again. " + needsAPIToken +
				"An API token needs the scope `read:repository:bitbucket` to read, and " +
				"`admin:repository:bitbucket` with `write:permission:bitbucket` to grant or change a permission and with " +
				"`delete:permission:bitbucket` to remove one.",
			permissions: repositoryPermissions(),
			attributes: map[string]schema.Attribute{
				"workspace":  workspaceAttribute(),
				"repository": repositoryAttribute(),
				"user_id":    userIDAttribute(),
				"account_id": accountIDAttribute(),
			},
			importID: importID{
				resourceType: repositoryUserPermissionType,
				parts: []importPart{
					{attribute: "workspace", slug: true},
					{attribute: "repository"},
					{attribute: "user_id", uuid: true},
				},
				drfaust92: "workspace:repo_slug:user_id",
			},
			read: func(ctx context.Context, c *client.Client, ids []string) (permissionAnswer, error) {
				return userAnswer(c.Repositories.GetUserPermission(ctx, ids[0], ids[1], ids[2]))
			},
			write: func(ctx context.Context, c *client.Client, ids []string, permission string) (permissionAnswer, error) {
				return userAnswer(c.Repositories.UpdateUserPermission(ctx, ids[0], ids[1], ids[2], permission))
			},
			remove: func(ctx context.Context, c *client.Client, ids []string) error {
				return c.Repositories.DeleteUserPermission(ctx, ids[0], ids[1], ids[2])
			},
		},
		conversion: repositoryUserPermissionConversion(),
	}
}

// repositoryUserPermissionConversion converts DrFaust92's bitbucket_repository_user_permission:
// repo_slug becomes repository, and its id is dropped.
func repositoryUserPermissionConversion() drfaust92Conversion[repositoryUserPermissionModel] {
	return drfaust92Conversion[repositoryUserPermissionModel]{
		typeName:     repositoryUserPermissionType,
		identifiedBy: []string{"workspace", "repository", "user_id"},
		convert: func(ctx context.Context, old drfaust92State) (repositoryUserPermissionModel, diag.Diagnostics) {
			return repositoryUserPermissionModel{
				Workspace:   old.WorkspaceAt("workspace"),
				Repository:  old.StringAt("repo_slug"),
				userSubject: userSubject{UserID: old.StringAt("user_id")},
				permissionFields: permissionFields{
					Permission:       old.StringAt("permission"),
					resourceSettings: noSettings(ctx),
				},
			}, nil
		},
	}
}
