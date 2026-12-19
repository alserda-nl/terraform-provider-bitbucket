package testacc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
)

func TestKnownHostSSHKey_MoveFromDrFaust92WithNothingPlanned(t *testing.T) {
	t.Parallel()

	for _, release := range drfaust92Releases() {
		t.Run(release.version, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			slug := "tfacc-hostkeys-" + strings.ReplaceAll(release.version, ".", "-")
			user := b.loginAccount(t)
			state := b.drfaust92HostKeysState(t, release, slug, user)
			moved := movedHostKeysOf(t, state, release.sshKey)

			var last *terraformRun
			var lastRoute route
			for _, route := range routes() {
				last, lastRoute = newTerraformRun(t), route
				last.installDrFaust92(release.version)
				last.write("terraform.tfstate", state)
				last.migrate(route, release.version, b.providerBlock(), moved.ours(b.workspace, slug, user, movedHostname, movedSSHKeyLabel))
			}

			// The moved state takes a change of each object in place: a new hostname, and a new label.
			changed := moved.ours(b.workspace, slug, user, "new."+movedHostname, movedSSHKeyLabel+"-new")
			last.write("main.tf", ourConfiguration(lastRoute, release.version, changed)+b.providerBlock())
			last.terraform("apply", "-auto-approve", "-input=false")
			require.Empty(t, last.plannedChanges(), "the moved state should take a change")
			last.terraform("destroy", "-auto-approve", "-input=false")
		})
	}
}

// The known host's hostname and the SSH key's label and comment in the migration test.
const (
	movedHostname    = "git.example.com"
	movedSSHKeyLabel = "tfacc-moved"
	movedSSHComment  = "moved@example.com"
)

// movedHostKeys are the keys of DrFaust92's state, which our configuration names as they are there.
type movedHostKeys struct {
	// hostKey is the known host's key: a base64 alone.
	hostKey string
	// sshKey is the SSH key as DrFaust92 keeps it, empty when the state holds none.
	sshKey string
}

// movedHostKeysOf returns the keys of DrFaust92's state, which holds an SSH key when withSSHKey says so.
func movedHostKeysOf(t *testing.T, state string, withSSHKey bool) movedHostKeys {
	t.Helper()

	var moved movedHostKeys
	publicKey := stateBlock(t, stateAttributes(t, state, "bitbucket_pipeline_ssh_known_host"), "public_key")
	moved.hostKey, _ = publicKey["key"].(string)
	if withSSHKey {
		moved.sshKey, _ = stateAttributes(t, state, "bitbucket_ssh_key")["key"].(string)
	}

	return moved
}

// ours are the known host and the SSH key, if any, in our arguments, named as DrFaust92's configuration
// names them.
func (m movedHostKeys) ours(workspace, slug, user, hostname, label string) []migrated {
	host := migrated{
		resourceType: "bitbucket_pipeline_ssh_known_host",
		name:         "host",
		arguments: []string{
			fmt.Sprintf("workspace  = %q", workspace),
			fmt.Sprintf("repository = %q", slug),
			fmt.Sprintf("hostname   = %q", hostname),
			fmt.Sprintf(`public_key = { key_type = "ssh-ed25519", key = %q }`, m.hostKey),
		},
	}
	if m.sshKey == "" {
		return []migrated{host}
	}

	key := migrated{
		resourceType:  "bitbucket_user_ssh_key",
		drfaust92Type: "bitbucket_ssh_key",
		name:          "key",
		arguments: []string{
			fmt.Sprintf("user  = %q", user),
			fmt.Sprintf("key   = %q", m.sshKey),
			fmt.Sprintf("label = %q", label),
		},
	}

	return []migrated{host, key}
}

// drfaust92HostKeysConfiguration is DrFaust92's configuration of a known host in workspace's repository
// slug and, unless sshKey is empty, an SSH key of user.
func drfaust92HostKeysConfiguration(workspace, release, slug, user, hostKey, sshKey string) string {
	drfaust92 := requiredProvider{
		name:    "bitbucket",
		source:  drfaust92Source,
		version: release,
	}
	configuration := terraformBlock(drfaust92) + fmt.Sprintf(`
provider "bitbucket" {}

resource "bitbucket_pipeline_ssh_known_host" "host" {
  workspace  = %q
  repository = %q
  hostname   = %q

  public_key {
    key_type = "ssh-ed25519"
    key      = %q
  }
}
`, workspace, slug, movedHostname, hostKey)
	if sshKey == "" {
		return configuration
	}

	return configuration + fmt.Sprintf(`
resource "bitbucket_ssh_key" "key" {
  user  = %q
  key   = %q
  label = %q
}
`, user, sshKey, movedSSHKeyLabel)
}

// drfaust92HostKeysState returns DrFaust92's state of a known host in repository slug and an SSH key of
// user: against the test workspace DrFaust92's release from the Registry makes them, envDrFaust92State
// keeping a copy; against the fake the one testdata keeps, with the fake seeded with what it names.
func (b *backend) drfaust92HostKeysState(t *testing.T, release drfaust92Release, slug, user string) string {
	t.Helper()

	if !b.againstTestWorkspace() {
		return b.seededDrFaust92HostKeys(t, release, slug, user)
	}

	var sshKey string
	if release.sshKey {
		sshKey = fmt.Sprintf("%s %s", fakebitbucket.NewEd25519Key(), movedSSHComment)
		t.Cleanup(func() { b.removeSSHKey(t, user, sshKey) })
	}
	t.Cleanup(func() { b.removeBranchesRepository(t, slug) })
	b.makeKeysRepository(t, slug)

	run := newTerraformRun(t)
	run.installDrFaust92(release.version)
	hostKey := keyBase64(fakebitbucket.NewEd25519Key())
	run.write("main.tf", drfaust92HostKeysConfiguration(b.workspace, release.version, slug, user, hostKey, sshKey))

	// DrFaust92's provider logs in with the same API token, as its username and password.
	run.environment = append(run.environment, "BITBUCKET_USERNAME="+os.Getenv("BITBUCKET_EMAIL"), "BITBUCKET_PASSWORD="+os.Getenv("BITBUCKET_API_TOKEN"))
	run.init()
	run.terraform("apply", "-auto-approve", "-input=false")

	state, err := os.ReadFile(filepath.Join(run.dir, "terraform.tfstate"))
	require.NoError(t, err)
	if dir := os.Getenv(envDrFaust92State); dir != "" {
		kept := filepath.Join(dir, fmt.Sprintf("drfaust92-hostkeys-%s.json", release.version))
		require.NoError(t, os.WriteFile(kept, state, 0o600)) //nolint:gosec // the folder the run's own environment names
	}

	return string(state)
}

// removeSSHKey deletes user's SSH key of key's type and base64, if the account holds it.
func (b *backend) removeSSHKey(t *testing.T, user, key string) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	held, err := b.client.SSH.ListKeys(ctx, user)
	if err != nil {
		t.Errorf("listing the SSH keys: %v", err)
		return
	}

	for _, listed := range held {
		if listed.Key != keyTypeAndBase64(key) {
			continue
		}

		if err := b.client.SSH.DeleteKey(ctx, user, listed.UUID); err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing SSH key %s: %v", listed.UUID, err)
		}
	}
}

// seededDrFaust92HostKeys returns the state testdata keeps of release's known host and SSH key, which
// DrFaust92 made in the test workspace, with user, the fake's account, as the key's; and seeds the fake
// with what it names.
func (b *backend) seededDrFaust92HostKeys(t *testing.T, release drfaust92Release, slug, user string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("drfaust92-hostkeys-%s.json", release.version)))
	require.NoError(t, err)
	state := string(data)
	if release.sshKey {
		stated, _ := stateAttributes(t, state, "bitbucket_ssh_key")["user"].(string)
		state = strings.ReplaceAll(state, stated, user)
		b.seedDrFaust92SSHKey(t, state)
	}

	project := b.fake.SeedProject(fakebitbucket.NewProject(fakebitbucket.Project.WithWorkspace(b.seeded), fakebitbucket.Project.WithKey(testProjectKey)))
	repository := b.fake.SeedRepository(fakebitbucket.NewRepository(
		fakebitbucket.Repository.WithWorkspace(b.seeded),
		fakebitbucket.Repository.WithProject(project),
		fakebitbucket.Repository.WithSlug(slug),
	))

	host := stateAttributes(t, state, "bitbucket_pipeline_ssh_known_host")
	publicKey := stateBlock(t, host, "public_key")
	known := fakebitbucket.NewKnownHost()
	known.UUID, _ = host["uuid"].(string)
	known.Hostname, _ = host["hostname"].(string)
	known.PublicKey.KeyType, _ = publicKey["key_type"].(string)
	known.PublicKey.Key, _ = publicKey["key"].(string)
	known.PublicKey.MD5Fingerprint, _ = publicKey["md5_fingerprint"].(string)
	known.PublicKey.SHA256Fingerprint, _ = publicKey["sha256_fingerprint"].(string)
	b.fake.SeedKnownHost(repository, known)

	return state
}

// seedDrFaust92SSHKey seeds the fake with the SSH key DrFaust92's state names.
func (b *backend) seedDrFaust92SSHKey(t *testing.T, state string) {
	t.Helper()

	attributes := stateAttributes(t, state, "bitbucket_ssh_key")
	key := fakebitbucket.NewSSHKey()
	key.UUID, _ = attributes["uuid"].(string)
	stated, _ := attributes["key"].(string)
	key.Key = keyTypeAndBase64(stated)
	key.Fingerprint = sshKeyFingerprint(t, key.Key)
	key.Comment, _ = attributes["comment"].(string)
	key.Label, _ = attributes["label"].(string)
	b.fake.SeedSSHKey(key)
}

// keyTypeAndBase64 returns an OpenSSH public key without its comment, as Bitbucket answers a key.
func keyTypeAndBase64(key string) string {
	return strings.Join(strings.Fields(key)[:2], " ")
}

// sshKeyFingerprint returns an SSH key's fingerprint as Bitbucket answers it: the SHA-256 of the key in
// unpadded base64.
func sshKeyFingerprint(t *testing.T, key string) string {
	t.Helper()

	blob, err := base64.StdEncoding.DecodeString(keyBase64(key))
	require.NoError(t, err)
	sum := sha256.Sum256(blob)

	return base64.RawStdEncoding.EncodeToString(sum[:])
}
