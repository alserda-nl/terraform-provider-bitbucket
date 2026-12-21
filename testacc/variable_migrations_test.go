package testacc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

// envDrFaust92State names a directory where a run against the test workspace keeps the state DrFaust92
// made, one file per release, from which the fake's runs are made.
const envDrFaust92State = "BITBUCKET_DRFAUST92_STATE"

// drfaust92Release is a DrFaust92 release a migration starts from, and what it can make.
type drfaust92Release struct {
	// version is the release.
	version string
	// plain says the release can make a variable that is not secured.
	plain bool
	// writeOnly says the release takes value_wo, whose value it keeps out of its state.
	writeOnly bool
	// sshKey says the release can make an account's SSH key.
	sshKey bool
	// fork says the release can make a fork.
	fork bool
	// runner says the release has bitbucket_pipeline_runner.
	runner bool
}

// drfaust92Releases are the releases a migration starts from: 2.51.0, the last before DrFaust92
// regenerated its client, 2.52.0, the first after it, and 2.57.0, with write-only values.
func drfaust92Releases() []drfaust92Release {
	return []drfaust92Release{
		// 2.51.0 creates a fork, then crashes in the repository's read, which sets an attribute a fork lacks.
		{version: "2.51.0", plain: true, sshKey: true},
		// 2.52.0 leaves secured out of a create when it is false, which Bitbucket refuses, sends an SSH key
		// with the zero time as its expiry, which Bitbucket refuses as past, and crashes as 2.51.0 does.
		{version: "2.52.0", plain: false},
		{
			version:   "2.57.0",
			plain:     true,
			writeOnly: true,
			sshKey:    true,
			fork:      true,
			runner:    true,
		},
	}
}

func TestVariables_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			start := b.drfaust92Start(t, release)
			ours := ourVariables(t, b, start.parents, start.variables)

			var last *terraformRun
			for _, route := range routes() {
				last = newTerraformRun(t)
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", start.state)
				last.migrate(route, release.version, b.providerBlock(), ours)
			}

			// The last route's state is ours, with which the variables are destroyed.
			if b.againstTestWorkspace() {
				last.terraform("destroy", "-auto-approve", "-input=false")
			}
		})
	}
}

// drfaust92Start is where a migration test starts: DrFaust92's state of variables, and what they are.
type drfaust92Start struct {
	// state is the state file DrFaust92's provider wrote.
	state string
	// variables are the variables it holds.
	variables []drfaust92Variable
	// parents are their parents.
	parents parents
}

// drfaust92Variable is one variable a migration test makes with DrFaust92's provider.
type drfaust92Variable struct {
	// resourceType is the variable's type, the same in both providers.
	resourceType string
	// name is its name in the configuration.
	name string
	// key is its key, which no other test of the run uses.
	key string
	// value is its value.
	value string
	// secured says whether it is secured.
	secured bool
	// writeOnly says its value goes through value_wo, which DrFaust92 keeps out of its state.
	writeOnly bool
}

// drfaust92Start returns the state DrFaust92 makes of release's variables: against the test workspace
// with DrFaust92's provider from the Registry, envDrFaust92State keeping a copy; against the fake the
// one testdata keeps, made so with every name and ID made up, with the fake seeded with what it names.
func (b *backend) drfaust92Start(t *testing.T, release drfaust92Release) drfaust92Start {
	t.Helper()

	p := b.parents(t)
	if !b.againstTestWorkspace() {
		return b.seededDrFaust92Start(t, release, p)
	}

	variables := drfaust92Variables(t, release)
	run := newTerraformRun(t)
	t.Cleanup(func() { b.removeLeftOver(t, p, variables, filepath.Join(run.dir, "terraform.tfstate")) })

	run.installDrFaust92(release.version)
	run.write("main.tf", drfaust92Configuration(t, release, b.workspace, p, variables))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-variables-%s.json", release.version))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return drfaust92Start{
		state:     string(state),
		variables: variables,
		parents:   p,
	}
}

// removeLeftOver deletes the variables DrFaust92's state at statePath names, and any of variables
// Bitbucket still lists, so a migration that fails before its destroy leaves the test workspace empty;
// the repository's delete would take the others along, but not a workspace's.
func (b *backend) removeLeftOver(t *testing.T, p parents, variables []drfaust92Variable, statePath string) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	// The state's UUIDs go first, as a list can leave out a variable made moments before.
	b.removeStated(ctx, t, p, statePath)
	b.removeListed(ctx, t, p, variables)
}

// removeStated deletes the variables DrFaust92's state at statePath names, by their UUIDs.
func (b *backend) removeStated(ctx context.Context, t *testing.T, p parents, statePath string) {
	var entries drfaust92Entries
	state, err := os.ReadFile(statePath) //nolint:gosec // the run's own state file
	if err != nil || json.Unmarshal(state, &entries) != nil {
		return
	}

	for _, resource := range entries.Resources {
		i := slices.IndexFunc(variableKinds(), func(kind variableKind) bool { return kind.resourceType == resource.Type })
		if i < 0 {
			continue
		}

		kind := variableKinds()[i]
		for _, instance := range resource.Instances {
			uuid, _ := instance.Attributes["uuid"].(string)
			if err := kind.remove(ctx, b, p, uuid); err != nil && !errors.Is(err, client.ErrNotFound) {
				t.Logf("removing the left-over %s %s: %v", resource.Type, uuid, err)
			}
		}
	}
}

// removeListed deletes whichever of variables Bitbucket still lists.
func (b *backend) removeListed(ctx context.Context, t *testing.T, p parents, variables []drfaust92Variable) {
	for _, kind := range variableKinds() {
		listed, err := kind.list(ctx, b, p)
		if err != nil {
			t.Logf("listing the left-over %ss: %v", kind.resourceType, err)
			continue
		}

		for _, variable := range listed {
			made := func(made drfaust92Variable) bool {
				return made.resourceType == kind.resourceType && made.key == variable.Key
			}
			if !slices.ContainsFunc(variables, made) {
				continue
			}

			if err := kind.remove(ctx, b, p, variable.UUID); err != nil && !errors.Is(err, client.ErrNotFound) {
				t.Logf("removing the left-over %s %s: %v", kind.resourceType, variable.Key, err)
			}
		}
	}
}

// drfaust92Variables are the variables release makes: of each type one secured, one plain unless the
// release cannot make one, and one plain through value_wo when the release takes it.
func drfaust92Variables(t *testing.T, release drfaust92Release) []drfaust92Variable {
	t.Helper()

	var variables []drfaust92Variable
	for _, kind := range variableKinds() {
		add := func(suffix string, secured, writeOnly bool) {
			name := strings.TrimPrefix(kind.resourceType, "bitbucket_") + suffix
			variables = append(variables, drfaust92Variable{
				resourceType: kind.resourceType,
				name:         name,
				key:          strings.ToUpper(fmt.Sprintf("%s_%s", testKey(t), name)),
				value:        valueOf(name),
				secured:      secured,
				writeOnly:    writeOnly,
			})
		}

		if release.plain {
			add("_plain", false, false)
		}
		add("_secured", true, false)
		if release.writeOnly {
			add("_write_only", false, true)
		}
	}

	return variables
}

// valueOf is the value of the variable a migration test names name: DrFaust92's state keeps no
// write-only value, from which the fake would be seeded.
func valueOf(name string) string {
	return "value-of-" + name
}

// drfaust92Configuration is DrFaust92's configuration of variables, in its own arguments.
func drfaust92Configuration(t *testing.T, release drfaust92Release, workspace string, p parents, variables []drfaust92Variable) string {
	t.Helper()

	configuration := terraformBlock(requiredProvider{name: "bitbucket", source: drfaust92Source, version: release.version}) + "\nprovider \"bitbucket\" {}\n"
	for _, variable := range variables {
		// DrFaust92 types value_wo_version as a string.
		value := fmt.Sprintf("value   = %q", variable.value)
		if variable.writeOnly {
			value = fmt.Sprintf("value_wo = %q\n  value_wo_version = \"1\"", variable.value)
		}

		configuration += fmt.Sprintf(
			"\nresource %q %q {\n  %s\n  key     = %q\n  %s\n  secured = %t\n}\n",
			variable.resourceType,
			variable.name,
			kindOf(t, variable.resourceType).drfaust92Parent(workspace, p),
			variable.key,
			value,
			variable.secured,
		)
	}

	return configuration
}

// ourVariables are the variables in our arguments, at the names DrFaust92's configuration gave them.
func ourVariables(t *testing.T, b *backend, p parents, variables []drfaust92Variable) []migrated {
	t.Helper()

	ours := make([]migrated, len(variables))
	for i, variable := range variables {
		value := []string{fmt.Sprintf("value   = %q", variable.value)}
		if variable.writeOnly {
			value = []string{fmt.Sprintf("value_wo = %q", variable.value), "value_wo_version = 1"}
		}

		ours[i] = migrated{
			resourceType: variable.resourceType,
			name:         variable.name,
			arguments: slices.Concat(
				kindOf(t, variable.resourceType).parentArguments(b, p),
				[]string{fmt.Sprintf("key     = %q", variable.key)},
				value,
				[]string{fmt.Sprintf("secured = %t", variable.secured)},
			),
		}
	}

	return ours
}

// seededDrFaust92Start returns the state testdata keeps of release's variables, which DrFaust92 made
// in the test workspace, every name and ID since made up, and seeds the fake with what it names.
func (b *backend) seededDrFaust92Start(t *testing.T, release drfaust92Release, p parents) drfaust92Start {
	t.Helper()

	state, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-variables-%s.json", release.version)))
	require.NoError(t, err)

	var entries drfaust92Entries
	require.NoError(t, json.Unmarshal(state, &entries))

	var variables []drfaust92Variable
	for _, resource := range entries.Resources {
		for _, instance := range resource.Instances {
			attributes := instance.Attributes
			version, _ := attributes["value_wo_version"].(string)
			variable := drfaust92Variable{
				resourceType: resource.Type,
				name:         resource.Name,
				key:          attributes["key"].(string),
				value:        valueOf(resource.Name),
				secured:      attributes["secured"].(bool),
				writeOnly:    version != "",
			}
			variables = append(variables, variable)

			seeded := fakebitbucket.NewVariable(
				fakebitbucket.Variable.WithUUID(attributes["uuid"].(string)),
				fakebitbucket.Variable.WithKey(variable.key),
				fakebitbucket.Variable.WithValue(variable.value),
				fakebitbucket.Variable.WithSecured(variable.secured),
			)
			// A deployment variable names its environment, which the fake stores it in.
			if deployment, ok := attributes["deployment"].(string); ok {
				_, p.environment, _ = strings.Cut(deployment, ":")
			}
			kindOf(t, resource.Type).seed(b, p, seeded)
		}
	}

	return drfaust92Start{
		state:     string(state),
		variables: variables,
		parents:   p,
	}
}

// drfaust92Entries is what the migration tests read of DrFaust92's state: each resource's type and
// name, and each instance's attributes.
type drfaust92Entries struct {
	// Resources are the state's resources.
	Resources []drfaust92Resource `json:"resources"`
}

// drfaust92Resource is one resource of DrFaust92's state.
type drfaust92Resource struct {
	// Type is the resource's type.
	Type string `json:"type"`
	// Name is the resource's name in DrFaust92's configuration.
	Name string `json:"name"`
	// Instances are the resource's instances, with their attributes.
	Instances []struct {
		// Attributes are the instance's attributes as DrFaust92's provider wrote them.
		Attributes map[string]any `json:"attributes"`
	} `json:"instances"`
}
