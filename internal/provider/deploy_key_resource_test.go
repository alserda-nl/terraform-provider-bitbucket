package provider

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestNewKeyReplaces_ReplacesANewKeyButNotANewComment(t *testing.T) {
	cases := []struct {
		name     string
		stated   types.String
		planned  types.String
		expected bool
	}{
		{
			name:     "a new comment",
			stated:   types.StringValue("ssh-ed25519 AAAAC3Nza laptop"),
			planned:  types.StringValue("ssh-ed25519 AAAAC3Nza ci"),
			expected: false,
		},
		{
			name:     "a comment added to an imported key",
			stated:   types.StringValue("ssh-ed25519 AAAAC3Nza"),
			planned:  types.StringValue("ssh-ed25519 AAAAC3Nza ci"),
			expected: false,
		},
		{
			name:     "a new key",
			stated:   types.StringValue("ssh-ed25519 AAAAC3Nza ci"),
			planned:  types.StringValue("ssh-ed25519 AAAAC3Nzb ci"),
			expected: true,
		},
		{
			name:     "a key not known yet",
			stated:   types.StringValue("ssh-ed25519 AAAAC3Nza ci"),
			planned:  types.StringUnknown(),
			expected: true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var resp stringplanmodifier.RequiresReplaceIfFuncResponse
			newKeyReplaces(t.Context(), planmodifier.StringRequest{StateValue: testCase.stated, PlanValue: testCase.planned}, &resp)

			assert.Equal(t, testCase.expected, resp.RequiresReplace)
		})
	}
}

func TestDeployKeyName_NamesAKeyByItsLabelOrItsNumber(t *testing.T) {
	cases := []struct {
		name     string
		key      deployKeyModel
		expected string
	}{
		{
			name:     "a label",
			key:      deployKeyModel{Label: types.StringValue("ci"), KeyID: types.Int64Value(12345678)},
			expected: "deploy key ci",
		},
		{
			name:     "a number without a label",
			key:      deployKeyModel{Label: types.StringNull(), KeyID: types.Int64Value(12345678)},
			expected: "deploy key 12345678",
		},
		{
			name:     "neither yet",
			key:      deployKeyModel{Label: types.StringNull(), KeyID: types.Int64Unknown()},
			expected: "deploy key",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.expected, testCase.key.name())
		})
	}
}

func TestRSABits_MeasuresAnRSAKeyAndNothingElse(t *testing.T) {
	cases := []struct {
		name         string
		key          string
		expectedBits int
		expectedRSA  bool
	}{
		{
			name:         "an RSA key of 2048 bits with a comment",
			key:          authorizedKey(t, rsaKey(t, 2048)) + " ci@example.com",
			expectedBits: 2048,
			expectedRSA:  true,
		},
		{
			name:         "an RSA key of 1024 bits",
			key:          authorizedKey(t, rsaKey(t, 1024)),
			expectedBits: 1024,
			expectedRSA:  true,
		},
		{
			name:         "an ed25519 key",
			key:          authorizedKey(t, ed25519Key(t)),
			expectedBits: 0,
			expectedRSA:  false,
		},
		{
			name:         "a certificate of an RSA key",
			key:          authorizedKey(t, certificate(t, rsaKey(t, 1024))),
			expectedBits: 0,
			expectedRSA:  false,
		},
		{
			name:         "a type alone",
			key:          "ssh-rsa",
			expectedBits: 0,
			expectedRSA:  false,
		},
		{
			name:         "base64 that does not decode",
			key:          "ssh-rsa AAAA!",
			expectedBits: 0,
			expectedRSA:  false,
		},
		{
			name:         "base64 that holds no key",
			key:          "ssh-rsa AAAA",
			expectedBits: 0,
			expectedRSA:  false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actualBits, actualRSA := rsaBits(testCase.key)

			assert.Equal(t, testCase.expectedBits, actualBits)
			assert.Equal(t, testCase.expectedRSA, actualRSA)
		})
	}
}

// rsaKey returns the public half of a new RSA key of bits.
func rsaKey(t *testing.T, bits int) ssh.PublicKey {
	t.Helper()

	private, err := rsa.GenerateKey(rand.Reader, bits)
	require.NoError(t, err)

	public, err := ssh.NewPublicKey(&private.PublicKey)
	require.NoError(t, err)

	return public
}

// ed25519Key returns the public half of a new ed25519 key.
func ed25519Key(t *testing.T) ssh.PublicKey {
	t.Helper()

	public, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	key, err := ssh.NewPublicKey(public)
	require.NoError(t, err)

	return key
}

// certificate returns a user certificate of key, signed by a new ed25519 key.
func certificate(t *testing.T, key ssh.PublicKey) ssh.PublicKey {
	t.Helper()

	_, authority, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(authority)
	require.NoError(t, err)

	certificate := &ssh.Certificate{
		Key:             key,
		CertType:        ssh.UserCert,
		ValidPrincipals: []string{"ci"},
		ValidBefore:     ssh.CertTimeInfinity,
	}
	require.NoError(t, certificate.SignCert(rand.Reader, signer))

	return certificate
}

// authorizedKey returns key as an authorized_keys line without its line end: its type and base64.
func authorizedKey(t *testing.T, key ssh.PublicKey) string {
	t.Helper()

	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}
