package testacc

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/assert"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

// The four permission resources' types.
const (
	repositoryUserPermission  = "bitbucket_repository_user_permission"
	repositoryGroupPermission = "bitbucket_repository_group_permission"
	projectUserPermission     = "bitbucket_project_user_permission"
	projectGroupPermission    = "bitbucket_project_group_permission"
)

// permissionKind is one of the four permission resources, as its tests write and read it.
type permissionKind struct {
	// resourceType is the resource's type.
	resourceType string
	// short names the kind in the names of the repositories and projects its tests make.
	short string
	// onProject says the permission is on a project; otherwise it is on a repository.
	onProject bool
	// subjectAttribute is the argument that names the user or the group.
	subjectAttribute string
	// subject returns the user or the group a test grants a permission to, or skips the test.
	subject func(t *testing.T, b *backend) string
	// read, write and remove call the client for subject's permission on parent, the repository's
	// slug or the project's key, as a test does outside Terraform.
	read   func(ctx context.Context, b *backend, parent, subject string) (string, error)
	write  func(ctx context.Context, b *backend, parent, subject, permission string) error
	remove func(ctx context.Context, b *backend, parent, subject string) error
}

// permissionKinds are the four permission resources.
func permissionKinds() []permissionKind {
	return []permissionKind{
		{
			resourceType:     repositoryUserPermission,
			short:            "ruser",
			subjectAttribute: "user_id",
			subject:          anotherMember,
			read: func(ctx context.Context, b *backend, parent, subject string) (string, error) {
				answer, err := b.client.Repositories.GetUserPermission(ctx, b.workspace, parent, subject)
				if err != nil {
					return "", err
				}

				return answer.Permission, nil
			},
			write: func(ctx context.Context, b *backend, parent, subject, permission string) error {
				_, err := b.client.Repositories.UpdateUserPermission(ctx, b.workspace, parent, subject, permission)
				return err
			},
			remove: func(ctx context.Context, b *backend, parent, subject string) error {
				return b.client.Repositories.DeleteUserPermission(ctx, b.workspace, parent, subject)
			},
		},
		{
			resourceType:     repositoryGroupPermission,
			short:            "rgroup",
			subjectAttribute: "group_slug",
			subject: func(t *testing.T, b *backend) string {
				return b.testGroup(t)
			},
			read: func(ctx context.Context, b *backend, parent, subject string) (string, error) {
				answer, err := b.client.Repositories.GetGroupPermission(ctx, b.workspace, parent, subject)
				if err != nil {
					return "", err
				}

				return answer.Permission, nil
			},
			write: func(ctx context.Context, b *backend, parent, subject, permission string) error {
				_, err := b.client.Repositories.UpdateGroupPermission(ctx, b.workspace, parent, subject, permission)
				return err
			},
			remove: func(ctx context.Context, b *backend, parent, subject string) error {
				return b.client.Repositories.DeleteGroupPermission(ctx, b.workspace, parent, subject)
			},
		},
		{
			resourceType:     projectUserPermission,
			short:            "puser",
			onProject:        true,
			subjectAttribute: "user_id",
			subject:          anotherMember,
			read: func(ctx context.Context, b *backend, parent, subject string) (string, error) {
				answer, err := b.client.Projects.GetUserPermission(ctx, b.workspace, parent, subject)
				if err != nil {
					return "", err
				}

				return answer.Permission, nil
			},
			write: func(ctx context.Context, b *backend, parent, subject, permission string) error {
				_, err := b.client.Projects.UpdateUserPermission(ctx, b.workspace, parent, subject, permission)
				return err
			},
			remove: func(ctx context.Context, b *backend, parent, subject string) error {
				return b.client.Projects.DeleteUserPermission(ctx, b.workspace, parent, subject)
			},
		},
		{
			resourceType:     projectGroupPermission,
			short:            "pgroup",
			onProject:        true,
			subjectAttribute: "group_slug",
			subject: func(t *testing.T, b *backend) string {
				return b.testGroup(t)
			},
			read: func(ctx context.Context, b *backend, parent, subject string) (string, error) {
				answer, err := b.client.Projects.GetGroupPermission(ctx, b.workspace, parent, subject)
				if err != nil {
					return "", err
				}

				return answer.Permission, nil
			},
			write: func(ctx context.Context, b *backend, parent, subject, permission string) error {
				_, err := b.client.Projects.UpdateGroupPermission(ctx, b.workspace, parent, subject, permission)
				return err
			},
			remove: func(ctx context.Context, b *backend, parent, subject string) error {
				return b.client.Projects.DeleteGroupPermission(ctx, b.workspace, parent, subject)
			},
		},
	}
}

// anotherMember returns a member of the workspace other than the login account, which makes the tests'
// repositories and projects and so holds admin on them. The tests seed one on the fake only.
func anotherMember(t *testing.T, b *backend) string {
	t.Helper()

	if b.againstTestWorkspace() {
		t.Skip("needs a member of the workspace other than the login account, which the tests seed on the fake only")
	}

	return b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount()).UUID
}

// permissionKindsOf returns the permission kinds whose subject is attribute, user_id or group_slug.
func permissionKindsOf(attribute string) []permissionKind {
	var kinds []permissionKind
	for _, kind := range permissionKinds() {
		if kind.subjectAttribute == attribute {
			kinds = append(kinds, kind)
		}
	}

	return kinds
}

// permissionKindOf returns the permission kind whose type is resourceType.
func permissionKindOf(resourceType string) permissionKind {
	kinds := permissionKinds()
	return kinds[slices.IndexFunc(kinds, func(kind permissionKind) bool { return kind.resourceType == resourceType })]
}

// address is the test permission's address in the configuration.
func (kind permissionKind) address() string {
	return kind.resourceType + ".test"
}

// parentName is the slug of the repository, or the key of the project, a test of the kind makes for
// scenario: a run's tests share the test workspace.
func (kind permissionKind) parentName(scenario string) string {
	name := fmt.Sprintf("tfacc-%s-%s", kind.short, scenario)
	if kind.onProject {
		return strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	}

	return name
}

// importID is the permission's import id.
func (kind permissionKind) importID(b *backend, parent, subject string) string {
	return strings.Join([]string{b.workspace, parent, subject}, "/")
}

// named is how the provider's messages name the permission of subject on parent.
func (kind permissionKind) named(b *backend, parent, subject string) string {
	of, _, _ := strings.Cut(kind.subjectAttribute, "_")
	on := "repository"
	if kind.onProject {
		on = "project"
	}

	return fmt.Sprintf("permission of %s %s on %s %s/%s", of, subject, on, b.workspace, parent)
}

// consumerRefusal matches the error with summary that names the OAuth consumer and then the way out.
func consumerRefusal(summary, wayOut string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`(?s)%s.*%s.*%s`,
		wrappedMessage(summary),
		wrappedMessage("The provider logs in with an OAuth consumer:"),
		wrappedMessage(wayOut),
	))
}

// cannotSetWithAConsumer matches the refusal to create or change a permission with an OAuth consumer.
func cannotSetWithAConsumer() *regexp.Regexp {
	return consumerRefusal(
		"Cannot set a permission with an OAuth consumer",
		"Set the resource's provider to a provider block that logs in with an API token",
	)
}

// assertConsumerOnlyRead checks that the fake's OAuth consumer read permissions and changed none.
func assertConsumerOnlyRead(t *testing.T, b *backend) {
	t.Helper()
	methods := map[string]bool{}
	for _, request := range b.fake.Requests() {
		if request.Credential == fakebitbucket.CredentialBearer && strings.Contains(request.Path, "/permissions-config/") {
			methods[request.Method] = true
		}
	}

	assert.Equal(t, map[string]bool{http.MethodGet: true}, methods, "the methods of the consumer's calls to the permissions")
}

// sentPermissions counts the permissions the fake was sent to grant or change.
func (b *backend) sentPermissions() int {
	writes := 0
	for _, request := range b.fake.Requests() {
		if request.Method == http.MethodPut && strings.Contains(request.Path, "/permissions-config/") {
			writes++
		}
	}

	return writes
}

// config returns the provider block, the test's own repository or project named parent and, given
// arguments, the test permission on it with the arguments added one a line.
func (kind permissionKind) config(b *backend, p parents, parent string, arguments ...string) string {
	config := b.ownRepositoryConfig(p, parent)
	reference := "repository = bitbucket_repository.test.slug"
	if kind.onProject {
		config = b.providerBlock(noWaitsAgainstTheFake(b)...) + resourceBlock("bitbucket_project",
			fmt.Sprintf("workspace = %q", b.workspace),
			keyArgument(parent),
			nameArgument(parent),
		)
		reference = "project_key = bitbucket_project.test.key"
	}
	if len(arguments) == 0 {
		return config
	}

	return config + resourceBlock(kind.resourceType, append([]string{fmt.Sprintf("workspace = %q", b.workspace), reference}, arguments...)...)
}

// grant is the arguments of the test permission: subject, by the kind's attribute, and permission.
func (kind permissionKind) grant(subject, permission string) []string {
	return []string{
		fmt.Sprintf("%s = %q", kind.subjectAttribute, subject),
		fmt.Sprintf("permission = %q", permission),
	}
}

// holds checks that Bitbucket answers permission for subject on parent, waiting while it answers
// another.
func (kind permissionKind) holds(b *backend, parent, subject, permission string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		answered, err := kind.read(ctx, b, parent, subject)
		if err != nil {
			return err
		}

		return expect(answered == permission, fmt.Sprintf("the permission %s of %s, but %s", permission, subject, answered))
	})
}

// groupWithDefault returns the slug of a group the fake seeds, which gets permission on each repository
// made after it.
func (b *backend) groupWithDefault(permission string) string {
	return b.fake.SeedGroup(fakebitbucket.NewGroup(
		fakebitbucket.Group.WithWorkspace(b.seeded),
		fakebitbucket.Group.WithDefaultPermission(permission),
	)).Slug
}

// testGroup returns the slug of a group in the backend's workspace: one the fake seeds, or the test
// workspace's group BITBUCKET_TEST_GROUP names, without which the test is skipped.
func (b *backend) testGroup(t *testing.T) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.fake.SeedGroup(fakebitbucket.NewGroup(fakebitbucket.Group.WithWorkspace(b.seeded))).Slug
	}

	slug := os.Getenv("BITBUCKET_TEST_GROUP")
	if slug == "" {
		t.Skip("needs BITBUCKET_TEST_GROUP, the slug of a group of the test workspace")
	}

	return slug
}
