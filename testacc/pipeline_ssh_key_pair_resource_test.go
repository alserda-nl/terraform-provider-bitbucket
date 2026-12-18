package testacc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// keyPairAddress is the test pair's address in the configuration.
const keyPairAddress = "bitbucket_pipeline_ssh_key_pair.test"

func TestPipelineSSHKeyPair_IsCreatedImportedUpdatedAndDeleted(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-pair-life"
	first, second := fakebitbucket.NewSSHKeyPair(), fakebitbucket.NewSSHKeyPair()
	configured := fmt.Sprintf("%s pipelines\n", second.PublicKey)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// Left out, the public key is derived from the private key.
				Config: b.keyPairConfig(p, slug, privateKeyArgument(first.PrivateKey)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(keyPairAddress, "public_key", first.PublicKey),
					b.keyPairHolds(slug, first.PublicKey),
					b.keyPairSent(first),
				),
			},
			{
				Config:                               b.keyPairConfig(p, slug, privateKeyArgument(first.PrivateKey)),
				ResourceName:                         keyPairAddress,
				ImportState:                          true,
				ImportStateId:                        fmt.Sprintf("%s/%s", b.workspace, slug),
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "repository",
				ImportStateVerifyIgnore:              []string{"private_key"},
			},
			{
				// Given, the public key is sent and kept as written, its comment and line end included.
				Config: b.keyPairConfig(p, slug, privateKeyArgument(second.PrivateKey), fmt.Sprintf("public_key = %q", configured)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(keyPairAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(keyPairAddress, "public_key", configured),
					b.keyPairHolds(slug, configured),
				),
			},
		},
	})
}

func TestPipelineSSHKeyPair_DerivesThePublicKeyOfAKeyKnownOnlyAtApply(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-pair-later"
	pair := fakebitbucket.NewSSHKeyPair()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// terraform_data's output is unknown until its create, so the public key waits for the apply.
				Config: fmt.Sprintf("resource \"terraform_data\" \"key\" {\n  input = %q\n}\n", pair.PrivateKey) +
					b.keyPairConfig(p, slug, "private_key = terraform_data.key.output"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectUnknownValue(keyPairAddress, tfjsonpath.New("public_key"))},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(keyPairAddress, "public_key", pair.PublicKey),
					b.keyPairHolds(slug, pair.PublicKey),
				),
			},
		},
	})
}

func TestPipelineSSHKeyPair_RefusesARepositoryThatHasAPair(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-pair-taken"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.keyPairRepositoryConfig(p, slug),
			},
			{
				PreConfig: func() { b.putKeyPairOutside(t, slug, fakebitbucket.NewSSHKeyPair()) },
				Config:    b.keyPairConfig(p, slug, privateKeyArgument(fakebitbucket.NewSSHKeyPair().PrivateKey)),
				ExpectError: regexp.MustCompile(fmt.Sprintf(
					`(?s)Bitbucket already has the SSH key pair of %[1]s.*terraform import\s+'bitbucket_pipeline_ssh_key_pair.<name>'\s+'%[1]s'`,
					regexp.QuoteMeta(fmt.Sprintf("%s/%s", b.workspace, slug)),
				)),
			},
		},
	})
}

func TestPipelineSSHKeyPair_SendsItsPairAgainOverOneSetOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-pair-replaced"
	pair := fakebitbucket.NewSSHKeyPair()
	config := b.keyPairConfig(p, slug, privateKeyArgument(pair.PrivateKey))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() { b.putKeyPairOutside(t, slug, fakebitbucket.NewSSHKeyPair()) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(keyPairAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.keyPairHolds(slug, pair.PublicKey),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Pipelines.DeleteSSHKeyPair(t.Context(), b.workspace, slug))
					b.untilKeyPairGone(t, slug)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(keyPairAddress, plancheck.ResourceActionCreate)},
				},
				Check: b.keyPairHolds(slug, pair.PublicKey),
			},
		},
	})
}

func TestPipelineSSHKeyPair_SendsAKeyWithAPassphraseWithItsPublicKey(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-pair-passphrase"
	privateKey, publicKey := passphraseKey(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.keyPairConfig(p, slug, privateKeyArgument(privateKey), fmt.Sprintf("public_key = %q", publicKey)),
				Check:  b.keyPairHolds(slug, publicKey),
			},
		},
	})
}

func TestPipelineSSHKeyPair_SendsAWriteOnlyKeyWithTheCreateAndAVersionChange(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-pair-write-only"
	keys := &testKeys{}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: withTestKeys(factories(t), keys),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{
				Config: b.writeOnlyKeyPairConfig(p, slug, 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectUnknownValue(keyPairAddress, tfjsonpath.New("public_key"))},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(keyPairAddress, "private_key"),
					resource.TestCheckNoResourceAttr(keyPairAddress, "private_key_wo"),
					b.keyPairOfTheApply(t, slug, keys),
				),
			},
			{
				// The ephemeral key differs at every run, and a plan that keeps the version sends none of them.
				Config: b.writeOnlyKeyPairConfig(p, slug, 1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: b.writeOnlyKeyPairConfig(p, slug, 2),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(keyPairAddress, plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue(keyPairAddress, tfjsonpath.New("public_key")),
					},
				},
				Check: b.keyPairOfTheApply(t, slug, keys),
			},
		},
	})
}

func TestPipelineSSHKeyPair_ChecksAWriteOnlyKeyAgainstItsPublicKeyAtApply(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	slug := "tfacc-pair-checked"
	planned, applied := fakebitbucket.NewSSHKeyPair(), fakebitbucket.NewSSHKeyPair()
	keys := &testKeys{queued: []models.PipelineSSHKeyPairRequest{planned, applied}}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: withTestKeys(factories(t), keys),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{
				// The plan's key belongs to the public key, and the apply's, which the check reads again, does not.
				Config:      b.writeOnlyKeyPairConfig(p, slug, 1, fmt.Sprintf("public_key = %q", planned.PublicKey)),
				ExpectError: regexp.MustCompile(`(?s)Error running apply:.*The public key does not belong to the private key`),
			},
			{
				// Nothing reached Bitbucket.
				Config: b.keyPairRepositoryConfig(p, slug),
				Check:  b.keyPairMissing(slug),
			},
		},
	})
}

func TestPipelineSSHKeyPair_RefusesAtPlanTimeWhatItCannotSend(t *testing.T) {
	t.Parallel()
	privateKey, _ := passphraseKey(t)
	pair := fakebitbucket.NewSSHKeyPair()

	cases := []struct {
		name          string
		arguments     []string
		expectedError string
	}{
		{
			name:          "a key with a passphrase without its public key",
			arguments:     []string{privateKeyArgument(privateKey)},
			expectedError: `The private key has a passphrase, which the provider does not take: set\s+public_key.`,
		},
		{
			name:          "another key's public key",
			arguments:     []string{privateKeyArgument(pair.PrivateKey), fmt.Sprintf("public_key = %q", fakebitbucket.NewSSHKeyPair().PublicKey)},
			expectedError: `The public key does not belong to the private key`,
		},
		{
			name:          "both kinds of private key",
			arguments:     []string{privateKeyArgument(pair.PrivateKey), `private_key_wo = "a"`, "private_key_wo_version = 1"},
			expectedError: `(?s)Invalid Attribute Combination.*Exactly one of these attributes must be configured:\s+\[private_key,private_key_wo\]`,
		},
		{
			name:          "no private key",
			arguments:     []string{fmt.Sprintf("public_key = %q", pair.PublicKey)},
			expectedError: `(?s)Missing Attribute Configuration.*Exactly one of these attributes must be configured:\s+\[private_key,private_key_wo\]`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)
			p := b.parents(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
				Steps: []resource.TestStep{
					{
						Config:      b.repositoryResource(p, "bitbucket_pipeline_ssh_key_pair", testCase.arguments...),
						PlanOnly:    true,
						ExpectError: regexp.MustCompile(testCase.expectedError),
					},
				},
			})
		})
	}
}

// privateKeyArgument is the private_key argument for key.
func privateKeyArgument(key string) string {
	return fmt.Sprintf("private_key = %q", key)
}

// passphraseKey returns a new private key with a passphrase, in OpenSSH's form, and its public key.
func passphraseKey(t *testing.T) (string, string) {
	t.Helper()

	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("passphrase"))
	require.NoError(t, err)
	publicKey, err := ssh.NewPublicKey(public)
	require.NoError(t, err)

	return string(pem.EncodeToMemory(block)), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(publicKey)))
}

// keyPairRepositoryConfig is a repository of the test's own, named slug, as a repository holds one pair.
func (b *backend) keyPairRepositoryConfig(p parents, slug string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) +
		resourceBlock("bitbucket_repository",
			fmt.Sprintf("workspace = %q", b.workspace),
			fmt.Sprintf("project_key = %q", p.projectKey),
			fmt.Sprintf("name = %q", slug),
		)
}

// keyPairConfig is the repository named slug with the test pair of arguments.
func (b *backend) keyPairConfig(p parents, slug string, arguments ...string) string {
	return b.keyPairRepositoryConfig(p, slug) +
		resourceBlock("bitbucket_pipeline_ssh_key_pair", slices.Concat([]string{
			fmt.Sprintf("workspace = %q", b.workspace),
			"repository = bitbucket_repository.test.slug",
		}, arguments)...)
}

// writeOnlyKeyPairConfig is the test pair with a private key testkey_pair gives at every run.
func (b *backend) writeOnlyKeyPairConfig(p parents, slug string, version int, arguments ...string) string {
	return b.keyPairConfig(p, slug, slices.Concat([]string{
		"private_key_wo = ephemeral.testkey_pair.test.private_key",
		fmt.Sprintf("private_key_wo_version = %d", version),
	}, arguments)...) + "ephemeral \"testkey_pair\" \"test\" {}\n"
}

// keyPairHolds checks that Bitbucket answers publicKey for the pair of the repository named slug.
func (b *backend) keyPairHolds(slug, publicKey string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		held, err := b.client.Pipelines.GetSSHKeyPair(ctx, b.workspace, slug)
		if err != nil {
			return err
		}

		return expect(held.PublicKey == publicKey, fmt.Sprintf("the public key %q, not %q", publicKey, held.PublicKey))
	})
}

// keyPairMissing checks that the repository named slug has no pair.
func (b *backend) keyPairMissing(slug string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		_, err := b.client.Pipelines.GetSSHKeyPair(ctx, b.workspace, slug)
		if errors.Is(err, client.ErrNotFound) {
			return nil
		}

		return errors.Join(err, errors.New("the repository has a key pair"))
	})
}

// keyPairSent checks the pair the last put sent, as the fake recorded it; against the test workspace,
// which records nothing, it checks nothing.
func (b *backend) keyPairSent(pair models.PipelineSSHKeyPairRequest) resource.TestCheckFunc {
	return lastSent(b, http.MethodPut, func(sent models.PipelineSSHKeyPairRequest) error {
		return expect(sent == pair, "the pair sent")
	})
}

// keyPairOfTheApply checks that state and Bitbucket hold the public key of the pair testkey_pair gave
// last, at apply, which differs from the one it gave the plan before.
func (b *backend) keyPairOfTheApply(t *testing.T, slug string, keys *testKeys) resource.TestCheckFunc {
	t.Helper()

	return func(state *terraform.State) error {
		given := keys.given()
		if len(given) < 2 {
			return fmt.Errorf("testkey_pair opened %d times, not for the plan and the apply", len(given))
		}

		applied := given[len(given)-1]
		return errors.Join(
			expect(applied.PublicKey != given[len(given)-2].PublicKey, "a new key at every open"),
			resource.TestCheckResourceAttr(keyPairAddress, "public_key", applied.PublicKey)(state),
			b.keyPairHolds(slug, applied.PublicKey)(state),
			b.keyPairSent(applied)(state),
		)
	}
}

// putKeyPairOutside gives the repository named slug the pair outside Terraform, and waits until
// Bitbucket answers it.
func (b *backend) putKeyPairOutside(t *testing.T, slug string, pair models.PipelineSSHKeyPairRequest) {
	t.Helper()

	_, err := b.client.Pipelines.PutSSHKeyPair(t.Context(), b.workspace, slug, pair)
	require.NoError(t, err)
	untilShown(t, func(ctx context.Context) error {
		held, err := b.client.Pipelines.GetSSHKeyPair(ctx, b.workspace, slug)
		if err != nil {
			return err
		}
		if held.PublicKey != pair.PublicKey {
			return fmt.Errorf("%w: the repository does not answer the new pair yet", client.ErrNotFound)
		}

		return nil
	})
}

// untilKeyPairGone waits until the repository named slug answers that it has no pair.
func (b *backend) untilKeyPairGone(t *testing.T, slug string) {
	t.Helper()

	require.NoError(t, b.keyPairMissing(slug)(nil))
}
