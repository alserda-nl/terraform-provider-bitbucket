package testacc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// The three variable resources' types.
const (
	workspaceVariable  = "bitbucket_workspace_variable"
	repositoryVariable = "bitbucket_repository_variable"
	deploymentVariable = "bitbucket_deployment_variable"
)

// noWaits is a provider block's verify that reads again at once, for the fake, which needs no wait.
const noWaits = `verify = { interval = "0s" }`

// keyArgument is a variable's key argument.
func keyArgument(key string) string {
	return fmt.Sprintf("key = %q", key)
}

// variableKind is one of the three variable resources, as its tests write and read it.
type variableKind struct {
	// resourceType is the resource's type.
	resourceType string
	// parentValues are the values of the variable's parents: the workspace, then the repository and
	// the environment as far as the kind has them.
	parentValues func(b *backend, p parents) []string
	// drfaust92Parent is DrFaust92's argument that names the variable's parent.
	drfaust92Parent func(workspace string, p parents) string
	// seed stores a variable in the fake's parents p.
	seed func(b *backend, p parents, variable models.PipelineVariable)
	// elsewhere seeds another parent of the kind's own in the fake, and names it as b and p would.
	elsewhere func(b *backend, p parents) (*backend, parents)
	// list lists the variables of the parents, as a test checks what Bitbucket holds.
	list func(ctx context.Context, b *backend, p parents) ([]models.PipelineVariable, error)
	// create makes a variable outside Terraform.
	create func(ctx context.Context, b *backend, p parents, variable models.PipelineVariableRequest) (*models.PipelineVariable, error)
	// update changes a variable outside Terraform.
	update func(ctx context.Context, b *backend, p parents, uuid string, variable models.PipelineVariableRequest) error
	// remove deletes a variable outside Terraform.
	remove func(ctx context.Context, b *backend, p parents, uuid string) error
}

// variableKinds are the three variable resources.
func variableKinds() []variableKind {
	return []variableKind{
		{
			resourceType: workspaceVariable,
			parentValues: func(b *backend, _ parents) []string {
				return []string{b.workspace}
			},
			drfaust92Parent: func(workspace string, _ parents) string {
				return fmt.Sprintf("workspace = %q", workspace)
			},
			seed: func(b *backend, _ parents, variable models.PipelineVariable) {
				b.fake.SeedWorkspaceVariable(b.seeded, variable)
			},
			elsewhere: func(b *backend, p parents) (*backend, parents) {
				other := *b
				other.seeded = b.fake.SeedWorkspace(fakebitbucket.NewWorkspace(fakebitbucket.Workspace.WithSlug("elsewhere")))
				other.workspace = other.seeded.Slug

				return &other, p
			},
			list: func(ctx context.Context, b *backend, _ parents) ([]models.PipelineVariable, error) {
				return b.client.Pipelines.ListWorkspaceVariables(ctx, b.workspace)
			},
			create: func(ctx context.Context, b *backend, _ parents, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return b.client.Pipelines.CreateWorkspaceVariable(ctx, b.workspace, variable)
			},
			update: func(ctx context.Context, b *backend, _ parents, uuid string, variable models.PipelineVariableRequest) error {
				_, err := b.client.Pipelines.UpdateWorkspaceVariable(ctx, b.workspace, uuid, variable)
				return err
			},
			remove: func(ctx context.Context, b *backend, _ parents, uuid string) error {
				return b.client.Pipelines.DeleteWorkspaceVariable(ctx, b.workspace, uuid)
			},
		},
		{
			resourceType: repositoryVariable,
			parentValues: func(b *backend, p parents) []string {
				return []string{b.workspace, p.repository}
			},
			drfaust92Parent: func(workspace string, p parents) string {
				return fmt.Sprintf("repository = %q", workspace+"/"+p.repository)
			},
			seed: func(b *backend, p parents, variable models.PipelineVariable) {
				b.fake.SeedRepositoryVariable(p.seeded, variable)
			},
			elsewhere: func(b *backend, p parents) (*backend, parents) {
				project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey("ELSEWHERE")))
				p.seeded = b.fake.SeedRepository(fakebitbucket.NewRepository(
					fakebitbucket.Repository.WithWorkspace(b.seeded),
					fakebitbucket.Repository.WithProject(project),
					fakebitbucket.Repository.WithSlug("elsewhere"),
				))
				p.repository = p.seeded.Slug

				return b, p
			},
			list: func(ctx context.Context, b *backend, p parents) ([]models.PipelineVariable, error) {
				return b.client.Pipelines.ListRepositoryVariables(ctx, b.workspace, p.repository)
			},
			create: func(ctx context.Context, b *backend, p parents, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return b.client.Pipelines.CreateRepositoryVariable(ctx, b.workspace, p.repository, variable)
			},
			update: func(ctx context.Context, b *backend, p parents, uuid string, variable models.PipelineVariableRequest) error {
				_, err := b.client.Pipelines.UpdateRepositoryVariable(ctx, b.workspace, p.repository, uuid, variable)
				return err
			},
			remove: func(ctx context.Context, b *backend, p parents, uuid string) error {
				return b.client.Pipelines.DeleteRepositoryVariable(ctx, b.workspace, p.repository, uuid)
			},
		},
		{
			resourceType: deploymentVariable,
			parentValues: func(b *backend, p parents) []string {
				return []string{b.workspace, p.repository, p.environment}
			},
			drfaust92Parent: func(workspace string, p parents) string {
				return fmt.Sprintf("deployment = %q", fmt.Sprintf("%s/%s:%s", workspace, p.repository, p.environment))
			},
			seed: func(b *backend, p parents, variable models.PipelineVariable) {
				b.fake.SeedDeploymentVariable(p.seeded, p.environment, variable)
			},
			elsewhere: func(b *backend, p parents) (*backend, parents) {
				p.environment = b.fake.SeedEnvironment(p.seeded, fakebitbucket.NewEnvironment(fakebitbucket.Environment.WithName("elsewhere"))).UUID

				return b, p
			},
			list: func(ctx context.Context, b *backend, p parents) ([]models.PipelineVariable, error) {
				return b.client.Pipelines.ListDeploymentVariables(ctx, b.workspace, p.repository, p.environment)
			},
			create: func(ctx context.Context, b *backend, p parents, variable models.PipelineVariableRequest) (*models.PipelineVariable, error) {
				return b.client.Pipelines.CreateDeploymentVariable(ctx, b.workspace, p.repository, p.environment, variable)
			},
			update: func(ctx context.Context, b *backend, p parents, uuid string, variable models.PipelineVariableRequest) error {
				_, err := b.client.Pipelines.UpdateDeploymentVariable(ctx, b.workspace, p.repository, p.environment, uuid, variable)
				return err
			},
			remove: func(ctx context.Context, b *backend, p parents, uuid string) error {
				return b.client.Pipelines.DeleteDeploymentVariable(ctx, b.workspace, p.repository, p.environment, uuid)
			},
		},
	}
}

// kindOf returns the variable kind of resourceType.
func kindOf(t *testing.T, resourceType string) variableKind {
	t.Helper()

	for _, kind := range variableKinds() {
		if kind.resourceType == resourceType {
			return kind
		}
	}

	t.Fatalf("no variable kind %s", resourceType)
	return variableKind{}
}

// parentArguments are the arguments that name the variable's parents, one a line.
func (kind variableKind) parentArguments(b *backend, p parents) []string {
	names := []string{"workspace", "repository", "environment"}
	values := kind.parentValues(b, p)
	arguments := make([]string, len(values))
	for i, value := range values {
		arguments[i] = fmt.Sprintf("%s = %q", names[i], value)
	}

	return arguments
}

// importPrefix is the import id's parts before the variable's UUID or key, with a slash after them.
func (kind variableKind) importPrefix(b *backend, p parents) string {
	return strings.Join(kind.parentValues(b, p), "/") + "/"
}

// config returns the provider block and a variable of kind named test, with its arguments added
// one a line, such as `key = "TOKEN"`.
func (kind variableKind) config(b *backend, p parents, arguments ...string) string {
	return b.providerBlock() + kind.resource(b, p, arguments...)
}

// resource returns a variable of kind named test, with its arguments added one a line.
func (kind variableKind) resource(b *backend, p parents, arguments ...string) string {
	return resourceBlock(kind.resourceType, append(kind.parentArguments(b, p), arguments...)...)
}

// resourceBlock is a resource of resourceType named test, with its arguments one a line.
func resourceBlock(resourceType string, arguments ...string) string {
	return namedResourceBlock(resourceType, "test", arguments...)
}

// namedResourceBlock is a resource of resourceType named name, with its arguments one a line.
func namedResourceBlock(resourceType, name string, arguments ...string) string {
	return fmt.Sprintf("resource %q %q {\n  %s\n}\n", resourceType, name, strings.Join(arguments, "\n  "))
}

// address is the test variable's address in the configuration.
func (kind variableKind) address() string {
	return kind.resourceType + ".test"
}

// held returns the variable with key that Bitbucket holds, waiting while its list leaves the variable
// out, as it can for a few seconds after a create; it logs how long the list took.
func (kind variableKind) held(t *testing.T, b *backend, p parents, key string) (*models.PipelineVariable, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	var found *models.PipelineVariable
	lists := 0
	err := client.Verify(ctx, func(ctx context.Context) (bool, error) {
		lists++
		variables, err := kind.list(ctx, b, p)
		if err != nil {
			return false, err
		}

		for _, variable := range variables {
			if variable.Key == key {
				found = &variable
				return true, nil
			}
		}

		return false, fmt.Errorf("Bitbucket lists no %s with the key %s", kind.resourceType, key)
	})
	if lists > 1 {
		t.Logf("the list showed %s after %d lists", key, lists)
	}

	return found, err
}

// holds checks that Bitbucket holds the variable with key, its value as expected and secured as asked.
func (kind variableKind) holds(t *testing.T, b *backend, p parents, key, value string, secured bool) func(*terraform.State) error {
	return func(*terraform.State) error {
		variable, err := kind.held(t, b, p, key)
		switch {
		case err != nil:
			return err
		case variable.Secured != secured:
			return fmt.Errorf("Bitbucket holds %s with secured %t, want %t", key, variable.Secured, secured)
		case !secured && variable.Value != value:
			return fmt.Errorf("Bitbucket holds %s with another value", key)
		}

		return nil
	}
}

// uuidOf returns the UUID the state holds for the test variable, to make an import id or a change
// outside Terraform with.
func (kind variableKind) uuidOf(state *terraform.State) (string, error) {
	resource, found := state.RootModule().Resources[kind.address()]
	if !found {
		return "", fmt.Errorf("the state holds no %s", kind.address())
	}

	return resource.Primary.Attributes["uuid"], nil
}

// testKey returns a key no other test of the run uses, as the tests share the test workspace's
// parents: the test's name, upper-cased, with only letters, digits and underscores.
func testKey(t *testing.T) string {
	t.Helper()

	return "TFACC_" + strings.Map(
		func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z':
				return r - 'a' + 'A'
			case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
				return r
			default:
				return '_'
			}
		},
		t.Name(),
	)
}

// sentUpdates counts the updates of a variable the fake received, none against the test workspace.
func (b *backend) sentUpdates() int {
	if b.againstTestWorkspace() {
		return 0
	}

	updates := 0
	for _, request := range b.fake.Requests() {
		if request.Method == http.MethodPut {
			updates++
		}
	}

	return updates
}

// sent checks the value the last write of method sent, as the fake recorded it.
func (b *backend) sent(method, value string) resource.TestCheckFunc {
	return lastSent(b, method, func(body models.PipelineVariableRequest) error {
		if body.Value != value {
			return fmt.Errorf("the last %s sent another value than %q", method, value)
		}

		return nil
	})
}

// lastSent checks with check the body the last write of method sent, as the fake recorded it; against
// the test workspace, which records nothing, it checks nothing.
func lastSent[T any](b *backend, method string, check func(T) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if b.againstTestWorkspace() {
			return nil
		}

		requests := b.fake.Requests()
		for i := len(requests) - 1; i >= 0; i-- {
			if requests[i].Method != method || requests[i].Body == nil {
				continue
			}

			var body T
			if err := json.Unmarshal(requests[i].Body, &body); err != nil {
				return err
			}

			return check(body)
		}

		return fmt.Errorf("no %s reached the fake", method)
	}
}

// sentCreates counts the creates of a variable the fake received.
func (b *backend) sentCreates() int {
	creates := 0
	for _, request := range b.fake.Requests() {
		if request.Method == http.MethodPost {
			creates++
		}
	}

	return creates
}
