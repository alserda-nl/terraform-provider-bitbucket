package testacc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// deployKeyAddress is the test deploy key's address in the configuration.
const deployKeyAddress = "bitbucket_deploy_key.test"

func TestDeployKey_IsAddedImportedAndReplaced(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key, label := fakebitbucket.NewEd25519Key(), testBranch(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.deployKeysGone(p, key),
		Steps: []resource.TestStep{
			{
				Config: b.deployKeyConfig(p, key+" deploy@example.com", fmt.Sprintf("label = %q", label)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(deployKeyAddress, "key", key+" deploy@example.com"),
					resource.TestCheckResourceAttr(deployKeyAddress, "comment", "deploy@example.com"),
					resource.TestCheckResourceAttrSet(deployKeyAddress, "key_id"),
					b.deployKeyHolds(t, p, func(held *models.DeployKey) error {
						return errors.Join(
							expect(held.Key == key, "the key without its comment"),
							expect(held.Comment == "deploy@example.com", "the key's comment apart"),
							expect(held.Label == label, fmt.Sprintf("the label %s, not %s", label, held.Label)),
						)
					}),
				),
			},
			{
				// Bitbucket answers the key without its comment.
				Config:                               b.deployKeyConfig(p, key+" deploy@example.com", fmt.Sprintf("label = %q", label)),
				ResourceName:                         deployKeyAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "key_id",
				ImportStateVerifyIgnore:              []string{"key"},
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return b.workspace + "/" + p.repository + "/" + state.RootModule().Resources[deployKeyAddress].Primary.Attributes["key_id"], nil
				},
			},
			{
				// A new comment alone changes nothing in Bitbucket, which keeps the one the key was added with.
				Config: b.deployKeyConfig(p, key+" ci@example.com", fmt.Sprintf("label = %q", label)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(deployKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(deployKeyAddress, "key", key+" ci@example.com"),
					resource.TestCheckResourceAttr(deployKeyAddress, "comment", "deploy@example.com"),
					b.deployKeyHolds(t, p, func(held *models.DeployKey) error {
						return expect(held.Comment == "deploy@example.com", "the comment the key was added with")
					}),
				),
			},
			{
				// A new label makes a new key, as Bitbucket refuses every change to one.
				Config: b.deployKeyConfig(p, key+" ci@example.com", fmt.Sprintf("label = %q", label+"-new")),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(deployKeyAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: b.deployKeyHolds(t, p, func(held *models.DeployKey) error {
					return expect(held.Label == label+"-new" && held.Comment == "ci@example.com", "the new label and comment")
				}),
			},
		},
	})
}

func TestDeployKey_TakesACommentOnAnImportedKeyInPlace(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key := fakebitbucket.NewEd25519Key()
	id := b.addDeployKeyOutside(t, p, key+" laptop")
	config := b.deployKeyConfig(p, key+" ci@example.com")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.deployKeysGone(p, key),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       deployKeyAddress,
				ImportState:        true,
				ImportStateId:      fmt.Sprintf("%s/%s/%d", b.workspace, p.repository, id),
				ImportStatePersist: true,
			},
			{
				// The import holds the key as Bitbucket answers it, without a comment.
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(deployKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(deployKeyAddress, "key", key+" ci@example.com"),
					resource.TestCheckResourceAttr(deployKeyAddress, "comment", "laptop"),
				),
			},
		},
	})
}

func TestDeployKey_IsAddedWithoutALabel(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key := fakebitbucket.NewEd25519Key()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.deployKeysGone(p, key),
		Steps: []resource.TestStep{
			{
				Config: b.deployKeyConfig(p, key),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(deployKeyAddress, "label"),
					resource.TestCheckResourceAttr(deployKeyAddress, "comment", ""),
					b.deployKeyHolds(t, p, func(held *models.DeployKey) error {
						return expect(held.Key == key && held.Label == "" && held.Comment == "", "the key without a label or comment")
					}),
				),
			},
		},
	})
}

func TestDeployKey_ShowsAKeyDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key := fakebitbucket.NewEd25519Key()
	config := b.deployKeyConfig(p, key, fmt.Sprintf("label = %q", testBranch(t)))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.Deployments.DeleteDeployKey(t.Context(), b.workspace, p.repository, b.deployKeyID(t, p, key)))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(deployKeyAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestDeployKey_NamesTheImportIDOfAKeyTheRepositoryHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key := fakebitbucket.NewEd25519Key()
	id := b.addDeployKeyOutside(t, p, key+" laptop")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// Bitbucket compares the key without its comment.
				Config: b.deployKeyConfig(p, key+" ci", fmt.Sprintf("label = %q", testBranch(t))),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)already has the deploy key.*terraform\s+import\s+'bitbucket_deploy_key.<name>'\s+'%s/%s/%d'`,
					b.workspace, p.repository, id)),
			},
		},
	})
}

func TestDeployKey_RefusesAtPlanTimeAnRSAKeyUnder2048Bits(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.deployKeyConfig(p, fakebitbucket.NewRSAKey(1024)),
				PlanOnly:    true,
				ExpectError: wrappedMessage("is an RSA key of 1024 bits; Bitbucket takes an RSA key of at least 2048 bits."),
			},
		},
	})
}

func TestDeployKey_IsAddedAsAnRSAKeyOf2048Bits(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key := fakebitbucket.NewRSAKey(2048)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.deployKeysGone(p, key),
		Steps: []resource.TestStep{
			{
				Config: b.deployKeyConfig(p, key, fmt.Sprintf("label = %q", testBranch(t))),
				Check: b.deployKeyHolds(t, p, func(held *models.DeployKey) error {
					return expect(held.Key == key, "the RSA key")
				}),
			},
		},
	})
}

func TestDeployKey_PassesOnBitbucketsRefusalOfTextThatIsNotAKey(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.deployKeyConfig(p, "not a key"),
				ExpectError: wrappedMessage("That access key is invalid."),
			},
		},
	})
}

// deployKeyConfig is the test deploy key in the parents' repository.
func (b *backend) deployKeyConfig(p parents, key string, arguments ...string) string {
	return b.repositoryResource(p, "bitbucket_deploy_key", slices.Concat([]string{fmt.Sprintf("key = %q", key)}, arguments)...)
}

// deployKeyHolds checks the deploy key Bitbucket holds at the state's key_id.
func (b *backend) deployKeyHolds(t *testing.T, p parents, check func(*models.DeployKey) error) resource.TestCheckFunc {
	t.Helper()

	return func(state *terraform.State) error {
		id, err := strconv.Atoi(state.RootModule().Resources[deployKeyAddress].Primary.Attributes["key_id"])
		if err != nil {
			return err
		}

		return eventually(func(ctx context.Context) error {
			held, err := b.client.Deployments.GetDeployKey(ctx, b.workspace, p.repository, id)
			if err != nil {
				return err
			}

			return check(held)
		})(state)
	}
}

// deployKeysGone checks that the repository holds no deploy key of key's type and base64.
func (b *backend) deployKeysGone(p parents, key string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		keys, err := b.client.Deployments.ListDeployKeys(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		if slices.ContainsFunc(keys, func(held models.DeployKey) bool { return held.Key == key }) {
			return errors.New("the deploy key is still there")
		}

		return nil
	})
}

// deployKeyID returns the number of the repository's deploy key of key's type and base64, waiting while
// its list leaves it out.
func (b *backend) deployKeyID(t *testing.T, p parents, key string) int {
	t.Helper()

	var id int
	untilShown(t, func(ctx context.Context) error {
		keys, err := b.client.Deployments.ListDeployKeys(ctx, b.workspace, p.repository)
		if err != nil {
			return err
		}

		index := slices.IndexFunc(keys, func(held models.DeployKey) bool { return held.Key == key })
		if index < 0 {
			return errors.New("the deploy key is not listed yet")
		}

		id = keys[index].ID
		return nil
	})

	return id
}

// addDeployKeyOutside adds key to the parents' repository outside Terraform, waits until it shows and
// deletes it after the test, and returns its number.
func (b *backend) addDeployKeyOutside(t *testing.T, p parents, key string) int {
	t.Helper()

	added, err := b.client.Deployments.CreateDeployKey(t.Context(), b.workspace, p.repository, models.DeployKeyRequest{Key: key})
	require.NoError(t, err)
	t.Cleanup(func() {
		err := b.client.Deployments.DeleteDeployKey(context.Background(), b.workspace, p.repository, added.ID)
		if err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing deploy key %d: %v", added.ID, err)
		}
	})
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.Deployments.GetDeployKey(ctx, b.workspace, p.repository, added.ID)
		return err
	})

	return added.ID
}
