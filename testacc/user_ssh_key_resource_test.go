package testacc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/require"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// userSSHKeyAddress is the test SSH key's address in the configuration.
const userSSHKeyAddress = "bitbucket_user_ssh_key.test"

func TestUserSSHKey_IsAddedImportedRelabelledAndReplaced(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	user := b.loginAccount(t)
	key, replacement, label := fakebitbucket.NewEd25519Key(), fakebitbucket.NewEd25519Key(), testBranch(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.sshKeysGone(user, key, replacement),
		Steps: []resource.TestStep{
			{
				Config: b.userSSHKeyConfig(user, key+" laptop@example.com", fmt.Sprintf("label = %q", label)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(userSSHKeyAddress, "key", key+" laptop@example.com"),
					resource.TestCheckResourceAttr(userSSHKeyAddress, "comment", "laptop@example.com"),
					resource.TestCheckNoResourceAttr(userSSHKeyAddress, "expires_on"),
					resource.TestCheckResourceAttrSet(userSSHKeyAddress, "fingerprint"),
					resource.TestCheckResourceAttrSet(userSSHKeyAddress, "uuid"),
					b.sshKeyHolds(t, user, func(held *models.SSHKey) error {
						return errors.Join(
							expect(held.Key == key, "the key without its comment"),
							expect(held.Comment == "laptop@example.com", "the key's comment apart"),
							expect(held.Label == label, fmt.Sprintf("the label %s, not %s", label, held.Label)),
							expect(held.ExpiresOn == nil, "no expiry"),
						)
					}),
				),
			},
			{
				// Bitbucket answers the key without its comment.
				Config:                               b.userSSHKeyConfig(user, key+" laptop@example.com", fmt.Sprintf("label = %q", label)),
				ResourceName:                         userSSHKeyAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "uuid",
				ImportStateVerifyIgnore:              []string{"key"},
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return user + "/" + state.RootModule().Resources[userSSHKeyAddress].Primary.Attributes["uuid"], nil
				},
			},
			{
				// A new comment alone changes nothing in Bitbucket, which keeps the one the key was added with.
				Config: b.userSSHKeyConfig(user, key+" ci@example.com", fmt.Sprintf("label = %q", label)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(userSSHKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(userSSHKeyAddress, "key", key+" ci@example.com"),
					resource.TestCheckResourceAttr(userSSHKeyAddress, "comment", "laptop@example.com"),
				),
			},
			{
				// A new label changes the key in place, and Bitbucket empties its comment.
				Config: b.userSSHKeyConfig(user, key+" ci@example.com", fmt.Sprintf("label = %q", label+"-new")),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(userSSHKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(userSSHKeyAddress, "comment", ""),
					b.sshKeyHolds(t, user, func(held *models.SSHKey) error {
						return expect(held.Label == label+"-new" && held.Comment == "", "the new label without a comment")
					}),
				),
			},
			{
				// A label left out empties Bitbucket's.
				Config: b.userSSHKeyConfig(user, key+" ci@example.com"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(userSSHKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(userSSHKeyAddress, "label"),
					b.sshKeyHolds(t, user, func(held *models.SSHKey) error {
						return expect(held.Label == "", "no label")
					}),
				),
			},
			{
				// A new key makes a new SSH key, as Bitbucket refuses a change of one.
				Config: b.userSSHKeyConfig(user, replacement, fmt.Sprintf("label = %q", label)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(userSSHKeyAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: b.sshKeyHolds(t, user, func(held *models.SSHKey) error {
					return expect(held.Key == replacement && held.Label == label, "the new key with its label")
				}),
			},
		},
	})
}

func TestUserSSHKey_KeepsTheExpiryAsConfiguredWhileItNamesTheSameTime(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	user := b.loginAccount(t)
	key, label := fakebitbucket.NewEd25519Key(), testBranch(t)
	withLabel := fmt.Sprintf("label = %q", label)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.sshKeysGone(user, key),
		Steps: []resource.TestStep{
			{
				// Bitbucket answers the time in UTC, a day later here; the state keeps the configured text.
				Config: b.userSSHKeyConfig(user, key, withLabel, `expires_on = "2099-01-31T23:59:59.789-05:00"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(userSSHKeyAddress, "expires_on", "2099-01-31T23:59:59.789-05:00"),
					b.sshKeyHolds(t, user, func(held *models.SSHKey) error {
						expiry := time.Date(2099, 2, 1, 4, 59, 59, 789000000, time.UTC)
						return expect(held.ExpiresOn != nil && held.ExpiresOn.Equal(expiry), "the expiry 2099-02-01T04:59:59.789Z")
					}),
				),
			},
			{
				// The same time written otherwise changes nothing in Bitbucket.
				Config: b.userSSHKeyConfig(user, key, withLabel, `expires_on = "2099-02-01T04:59:59.789Z"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(userSSHKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr(userSSHKeyAddress, "expires_on", "2099-02-01T04:59:59.789Z"),
			},
			{
				// Left out, the expiry stays as Bitbucket has it.
				Config: b.userSSHKeyConfig(user, key, withLabel),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// Another time makes a new key, as Bitbucket changes no expiry; a date means its midnight UTC.
				Config: b.userSSHKeyConfig(user, key, withLabel, `expires_on = "2099-03-01"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(userSSHKeyAddress, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: b.sshKeyHolds(t, user, func(held *models.SSHKey) error {
					expiry := time.Date(2099, 3, 1, 0, 0, 0, 0, time.UTC)
					return expect(held.ExpiresOn != nil && held.ExpiresOn.Equal(expiry), "the expiry 2099-03-01T00:00:00Z")
				}),
			},
		},
	})
}

func TestUserSSHKey_RefusesAtPlanTimeWhatBitbucketRefuses(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	user := b.loginAccount(t)
	key := fakebitbucket.NewEd25519Key()

	cases := []struct {
		name     string
		config   string
		expected string
	}{
		{
			name:     "an account named by its account ID",
			config:   b.userSSHKeyConfig("557058:00000000-0000-4000-8000-000000000001", key),
			expected: "must be an account's UUID in braces",
		},
		{
			name:     "an RSA key under 2048 bits",
			config:   b.userSSHKeyConfig(user, fakebitbucket.NewRSAKey(1024)),
			expected: "is an RSA key of 1024 bits; Bitbucket takes an RSA key of at least 2048 bits.",
		},
		{
			name:     "an expiry in the past",
			config:   b.userSSHKeyConfig(user, key, `expires_on = "2026-01-01"`),
			expected: "which has passed; Bitbucket refuses a key whose expiry lies in the past.",
		},
		{
			name:     "an expiry finer than a microsecond",
			config:   b.userSSHKeyConfig(user, key, `expires_on = "2099-01-01T00:00:00.1234567Z"`),
			expected: "takes at most six digits after the second.",
		},
		{
			name:     "an expiry that is no time",
			config:   b.userSSHKeyConfig(user, key, `expires_on = "next year"`),
			expected: "it must be an RFC 3339 date and time, with at most six digits after the second, or a date.",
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

func TestUserSSHKey_RefusesAtPlanTimeToBeAddedByAnOAuthConsumer(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	user := b.loginAccount(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:   b.asConsumer().userSSHKeyConfig(user, fakebitbucket.NewEd25519Key()),
				PlanOnly: true,
				ExpectError: consumerRefusal(
					"Cannot add an SSH key with an OAuth consumer",
					"Set the resource's provider to a provider block that logs in with an API token",
				),
			},
		},
	})
}

func TestUserSSHKey_IsAddedWithoutALabel(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	user := b.loginAccount(t)
	key := fakebitbucket.NewEd25519Key()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.sshKeysGone(user, key),
		Steps: []resource.TestStep{
			{
				Config: b.userSSHKeyConfig(user, key),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(userSSHKeyAddress, "label"),
					resource.TestCheckResourceAttr(userSSHKeyAddress, "comment", ""),
					b.sshKeyHolds(t, user, func(held *models.SSHKey) error {
						return expect(held.Key == key && held.Label == "" && held.Comment == "", "the key without a label or comment")
					}),
				),
			},
		},
	})
}

func TestUserSSHKey_ShowsAKeyChangedOrDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	user := b.loginAccount(t)
	key, label := fakebitbucket.NewEd25519Key(), testBranch(t)
	config := b.userSSHKeyConfig(user, key, fmt.Sprintf("label = %q", label))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		CheckDestroy:             b.sshKeysGone(user, key),
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					_, err := b.client.SSH.UpdateKey(t.Context(), user, b.sshKeyUUID(t, user, key), models.SSHKeyUpdate{Label: "outside"})
					require.NoError(t, err)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(userSSHKeyAddress, plancheck.ResourceActionUpdate)},
				},
				Check: b.sshKeyHolds(t, user, func(held *models.SSHKey) error {
					return expect(held.Label == label, fmt.Sprintf("the label %s again", label))
				}),
			},
			{
				PreConfig: func() {
					require.NoError(t, b.client.SSH.DeleteKey(t.Context(), user, b.sshKeyUUID(t, user, key)))
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(userSSHKeyAddress, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestUserSSHKey_NamesTheImportIDOfAKeyTheAccountHas(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	user := b.loginAccount(t)
	key := fakebitbucket.NewEd25519Key()
	uuid := b.addSSHKeyOutside(t, user, key+" laptop")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				// Bitbucket compares the key without its comment.
				Config: b.userSSHKeyConfig(user, key+" ci", fmt.Sprintf("label = %q", testBranch(t))),
				ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)already has the SSH key.*terraform\s+import\s+'bitbucket_user_ssh_key.<name>'\s+'%s'`,
					regexp.QuoteMeta(user+"/"+uuid))),
			},
		},
	})
}

func TestUserSSHKey_PassesOnBitbucketsRefusalOfADeployKeysKey(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	p := b.parents(t)
	key := fakebitbucket.NewEd25519Key()
	b.addDeployKeyOutside(t, p, key)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config:      b.userSSHKeyConfig(b.loginAccount(t), key, fmt.Sprintf("label = %q", testBranch(t))),
				ExpectError: wrappedMessage("SSH keys must be unique and deleted keys may take up to 30 days to be removed."),
			},
		},
	})
}

// userSSHKeyConfig is a provider block that reads again at once against the fake, and the test SSH key
// of user, with arguments after the two.
func (b *backend) userSSHKeyConfig(user, key string, arguments ...string) string {
	return b.providerBlock(noWaitsAgainstTheFake(b)...) + resourceBlock("bitbucket_user_ssh_key", slices.Concat([]string{
		fmt.Sprintf("user = %q", user),
		fmt.Sprintf("key = %q", key),
	}, arguments)...)
}

// sshKeyHolds checks the SSH key Bitbucket holds at the state's uuid.
func (b *backend) sshKeyHolds(t *testing.T, user string, check func(*models.SSHKey) error) resource.TestCheckFunc {
	t.Helper()

	return func(state *terraform.State) error {
		uuid := state.RootModule().Resources[userSSHKeyAddress].Primary.Attributes["uuid"]

		return eventually(func(ctx context.Context) error {
			held, err := b.client.SSH.GetKey(ctx, user, uuid)
			if err != nil {
				return err
			}

			return check(held)
		})(state)
	}
}

// sshKeysGone checks that the account holds none of keys, each a type and base64.
func (b *backend) sshKeysGone(user string, keys ...string) resource.TestCheckFunc {
	return eventually(func(ctx context.Context) error {
		held, err := b.client.SSH.ListKeys(ctx, user)
		if err != nil {
			return err
		}

		if slices.ContainsFunc(held, func(key models.SSHKey) bool { return slices.Contains(keys, key.Key) }) {
			return errors.New("an SSH key is still there")
		}

		return nil
	})
}

// sshKeyUUID returns the UUID of the account's SSH key of key's type and base64, waiting while its list
// leaves it out.
func (b *backend) sshKeyUUID(t *testing.T, user, key string) string {
	t.Helper()

	var uuid string
	untilShown(t, func(ctx context.Context) error {
		held, err := b.client.SSH.ListKeys(ctx, user)
		if err != nil {
			return err
		}

		index := slices.IndexFunc(held, func(listed models.SSHKey) bool { return strings.HasPrefix(key, listed.Key) })
		if index < 0 {
			return errors.New("the SSH key is not listed yet")
		}

		uuid = held[index].UUID
		return nil
	})

	return uuid
}

// addSSHKeyOutside adds key to user's account outside Terraform, waits until it shows and deletes it
// after the test, and returns its UUID.
func (b *backend) addSSHKeyOutside(t *testing.T, user, key string) string {
	t.Helper()

	added, err := b.client.SSH.CreateKey(t.Context(), user, models.SSHKeyRequest{Key: key, Label: testBranch(t)})
	require.NoError(t, err)
	t.Cleanup(func() {
		err := b.client.SSH.DeleteKey(context.Background(), user, added.UUID)
		if err != nil && !errors.Is(err, client.ErrNotFound) {
			t.Errorf("removing SSH key %s: %v", added.UUID, err)
		}
	})
	untilShown(t, func(ctx context.Context) error {
		_, err := b.client.SSH.GetKey(ctx, user, added.UUID)
		return err
	})

	return added.UUID
}
