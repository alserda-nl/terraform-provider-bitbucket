package provider

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

func TestPublicKeyOf_DerivesThePublicKeyOfEveryFormItReads(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	ecdsaKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	_, ed25519Key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	ecdsaSEC1, err := x509.MarshalECPrivateKey(ecdsaKey)
	require.NoError(t, err)

	cases := []struct {
		name       string
		privateKey string
		key        crypto.Signer
	}{
		{
			name:       "an RSA key in PKCS #1",
			privateKey: pemOf("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey)),
			key:        rsaKey,
		},
		{
			name:       "an RSA key in PKCS #8",
			privateKey: pkcs8Of(t, rsaKey),
			key:        rsaKey,
		},
		{
			name:       "an RSA key in OpenSSH's form",
			privateKey: openSSHOf(t, rsaKey),
			key:        rsaKey,
		},
		{
			name:       "an ECDSA key in SEC 1",
			privateKey: pemOf("EC PRIVATE KEY", ecdsaSEC1),
			key:        ecdsaKey,
		},
		{
			name:       "an Ed25519 key in PKCS #8, as the tls provider's private_key_pem_pkcs8",
			privateKey: pkcs8Of(t, ed25519Key),
			key:        ed25519Key,
		},
		{
			name:       "an Ed25519 key in OpenSSH's form, as the tls provider's private_key_openssh",
			privateKey: openSSHOf(t, ed25519Key),
			key:        ed25519Key,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			expected := publicKeyText(t, testCase.key)

			actual, diags := publicKeyOf(testCase.privateKey, types.StringNull())

			require.Empty(t, diags)
			assert.Equal(t, expected, actual)
		})
	}
}

func TestPublicKeyOf_NeedsThePublicKeyOfAPrivateKeyItCannotRead(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte("passphrase"))
	require.NoError(t, err)
	withPassphrase := string(pem.EncodeToMemory(block))

	cases := []struct {
		name           string
		privateKey     string
		expectedDetail string
	}{
		{
			name:           "a key with a passphrase",
			privateKey:     withPassphrase,
			expectedDetail: "The private key has a passphrase, which the provider does not take: set public_key.",
		},
		{
			name:       "text that is no key",
			privateKey: "not a key",
			expectedDetail: "The provider reads RSA, ECDSA and Ed25519 private keys in PEM or OpenSSH form, and this is none of " +
				"them: set public_key.",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, diags := publicKeyOf(testCase.privateKey, types.StringNull())

			require.Len(t, diags, 1)
			assert.Equal(t, "Cannot derive the public key", diags[0].Summary())
			assert.Equal(t, testCase.expectedDetail, diags[0].Detail())
		})
	}

	// Given its public key, a key the provider cannot read goes to Bitbucket, which takes it.
	given := fmt.Sprintf("%s given", publicKeyText(t, key))
	actual, diags := publicKeyOf(withPassphrase, types.StringValue(given))

	require.Empty(t, diags)
	assert.Equal(t, given, actual)

	// Given text that is no public key, it does not, as Bitbucket would store the text.
	_, diags = publicKeyOf(withPassphrase, types.StringValue("ssh-ed25519 AAAA given"))

	require.Len(t, diags, 1)
	assert.Equal(t, "Cannot read the public key", diags[0].Summary())
}

func TestPublicKeyOf_ComparesAConfiguredPublicKeyByTheKey(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	_, other, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	privateKey := openSSHOf(t, key)

	cases := []struct {
		name            string
		configured      string
		expectedSummary string
		expectedDetail  string
	}{
		{
			name:       "the key's public key with a comment",
			configured: fmt.Sprintf("%s deploy@example.com", publicKeyText(t, key)),
		},
		{
			name:            "another key's public key",
			configured:      publicKeyText(t, other),
			expectedSummary: "The public key does not belong to the private key",
			expectedDetail:  fmt.Sprintf("The private key's public key is %s.", publicKeyText(t, key)),
		},
		{
			name:            "text that is no public key",
			configured:      "not a key",
			expectedSummary: "Cannot read the public key",
			expectedDetail:  "public_key is not a public key in OpenSSH's authorized-keys form, such as \"ssh-ed25519 AAAA...\".",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := publicKeyOf(privateKey, types.StringValue(testCase.configured))

			assert.Equal(t, testCase.configured, actual)
			if testCase.expectedSummary == "" {
				require.Empty(t, diags)
				return
			}

			require.Len(t, diags, 1)
			assert.Equal(t, testCase.expectedSummary, diags[0].Summary())
			assert.Equal(t, testCase.expectedDetail, diags[0].Detail())
			assert.NotContains(t, diags[0].Detail(), privateKey)
		})
	}
}

func TestPlannedPublicKey_DerivesWaitsOrKeepsTheStates(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	privateKey := openSSHOf(t, key)
	derived := publicKeyText(t, key)
	withComment := fmt.Sprintf("%s pipelines", derived)

	plain := func(privateKey types.String) pipelineSSHKeyPairModel {
		return pipelineSSHKeyPairModel{PrivateKey: privateKey, PrivateKeyWOVersion: types.Int64Null()}
	}
	writeOnly := func(version types.Int64) pipelineSSHKeyPairModel {
		return pipelineSSHKeyPairModel{PrivateKey: types.StringNull(), PrivateKeyWOVersion: version}
	}
	stateWith := func(model pipelineSSHKeyPairModel, publicKey string) *pipelineSSHKeyPairModel {
		model.PublicKey = types.StringValue(publicKey)

		return &model
	}

	cases := []struct {
		name     string
		plan     pipelineSSHKeyPairModel
		state    *pipelineSSHKeyPairModel
		expected types.String
	}{
		{
			name:     "a plain private key's create derives it",
			plan:     plain(types.StringValue(privateKey)),
			expected: types.StringValue(derived),
		},
		{
			name:     "a plain private key keeps the state's text of the same key",
			plan:     plain(types.StringValue(privateKey)),
			state:    stateWith(plain(types.StringValue(privateKey)), withComment),
			expected: types.StringValue(withComment),
		},
		{
			name:     "a plain private key replaced outside Terraform plans its own again",
			plan:     plain(types.StringValue(privateKey)),
			state:    stateWith(plain(types.StringValue(privateKey)), publicKeyText(t, newEd25519(t))),
			expected: types.StringValue(derived),
		},
		{
			name:     "a plain private key not known yet waits for apply",
			plan:     plain(types.StringUnknown()),
			expected: types.StringUnknown(),
		},
		{
			name:     "a write-only key's create waits for the key sent",
			plan:     writeOnly(types.Int64Value(1)),
			expected: types.StringUnknown(),
		},
		{
			name:     "a write-only key's version change waits for the key sent",
			plan:     writeOnly(types.Int64Value(2)),
			state:    stateWith(writeOnly(types.Int64Value(1)), derived),
			expected: types.StringUnknown(),
		},
		{
			name:     "a write-only key's version not known yet waits for apply",
			plan:     writeOnly(types.Int64Unknown()),
			state:    stateWith(writeOnly(types.Int64Value(1)), derived),
			expected: types.StringUnknown(),
		},
		{
			name:     "a write-only key whose version stays keeps the state's",
			plan:     writeOnly(types.Int64Value(1)),
			state:    stateWith(writeOnly(types.Int64Value(1)), derived),
			expected: types.StringValue(derived),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, diags := plannedPublicKey(testCase.plan, testCase.state)

			require.Empty(t, diags)
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

func TestPlannedPublicKey_PassesOnAPrivateKeyItCannotRead(t *testing.T) {
	plan := pipelineSSHKeyPairModel{PrivateKey: types.StringValue("not a key"), PrivateKeyWOVersion: types.Int64Null()}

	actual, diags := plannedPublicKey(plan, nil)

	assert.Equal(t, types.StringUnknown(), actual)
	assert.Equal(t, diag.Diagnostics{diag.NewErrorDiagnostic("Cannot derive the public key", unreadablePrivateKey(nil))}, diags)
}

func TestSameKey_ComparesTheKeysNotTheirComments(t *testing.T) {
	key := publicKeyText(t, newEd25519(t))

	cases := []struct {
		name     string
		one      string
		other    string
		expected bool
	}{
		{
			name:     "one key with and without a comment",
			one:      key,
			other:    fmt.Sprintf("%s pipelines", key),
			expected: true,
		},
		{
			name:     "two keys",
			one:      key,
			other:    publicKeyText(t, newEd25519(t)),
			expected: false,
		},
		{
			name:     "no key in state yet",
			one:      "",
			other:    key,
			expected: false,
		},
		{
			name:     "the same text that is no key",
			one:      "not a key",
			other:    "not a key",
			expected: true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := sameKey(testCase.one, testCase.other)

			assert.Equal(t, testCase.expected, actual, "sameKey(%q, %q)", testCase.one, testCase.other)
		})
	}
}

func TestHasNoKeyPair_TellsAMissingPairFromAMissingRepository(t *testing.T) {
	noPair := &client.APIError{StatusCode: http.StatusNotFound, Key: noSSHKeyPair}
	noRepository := &client.APIError{StatusCode: http.StatusNotFound, Message: "Repository not found"}

	assert.True(t, hasNoKeyPair(fmt.Errorf("get: %w", noPair)))
	assert.False(t, hasNoKeyPair(fmt.Errorf("get: %w", noRepository)))
	assert.False(t, hasNoKeyPair(nil))
}

// pemOf is der in a PEM block of blockType.
func pemOf(blockType string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

// pkcs8Of is key in PKCS #8 PEM.
func pkcs8Of(t *testing.T, key crypto.Signer) string {
	t.Helper()

	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	return pemOf("PRIVATE KEY", der)
}

// openSSHOf is key in OpenSSH's private key form, with a comment.
func openSSHOf(t *testing.T, key crypto.Signer) string {
	t.Helper()

	block, err := ssh.MarshalPrivateKey(key, "pipelines")
	require.NoError(t, err)

	return string(pem.EncodeToMemory(block))
}

// publicKeyText is key's public key in authorized-keys form, without a comment.
func publicKeyText(t *testing.T, key crypto.Signer) string {
	t.Helper()

	public, err := ssh.NewPublicKey(key.Public())
	require.NoError(t, err)

	return authorizedKey(public)
}

// newEd25519 is a new Ed25519 private key.
func newEd25519(t *testing.T) ed25519.PrivateKey {
	t.Helper()

	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	return key
}
