package testacc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// knownHostAddress is the test known host's address in the configuration.
const knownHostAddress = "bitbucket_pipeline_ssh_known_host.test"

// bitbucketHostKey is bitbucket.org's ed25519 host key, which Bitbucket refuses under any hostname.
const bitbucketHostKey = "AAAAC3NzaC1lZDI1NTE5AAAAIIazEu89wgQZ4bqs3d63QSMzYVa0MuJ2e2gKTKqu+UUO"

func TestPipelineSSHKnownHost_IsAddedImportedAndChangedInPlace(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	hostname := testHostname(t)
	ed25519Key, rsaKey := keyBase64(fakebitbucket.NewEd25519Key()), keyBase64(fakebitbucket.NewRSAKey(2048))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.knownHostsGone(p, hostname, fmt.Sprintf("[%s]:2222", hostname)),
		Steps: []resource.TestStep{
			{
				Config: b.knownHostConfig(p, hostname, "ssh-ed25519", ed25519Key),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith(knownHostAddress, "public_key.md5_fingerprint", prefixed("md5:")),
					resource.TestCheckResourceAttrWith(knownHostAddress, "public_key.sha256_fingerprint", prefixed("SHA256:")),
					resource.TestCheckResourceAttrSet(knownHostAddress, "uuid"),
					b.knownHostHolds(t, p, func(held *models.PipelineKnownHost) error {
						return errors.Join(
							expect(held.Hostname == hostname, fmt.Sprintf("the hostname %s, not %s", hostname, held.Hostname)),
							expect(held.PublicKey.KeyType == "ssh-ed25519" && held.PublicKey.Key == ed25519Key, "the ed25519 key"),
						)
					}),
				),
			},
			{
				Config:                               b.knownHostConfig(p, hostname, "ssh-ed25519", ed25519Key),
				ResourceName:                         knownHostAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					uuid := state.RootModule().Resources[knownHostAddress].Primary.Attributes["uuid"]
					return fmt.Sprintf("%s/%s/%s", b.workspace, p.repository, uuid), nil
				},
			},
			{
				// A hostname with a port goes as it is, in the brackets of a known_hosts file.
				Config: b.knownHostConfig(p, fmt.Sprintf("[%s]:2222", hostname), "ssh-ed25519", ed25519Key),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(knownHostAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.knownHostHolds(t, p, func(held *models.PipelineKnownHost) error {
					return expect(held.Hostname == fmt.Sprintf("[%s]:2222", hostname), "the hostname with its port")
				}),
			},
			{
				Config: b.knownHostConfig(p, fmt.Sprintf("[%s]:2222", hostname), "ssh-rsa", rsaKey),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(knownHostAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					b.knownHostHolds(t, p, func(held *models.PipelineKnownHost) error {
						return expect(held.PublicKey.KeyType == "ssh-rsa" && held.PublicKey.Key == rsaKey, "the RSA key")
					}),
					b.knownHostFingerprintsAnswered(t, p),
				),
			},
		},
	})
}

func TestPipelineSSHKnownHost_ShowsAHostChangedOrDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	hostname, key := testHostname(t), keyBase64(fakebitbucket.NewEd25519Key())
	config := b.knownHostConfig(p, hostname, "ssh-ed25519", key)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.knownHostsGone(p, hostname, "outside."+hostname),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					uuid := b.knownHostUUID(t, p, hostname)
					_, err := b.client.Pipelines.UpdateKnownHost(t.Context(), b.workspace, p.repository, uuid, models.PipelineKnownHostRequest{
						Hostname:  "outside." + hostname,
						PublicKey: models.PipelineSSHPublicKeyRequest{Key: key, KeyType: "ssh-ed25519"},
					})
					require.NoError(t, err)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(knownHostAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.knownHostHolds(t, p, func(held *models.PipelineKnownHost) error {
					return expect(held.Hostname == hostname, fmt.Sprintf("the hostname %s again", hostname))
				}),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Pipelines.DeleteKnownHost(t.Context(), b.workspace, p.repository, b.knownHostUUID(t, p, hostname)))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(knownHostAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestPipelineSSHKnownHost_RefusesAtPlanTimeWhatBitbucketOrSSHRefuses(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key := keyBase64(fakebitbucket.NewEd25519Key())

	cases := []struct {
		name     string
		config   string
		expected string
	}{
		{
			name:     "bitbucket.org in capitals with a dot at the end",
			config:   b.knownHostConfig(p, "Bitbucket.ORG.", "ssh-ed25519", key),
			expected: "Bitbucket configures bitbucket.org for every pipeline itself",
		},
		{
			name:     "github.com",
			config:   b.knownHostConfig(p, "github.com", "ssh-ed25519", key),
			expected: "Bitbucket configures github.com for every pipeline itself",
		},
		{
			name:     "a key that is not base64",
			config:   b.knownHostConfig(p, testHostname(t), "ssh-ed25519", "ssh-ed25519 "+key),
			expected: "public_key.key is not base64",
		},
		{
			name:     "base64 that holds no key",
			config:   b.knownHostConfig(p, testHostname(t), "ssh-ed25519", "aGVsbG8="),
			expected: "public_key.key holds no SSH public key",
		},
		{
			name:     "a key of another type than key_type",
			config:   b.knownHostConfig(p, testHostname(t), "ssh-rsa", key),
			expected: "public_key.key_type is ssh-rsa, but the key is a ssh-ed25519 key",
		},
	}

	steps := make([]resource.TestStep, len(cases))
	for i, testCase := range cases {
		steps[i] = resource.TestStep{
			Config:      testCase.config,
			PlanOnly:    true,
			ExpectError: wrappedMessage(testCase.expected),
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps:                    steps,
	})
}

func TestPipelineSSHKnownHost_PassesOnBitbucketsRefusalOfItsOwnKey(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.knownHostConfig(p, testHostname(t), "ssh-ed25519", bitbucketHostKey),
				ExpectError: wrappedMessage("SSH for this publicKey is already configured by Bitbucket"),
			},
		},
	})
}

// knownHostConfig is the test known host in the parents' repository.
func (b *backend) knownHostConfig(p parents, hostname, keyType, key string) string {
	return b.repositoryResource(p, "bitbucket_pipeline_ssh_known_host",
		fmt.Sprintf("hostname = %q", hostname),
		fmt.Sprintf("public_key = { key_type = %q, key = %q }", keyType, key),
	)
}

// testHostname returns a hostname no other test of the run uses.
func testHostname(t *testing.T) string {
	t.Helper()

	return fmt.Sprintf("%s.example.com", testBranch(t))
}

// keyBase64 returns an OpenSSH public key's base64, its second word.
func keyBase64(key string) string {
	return strings.Fields(key)[1]
}

// prefixed checks that an attribute starts with prefix.
func prefixed(prefix string) resource.CheckResourceAttrWithFunc {
	return func(value string) error {
		if !strings.HasPrefix(value, prefix) {
			return fmt.Errorf("expected a value that starts with %s, got %s", prefix, value)
		}

		return nil
	}
}

// knownHostHolds checks the known host Bitbucket holds at the state's uuid.
func (b *backend) knownHostHolds(t *testing.T, p parents, check func(*models.PipelineKnownHost) error) resource.TestCheckFunc {
	t.Helper()

	return func(state *terraform.State) error {
		uuid := state.RootModule().Resources[knownHostAddress].Primary.Attributes["uuid"]

		return eventually(func(ctx context.Context) error {
			held, err := b.client.Pipelines.GetKnownHost(ctx, b.workspace, p.repository, uuid)
			if err != nil {
				return err
			}

			return check(held)
		})(state)
	}
}

// knownHostFingerprintsAnswered checks that the state holds the fingerprints Bitbucket answers.
func (b *backend) knownHostFingerprintsAnswered(t *testing.T, p parents) resource.TestCheckFunc {
	t.Helper()

	return func(state *terraform.State) error {
		attributes := state.RootModule().Resources[knownHostAddress].Primary.Attributes

		return b.knownHostHolds(t, p, func(held *models.PipelineKnownHost) error {
			return errors.Join(
				expect(attributes["public_key.md5_fingerprint"] == held.PublicKey.MD5Fingerprint, "the state's MD5 fingerprint"),
				expect(attributes["public_key.sha256_fingerprint"] == held.PublicKey.SHA256Fingerprint, "the state's SHA-256 fingerprint"),
			)
		})(state)
	}
}

// knownHostsGone checks that the parents' repository holds no known host of hostnames.
func (b *backend) knownHostsGone(p parents, hostnames ...string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		held, err := b.client.Pipelines.ListKnownHosts(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		if slices.ContainsFunc(held, func(host models.PipelineKnownHost) bool { return slices.Contains(hostnames, host.Hostname) }) {
			return errors.New("a known host is still there")
		}

		return nil
	})
}

// knownHostUUID returns the UUID of the parents' repository's known host of hostname, waiting while its
// list leaves it out.
func (b *backend) knownHostUUID(t *testing.T, p parents, hostname string) string {
	t.Helper()

	var uuid string
	untilShown(t, func(ctx context.Context) error {
		held, err := b.client.Pipelines.ListKnownHosts(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		index := slices.IndexFunc(held, func(host models.PipelineKnownHost) bool { return host.Hostname == hostname })
		if index < 0 {
			return errors.New("the known host is not listed yet")
		}

		uuid = held[index].UUID
		return nil
	})

	return uuid
}
