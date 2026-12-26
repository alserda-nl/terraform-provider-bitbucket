package provider

import (
	"errors"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// argument is a provider argument that falls back to an environment variable.
type argument struct {
	// name is the argument's name in the provider block.
	name string
	// value is what the configuration sets.
	value types.String
	// env is the environment variable read when the configuration leaves the argument out or empty.
	env string
}

// credentialKind is a kind of credential, an API token or an OAuth consumer: two arguments that go
// together, and the client's credential they make.
type credentialKind struct {
	// name is the kind as a log line names it, such as "an API token".
	name string
	// first is the kind's first argument: email, or oauth_client_id.
	first argument
	// second is the argument that goes with it: api_token, or oauth_client_secret.
	second argument
	// build makes the client's credential from the two arguments' values.
	build func(first, second string) client.Credential
}

// CredentialFromEnvironment returns the credential the environment holds, by the rule the provider
// applies to a block that sets none: one whole credential, or an error in the provider's words.
func CredentialFromEnvironment() (client.Credential, error) {
	var diags diag.Diagnostics
	credential, _ := providerModel{}.credential(&diags)
	if credential == nil && !diags.HasError() {
		diags.AddError("No credential", noCredential)
	}

	refusals := make([]error, 0, diags.ErrorsCount())
	for _, refusal := range diags.Errors() {
		refusals = append(refusals, fmt.Errorf("%s: %s", refusal.Summary(), refusal.Detail()))
	}

	return credential, errors.Join(refusals...)
}

// credential returns the configuration's credential, or nil when it sets none, and a description of
// what it took from where, never a value. The provider block decides the kind: an argument of that kind
// it leaves out is read from its environment variable, and the other kind's variables are ignored:
//
//	block: email, api_token                              -> client.APIToken
//	block: email; environment: BITBUCKET_API_TOKEN       -> client.APIToken,
//	                                                        "an API token: email from the provider block, api_token from BITBUCKET_API_TOKEN"
//	block: an OAuth consumer; environment: an API token  -> client.OAuthConsumer
//	block: none; environment: an OAuth consumer          -> client.OAuthConsumer
//	block: none; environment: none                       -> nil, "no credential"
//	block: email, oauth_client_id                        -> error: Two credentials
func (m providerModel) credential(diags *diag.Diagnostics) (credential client.Credential, description string) {
	kind := m.chosenKind(diags)
	if kind != nil {
		credential = kind.credential(diags)
	}
	if credential == nil {
		return nil, "no credential"
	}

	return credential, kind.describe()
}

// isOAuthConsumer reports whether credential is an OAuth consumer; nil is none.
func isOAuthConsumer(credential client.Credential) bool {
	_, ok := credential.(client.OAuthConsumer)

	return ok
}

// permissionsGuide is the address of the guide on managing permissions, which shows two logins in one
// configuration.
const permissionsGuide = "https://registry.terraform.io/providers/alserda-nl/bitbucket/latest/docs/guides/managing-permissions"

// refuseOAuthConsumer returns the error of a plan with something Bitbucket lets no OAuth consumer do,
// such as "add an SSH key". The way out is a sentence without its period.
func (d *providerData) refuseOAuthConsumer(summary, refused, wayOut string) diag.Diagnostic {
	return diag.NewErrorDiagnostic(summary, fmt.Sprintf(
		"Bitbucket lets no OAuth consumer %s. The provider logs in with %s.\n\n%s, as the guide shows:\n%s",
		refused, d.credential, wayOut, permissionsGuide,
	))
}

// chosenKind returns the kind of credential the configuration sets, or nil when it sets none or
// sets one the rule refuses, with the error that says why.
func (m providerModel) chosenKind(diags *diag.Diagnostics) *credentialKind {
	apiToken, oauthConsumer := m.credentialKinds()
	if refuseUnknown(diags, apiToken.first, apiToken.second, oauthConsumer.first, oauthConsumer.second) {
		return nil
	}

	switch {
	case apiToken.inBlock() && oauthConsumer.inBlock():
		diags.AddError(
			"Two credentials",
			"The provider block sets arguments of both kinds of credential, an API token (email, api_token) and an "+
				"OAuth consumer (oauth_client_id, oauth_client_secret); keep one kind.",
		)
	case apiToken.inBlock():
		return &apiToken
	case oauthConsumer.inBlock():
		return &oauthConsumer
	case apiToken.inEnvironment() && oauthConsumer.inEnvironment():
		diags.AddError(
			"Two credentials",
			"The environment sets variables of both kinds of credential, an API token (BITBUCKET_EMAIL, BITBUCKET_API_TOKEN) "+
				"and an OAuth consumer (BITBUCKET_OAUTH_CLIENT_ID, BITBUCKET_OAUTH_CLIENT_SECRET); unset the kind not to use, "+
				"or set the one to use in the provider block.",
		)
	case apiToken.inEnvironment():
		return &apiToken
	case oauthConsumer.inEnvironment():
		return &oauthConsumer
	}

	return nil
}

// credentialKinds returns the provider block's two kinds of credential, each with its arguments.
func (m providerModel) credentialKinds() (apiToken, oauthConsumer credentialKind) {
	apiToken = credentialKind{
		name: "an API token",
		first: argument{
			name:  "email",
			value: m.Email,
			env:   envEmail,
		},
		second: argument{
			name:  "api_token",
			value: m.APIToken,
			env:   envAPIToken,
		},
		build: func(email, token string) client.Credential {
			return client.APIToken{Email: email, Token: token}
		},
	}

	oauthConsumer = credentialKind{
		name: "an OAuth consumer",
		first: argument{
			name:  "oauth_client_id",
			value: m.OAuthClientID,
			env:   envOAuthClientID,
		},
		second: argument{
			name:  "oauth_client_secret",
			value: m.OAuthClientSecret,
			env:   envOAuthClientSecret,
		},
		build: func(key, secret string) client.Credential {
			return client.OAuthConsumer{Key: key, Secret: secret}
		},
	}

	return apiToken, oauthConsumer
}

// inBlock reports whether the provider block sets either of the kind's arguments.
func (k credentialKind) inBlock() bool {
	return k.first.inBlock() || k.second.inBlock()
}

// inEnvironment reports whether the environment sets either of the kind's variables.
func (k credentialKind) inEnvironment() bool {
	return k.first.inEnvironment() || k.second.inEnvironment()
}

// credential returns the kind's credential, each argument read from the provider block or else its
// environment variable, or nil and an error that names the missing one and where the other is set.
func (k credentialKind) credential(diags *diag.Diagnostics) client.Credential {
	first, second := k.first.resolve(), k.second.resolve()

	switch {
	case first == "":
		k.second.needs(k.first, diags)
		return nil
	case second == "":
		k.first.needs(k.second, diags)
		return nil
	}

	return k.build(first, second)
}

// describe says what the kind's credential is made of and where each part comes from, never a value:
// "an API token: email from the provider block, api_token from BITBUCKET_API_TOKEN".
func (k credentialKind) describe() string {
	return fmt.Sprintf(
		"%s: %s from %s, %s from %s",
		k.name,
		k.first.name,
		k.first.source(),
		k.second.name,
		k.second.source(),
	)
}

// inBlock reports whether the provider block sets the argument; "" counts as not set.
func (a argument) inBlock() bool {
	return a.value.ValueString() != ""
}

// inEnvironment reports whether the argument's environment variable is set.
func (a argument) inEnvironment() bool {
	return os.Getenv(a.env) != ""
}

// resolve returns the argument's value, or its environment variable's when the provider block leaves
// it out or empty.
func (a argument) resolve() string {
	if a.inBlock() {
		return a.value.ValueString()
	}

	return os.Getenv(a.env)
}

// source returns where resolve takes the argument's value from: "the provider block", or the name of
// its environment variable.
func (a argument) source() string {
	if a.inBlock() {
		return "the provider block"
	}

	return a.env
}

// needs adds the error of a credential that has the argument a but not the argument other, and says
// where a comes from.
func (a argument) needs(other argument, diags *diag.Diagnostics) {
	diags.AddAttributeError(
		path.Root(other.name),
		fmt.Sprintf("Missing %s", other.name),
		fmt.Sprintf("%s comes from %s, but %s is empty or left out: set it in the provider block or as %s.", a.name, a.source(), other.name, other.env),
	)
}

// refuseUnknown adds an error for each argument Terraform does not know yet, and reports whether one
// was: the provider is configured before anything is created, so it cannot wait for a resource's output.
func refuseUnknown(diags *diag.Diagnostics, arguments ...argument) bool {
	unknown := false
	for _, a := range arguments {
		if !a.value.IsUnknown() {
			continue
		}

		unknown = true
		diags.AddAttributeError(
			path.Root(a.name),
			fmt.Sprintf("Unknown %s", a.name),
			fmt.Sprintf(
				"%[1]s depends on something Terraform has not created yet; set a value it knows, or leave %[1]s out of the provider block and set %[2]s.",
				a.name,
				a.env,
			),
		)
	}

	return unknown
}

// refuseUnknownSetting adds an error when Terraform does not know the provider block's setting name yet:
// the provider is configured before anything is created.
func refuseUnknownSetting(diags *diag.Diagnostics, name string, unknown bool) {
	if !unknown {
		return
	}

	diags.AddAttributeError(
		path.Root(name),
		fmt.Sprintf("Unknown %s", name),
		fmt.Sprintf("%s depends on something Terraform has not created yet; set a value it knows.", name),
	)
}
