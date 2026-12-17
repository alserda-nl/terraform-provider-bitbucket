package testacc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/go-plugin"
	"github.com/hashicorp/terraform-exec/tfexec"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6/tf6server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/terraform-provider-bitbucket/internal/provider"
)

// Our provider's source in a configuration and its address in a state file.
const (
	ourSource  = "alserda-nl/bitbucket"
	ourAddress = "registry.terraform.io/" + ourSource
)

// cleanupMargin is the time before the test's deadline at which a terraform command is stopped.
const cleanupMargin = time.Minute

// reattachTimeout is how long serving our provider may take to give its reattach configuration.
const reattachTimeout = 10 * time.Second

// requiredProvider is one provider in a configuration's required_providers.
type requiredProvider struct {
	// name is its local name.
	name string
	// source is its source address, such as alserda-nl/bitbucket.
	source string
	// version is its version constraint, empty for none.
	version string
}

// terraformBlock returns a configuration's terraform block, which requires providers.
func terraformBlock(providers ...requiredProvider) string {
	var block strings.Builder
	block.WriteString("terraform {\n  required_providers {\n")
	for _, provider := range providers {
		fmt.Fprintf(&block, "    %s = {\n      source = %q\n", provider.name, provider.source)
		if provider.version != "" {
			fmt.Fprintf(&block, "      version = %q\n", provider.version)
		}
		block.WriteString("    }\n")
	}
	block.WriteString("  }\n}\n")

	return block.String()
}

// ourProvider is our provider under its usual local name.
func ourProvider() requiredProvider {
	return requiredProvider{name: "bitbucket", source: ourSource}
}

// terraformRun runs the terraform binary in a directory of its own, with this process's provider
// attached, as terraform-plugin-testing does, for the steps it has no step for: starting from a state
// file, replace-provider, and a destroy without a refresh.
type terraformRun struct {
	// t is the test.
	t *testing.T
	// dir is the working directory.
	dir string
	// binary is the terraform binary: TF_ACC_TERRAFORM_PATH, or terraform on the PATH.
	binary string
	// environment is the binary's environment, the reattach configuration of our provider included.
	environment []string
}

// newTerraformRun serves our provider in this process until the test ends and returns a run in a new
// directory; DrFaust92's provider, when a configuration names it, comes from the Registry.
func newTerraformRun(t *testing.T) *terraformRun {
	t.Helper()

	binary := os.Getenv("TF_ACC_TERRAFORM_PATH")
	if binary == "" {
		found, err := exec.LookPath("terraform")
		require.NoError(t, err, "a migration test needs the terraform binary, on the PATH or in TF_ACC_TERRAFORM_PATH")
		binary = found
	}

	return &terraformRun{
		t:           t,
		dir:         t.TempDir(),
		binary:      binary,
		environment: append(withoutBitbucket(os.Environ()), "TF_REATTACH_PROVIDERS="+serveProvider(t), "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1"),
	}
}

// withoutBitbucket returns environment without its BITBUCKET_ variables, which neither terraform nor
// a provider it starts needs: ours runs in this process and reads them here.
func withoutBitbucket(environment []string) []string {
	return slices.DeleteFunc(environment, func(variable string) bool {
		return strings.HasPrefix(variable, "BITBUCKET_")
	})
}

// serveProvider serves our provider in this process until the test ends, and returns its reattach
// configuration as TF_REATTACH_PROVIDERS takes it.
func serveProvider(t *testing.T) string {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	configs := make(chan *plugin.ReattachConfig, 1)
	closed := make(chan struct{})
	served := make(chan error, 1)
	go func() {
		serve := func() tfprotov6.ProviderServer {
			return warningsRecorder{
				ProviderServer: providerserver.NewProtocol6(provider.New("test")())(),
				test:           t,
				recorded:       &recordedWarnings{},
			}
		}
		served <- tf6server.Serve(
			ourAddress,
			serve,
			tf6server.WithDebug(ctx, configs, closed),
			tf6server.WithGoPluginLogger(hclog.NewNullLogger()),
			tf6server.WithLoggingSink(t),
		)
	}()
	t.Cleanup(func() {
		cancel()
		<-closed
	})

	var config *plugin.ReattachConfig
	select {
	case config = <-configs:
	case err := <-served:
		t.Fatalf("serving our provider: it stopped before it gave a reattach configuration: %v", err)
	case <-time.After(reattachTimeout):
		t.Fatalf("serving our provider: no reattach configuration within %s", reattachTimeout)
	}

	reattach, err := json.Marshal(tfexec.ReattachInfo{
		ourAddress: {
			Protocol:        string(config.Protocol),
			ProtocolVersion: config.ProtocolVersion,
			Pid:             config.Pid,
			Test:            config.Test,
			Addr:            tfexec.ReattachConfigAddr{Network: config.Addr.Network(), String: config.Addr.String()},
		},
	})
	require.NoError(t, err)

	return string(reattach)
}

// write writes a file into the run's directory.
func (r *terraformRun) write(name, content string) {
	r.t.Helper()

	require.NoError(r.t, os.WriteFile(filepath.Join(r.dir, name), []byte(content), 0o600)) //nolint:gosec // a file name the tests choose, in the run's own folder
}

// terraform runs a terraform command and returns its output, failing the test when it fails or when
// the test's deadline less cleanupMargin comes first, so the cleanups still run.
func (r *terraformRun) terraform(arguments ...string) string {
	r.t.Helper()

	output, err := r.run(arguments...)
	require.NoError(r.t, err, "terraform %s:\n%s", strings.Join(arguments, " "), output)

	return output
}

// terraformFails runs a terraform command that must fail, and returns its output.
func (r *terraformRun) terraformFails(arguments ...string) string {
	r.t.Helper()

	output, err := r.run(arguments...)
	require.Error(r.t, err, "terraform %s should fail:\n%s", strings.Join(arguments, " "), output)

	return output
}

// run runs a terraform command until the test's deadline less cleanupMargin, and returns its output.
func (r *terraformRun) run(arguments ...string) (string, error) {
	ctx := context.Background()
	if deadline, ok := r.t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-cleanupMargin))
		defer cancel()
	}

	command := exec.CommandContext(ctx, r.binary, append(arguments, "-no-color")...) //nolint:gosec // the test's own terraform binary
	command.Dir = r.dir
	command.Env = r.environment
	// Stopped, Terraform gets an interrupt first, on which it ends gracefully and writes its state.
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = 30 * time.Second

	output, err := command.CombinedOutput()

	return string(output), err
}

func TestTerraformRun_LeavesOutBitbucketsVariables(t *testing.T) {
	t.Setenv("BITBUCKET_KEPT_OUT", "x")

	run := newTerraformRun(t)

	for _, variable := range run.environment {
		assert.False(t, strings.HasPrefix(variable, "BITBUCKET_"), "terraform gets %s", strings.SplitN(variable, "=", 2)[0])
	}
}
