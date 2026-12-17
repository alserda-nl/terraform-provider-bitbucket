package testacc

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"

	tfjson "github.com/hashicorp/terraform-json"
	"github.com/stretchr/testify/require"
)

// DrFaust92's provider's source in a configuration and its address in a state file.
const (
	drfaust92Source  = "DrFaust92/bitbucket"
	drfaust92Address = "registry.terraform.io/drfaust92/bitbucket"
)

// route is one of the three ways a resource moves from DrFaust92's provider to ours.
type route string

// The three routes.
const (
	// movedBlock moves each resource to a new address with a moved block, which calls MoveResourceState.
	movedBlock route = "moved block"
	// providerSwitch keeps each address and points bitbucket at ours, which calls UpgradeResourceState.
	providerSwitch route = "provider switch"
	// replaceProvider runs terraform state replace-provider first, which calls UpgradeResourceState too.
	replaceProvider route = "replace-provider"
)

// routes are the three ways, each of which a migration test runs.
func routes() []route {
	return []route{movedBlock, providerSwitch, replaceProvider}
}

// installDrFaust92 has terraform init install DrFaust92's release, checked against the hashes in
// testdata: from the user's cache folder when it is there, without asking the Registry, and otherwise
// from the Registry into that folder.
func (r *terraformRun) installDrFaust92(release string) {
	r.t.Helper()

	lock, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-%s.terraform.lock.hcl", release)))
	require.NoError(r.t, err)
	r.write(".terraform.lock.hcl", string(lock))

	dir, err := os.UserCacheDir()
	require.NoError(r.t, err)
	dir = filepath.Join(dir, "terraform-provider-bitbucket-tests", "plugins")
	require.NoError(r.t, os.MkdirAll(dir, 0o750))

	cached := filepath.Join(dir, "registry.terraform.io", "drfaust92", "bitbucket", release, runtime.GOOS+"_"+runtime.GOARCH)
	if _, err := os.Stat(cached); err != nil {
		r.environment = append(r.environment, "TF_PLUGIN_CACHE_DIR="+dir)
		return
	}

	// The cache folder has the layout of a filesystem mirror.
	r.write("terraform.rc", fmt.Sprintf(
		"provider_installation {\n  filesystem_mirror {\n    path    = %q\n    include = [%q]\n  }\n  direct {\n    exclude = [%q]\n  }\n}\n",
		dir, drfaust92Address, drfaust92Address,
	))
	r.environment = append(r.environment, "TF_CLI_CONFIG_FILE="+filepath.Join(r.dir, "terraform.rc"))
}

// pluginCacheInits lets one terraform init at a time use the plugin cache, which Terraform does not
// guard against two at once.
var pluginCacheInits sync.Mutex //nolint:gochecknoglobals // the one lock of the one cache

// init runs terraform init, one at a time across the package's tests.
func (r *terraformRun) init() {
	r.t.Helper()

	pluginCacheInits.Lock()
	defer pluginCacheInits.Unlock()
	r.terraform("init", "-input=false")
}

// planFile is the plan plannedChanges writes and migrate's apply takes.
const planFile = "migration.plan"

// plannedChange is a resource change that a plan holds and that is not a no-op.
type plannedChange struct {
	// address is the resource's address.
	address string
	// actions are what Terraform plans to do with it.
	actions tfjson.Actions
	// attributes name the attributes whose value it changes.
	attributes []string
}

// plannedChanges plans with arguments and returns each resource change that is not a no-op.
func (r *terraformRun) plannedChanges(arguments ...string) []plannedChange {
	r.t.Helper()

	r.terraform(append([]string{"plan", "-input=false", "-out=" + planFile}, arguments...)...)

	var plan tfjson.Plan
	require.NoError(r.t, json.Unmarshal([]byte(r.terraform("show", "-json", planFile)), &plan))

	var changes []plannedChange
	for _, change := range plan.ResourceChanges {
		if !change.Change.Actions.NoOp() {
			changes = append(changes, plannedChange{
				address:    change.Address,
				actions:    change.Change.Actions,
				attributes: changedAttributes(change.Change),
			})
		}
	}

	return changes
}

// changedAttributes names the attributes whose value change replaces, never the values.
func changedAttributes(change *tfjson.Change) []string {
	before, _ := change.Before.(map[string]any)
	after, _ := change.After.(map[string]any)

	var names []string
	for name, value := range after {
		if !reflect.DeepEqual(before[name], value) {
			names = append(names, name)
		}
	}
	for name := range before {
		if _, found := after[name]; !found {
			names = append(names, name)
		}
	}
	slices.Sort(names)

	return names
}

// stateEntries returns the state's resources: their address, provider and schema version.
func (r *terraformRun) stateEntries() []string {
	r.t.Helper()

	var state struct {
		Resources []struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Provider  string `json:"provider"`
			Instances []struct {
				SchemaVersion int `json:"schema_version"`
			} `json:"instances"`
		} `json:"resources"`
	}
	require.NoError(r.t, json.Unmarshal([]byte(r.terraform("state", "pull")), &state))

	var entries []string
	for _, resource := range state.Resources {
		for _, instance := range resource.Instances {
			entries = append(entries, fmt.Sprintf("%s.%s %s %d", resource.Type, resource.Name, resource.Provider, instance.SchemaVersion))
		}
	}

	return entries
}

// migrate takes the run's state of DrFaust92's resources through route, with ours configured as
// resources and planned with no change: a migration that loses an identifying attribute plans to
// create the object again, and one that loses another plans to change it. It applies the plan, which
// writes the converted entries, and checks each is ours at schema version 1.
func (r *terraformRun) migrate(route route, release, providerBlock string, resources []migrated) {
	r.t.Helper()

	r.write("main.tf", ourConfiguration(route, release, resources)+providerBlock)
	r.init()
	if route == replaceProvider {
		r.terraform("state", "replace-provider", "-auto-approve", drfaust92Address, ourAddress)
	}

	// Without a refresh the plan sees only what the conversion wrote. Terraform still plans an update
	// there, to record our schema's sensitive attributes, which changes no value.
	for _, change := range r.plannedChanges("-refresh=false") {
		require.Empty(r.t, change.attributes, "the %s should convert every attribute of %s", route, change.address)
	}
	require.Empty(r.t, r.plannedChanges(), "the %s should plan no change", route)

	// The apply takes the plan of the last plannedChanges, made with the refresh.
	r.terraform("apply", "-input=false", planFile)
	for _, entry := range r.stateEntries() {
		require.Contains(r.t, entry, fmt.Sprintf(`provider["%s"] 1`, ourAddress), "the state entry after the %s", route)
	}
}

// migrated is one resource of a migration test.
type migrated struct {
	// resourceType is our type.
	resourceType string
	// drfaust92Type is DrFaust92's type where it differs, such as bitbucket_deployment.
	drfaust92Type string
	// name is the resource's name in DrFaust92's configuration.
	name string
	// arguments are our arguments, one a line, such as `key = "TOKEN"`.
	arguments []string
}

// ourConfiguration returns the configuration with our provider: each resource at the address it had,
// or with a moved block to a new one, ours_ and its name; a renamed type moves with a moved block on
// every route. It pins DrFaust92's provider at release, which init installs for the state, as it would
// otherwise take DrFaust92's latest.
func ourConfiguration(route route, release string, resources []migrated) string {
	configuration := terraformBlock(ourProvider(), requiredProvider{name: "drfaust92", source: drfaust92Source, version: release})
	for _, resource := range resources {
		from, name := cmp.Or(resource.drfaust92Type, resource.resourceType), resource.name
		if route == movedBlock {
			name = "ours_" + resource.name
		}
		if route == movedBlock || from != resource.resourceType {
			configuration += fmt.Sprintf("\nmoved {\n  from = %s.%s\n  to   = %s.%s\n}\n", from, resource.name, resource.resourceType, name)
		}

		configuration += fmt.Sprintf("\nresource %q %q {\n  %s\n}\n", resource.resourceType, name, strings.Join(resource.arguments, "\n  "))
	}

	return configuration
}
