package testacc

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// The test data sources' addresses in the configuration.
const (
	currentUserAddress = "data.bitbucket_current_user.test"
	userAddress        = "data.bitbucket_user.test"
)

// unknownUser is a UUID no account has.
const unknownUser = "{11111111-2222-4333-8444-555555555555}"

func TestCurrentUserDataSource_ReadsTheCredentialsAccountWithEveryAddress(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	if b.fake != nil {
		// More addresses than the largest page holds, so the read takes two pages.
		for i := range 100 {
			b.fake.SeedEmail(models.Email{Email: fmt.Sprintf("other-%d@example.com", i), IsConfirmed: i%2 == 0})
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock() + "data \"bitbucket_current_user\" \"test\" {}\n",
				Check:  b.currentUserIsTheCredentialsAccount(),
			},
		},
	})
}

func TestUserDataSource_ReadsTheCredentialsAccountByItsUUID(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock() + "data \"bitbucket_current_user\" \"test\" {}\n\n" +
					"data \"bitbucket_user\" \"test\" {\n  uuid = data.bitbucket_current_user.test.uuid\n}\n",
				Check: b.userIsTheCredentialsAccount(),
			},
		},
	})
}

func TestUserDataSource_ReadsAnotherAccountByItsUUID(t *testing.T) {
	t.Parallel()
	b := newFake(t)
	member := b.fake.SeedWorkspaceMember(b.seeded, fakebitbucket.NewAccount())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.userConfig(member.UUID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(userAddress, "uuid", member.UUID),
					resource.TestCheckResourceAttr(userAddress, "account_id", member.AccountID),
					resource.TestCheckResourceAttr(userAddress, "display_name", member.DisplayName),
					resource.TestCheckResourceAttr(userAddress, "nickname", member.Nickname),
				),
			},
		},
	})
}

func TestUserDataSource_SaysNoAccountHasAnUnknownUUID(t *testing.T) {
	t.Parallel()
	b := newBackend(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(t),
		Steps: []resource.TestStep{
			{
				Config: b.userConfig(unknownUser),
				ExpectError: regexp.MustCompile(fmt.Sprintf(
					"%s(?s:.*)%s",
					wrappedMessage("Error: User not found"),
					wrappedMessage(fmt.Sprintf("No Bitbucket account has the UUID %s.", unknownUser)),
				)),
			},
		},
	})
}

func TestUserDataSource_RefusesAtPlanTimeAnyFormButALowercaseBracedUUID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		uuid string
	}{
		{
			name: "an account ID",
			uuid: "557058:0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f",
		},
		{
			name: "a UUID without braces",
			uuid: "0b9e1b2d-6b4c-4c5f-9f4e-1a2b3c4d5e6f",
		},
		{
			name: "a UUID in capitals",
			uuid: "{0B9E1B2D-6B4C-4C5F-9F4E-1A2B3C4D5E6F}",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := newBackend(t)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(t),
				Steps: []resource.TestStep{
					{
						Config:      b.userConfig(testCase.uuid),
						PlanOnly:    true,
						ExpectError: wrappedMessage("must be an account's UUID in braces, in lowercase"),
					},
				},
			})
		})
	}
}

func TestUserDataSource_WarnsThatADisplayNameDoesNothing(t *testing.T) {
	t.Parallel()
	b := newBackend(t)
	providers, warnings := recordWarnings(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providers,
		Steps: []resource.TestStep{
			{
				Config: b.providerBlock() + "data \"bitbucket_current_user\" \"test\" {}\n\n" +
					"data \"bitbucket_user\" \"test\" {\n  uuid         = data.bitbucket_current_user.test.uuid\n" +
					"  display_name = \"TFACC Someone Else\"\n}\n",
				Check: resource.ComposeAggregateTestCheckFunc(
					b.userIsTheCredentialsAccount(),
					func(*terraform.State) error {
						return expect(warnings.has("display_name does nothing"), "a validation warning that display_name does nothing")
					},
				),
			},
		},
	})
}

// userConfig is the test user data source of the account with uuid.
func (b *backend) userConfig(uuid string) string {
	return fmt.Sprintf("%sdata \"bitbucket_user\" \"test\" {\n  uuid = %q\n}\n", b.providerBlock(), uuid)
}

// currentUserIsTheCredentialsAccount checks that the current user data source holds the account and every
// address the client reads with the tests' credential. Its errors name the attribute, never a value.
func (b *backend) currentUserIsTheCredentialsAccount() resource.TestCheckFunc {
	return func(state *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		account, err := b.client.Users.GetCurrent(ctx)
		if err != nil {
			return err
		}

		listed, err := b.client.Users.ListCurrentEmails(ctx)
		if err != nil {
			return err
		}

		attributes := state.RootModule().Resources[currentUserAddress].Primary.Attributes
		if err := sameAccount(attributes, account, "uuid", "account_id", "username", "display_name", "nickname"); err != nil {
			return err
		}

		read := emailsIn(attributes)
		byAddress := func(a, b models.Email) int {
			return strings.Compare(a.Email, b.Email)
		}
		slices.SortFunc(listed, byAddress)
		slices.SortFunc(read, byAddress)
		if !slices.EqualFunc(read, listed, sameEmail) {
			return fmt.Errorf("the data source holds %d addresses, not the account's %d, each as listed", len(read), len(listed))
		}

		return nil
	}
}

// userIsTheCredentialsAccount checks that the user data source holds the account the client reads with
// the tests' credential. Its errors name the attribute, never a value.
func (b *backend) userIsTheCredentialsAccount() resource.TestCheckFunc {
	return func(state *terraform.State) error {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()

		account, err := b.client.Users.GetCurrent(ctx)
		if err != nil {
			return err
		}

		attributes := state.RootModule().Resources[userAddress].Primary.Attributes

		return sameAccount(attributes, account, "uuid", "account_id", "display_name", "nickname")
	}
}

// sameAccount returns an error naming the first of names whose attribute is not account's own value.
func sameAccount(attributes map[string]string, account *models.User, names ...string) error {
	values := map[string]string{
		"uuid":         account.UUID,
		"account_id":   account.AccountID,
		"username":     account.Username,
		"display_name": account.DisplayName,
		"nickname":     account.Nickname,
	}

	for _, name := range names {
		if values[name] == "" || attributes[name] != values[name] {
			return fmt.Errorf("the data source's %s is not the account's", name)
		}
	}

	return nil
}

// emailsIn returns the addresses in a current user data source's attributes.
func emailsIn(attributes map[string]string) []models.Email {
	var read []models.Email
	for key, address := range attributes {
		index, found := strings.CutSuffix(strings.TrimPrefix(key, "email."), ".email")
		if !strings.HasPrefix(key, "email.") || !found {
			continue
		}

		isPrimary, _ := strconv.ParseBool(attributes[fmt.Sprintf("email.%s.is_primary", index)])
		isConfirmed, _ := strconv.ParseBool(attributes[fmt.Sprintf("email.%s.is_confirmed", index)])
		read = append(read, models.Email{
			Email:       address,
			IsPrimary:   isPrimary,
			IsConfirmed: isConfirmed,
		})
	}

	return read
}

// sameEmail reports whether two addresses agree in what the data source holds of them.
func sameEmail(a, b models.Email) bool {
	return a.Email == b.Email && a.IsPrimary == b.IsPrimary && a.IsConfirmed == b.IsConfirmed
}
