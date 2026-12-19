package testacc

import (
	"context"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/alserda-nl/go-bitbucket-cloud/fakebitbucket"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// testKeys are the key pairs testkey_pair gives: the queued ones first, then new ones.
type testKeys struct {
	// mutex guards the pairs, as Terraform opens the ephemeral resource on its own goroutines.
	mutex sync.Mutex
	// queued are the pairs the next opens give, in order.
	queued []models.PipelineSSHKeyPairRequest
	// pairs are the pairs given, one per open, oldest first.
	pairs []models.PipelineSSHKeyPairRequest
}

// next returns the pair an open gives, and records it.
func (k *testKeys) next() models.PipelineSSHKeyPairRequest {
	k.mutex.Lock()
	defer k.mutex.Unlock()

	pair := fakebitbucket.NewSSHKeyPair()
	if len(k.queued) > 0 {
		pair, k.queued = k.queued[0], k.queued[1:]
	}
	k.pairs = append(k.pairs, pair)

	return pair
}

// given returns the pairs given so far.
func (k *testKeys) given() []models.PipelineSSHKeyPairRequest {
	k.mutex.Lock()
	defer k.mutex.Unlock()

	return append([]models.PipelineSSHKeyPairRequest(nil), k.pairs...)
}

// withTestKeys adds to providers the testkey provider, a test's own, served in its process: its
// ephemeral testkey_pair gives a new key pair at every open, as an ephemeral tls_private_key does.
func withTestKeys(providers map[string]func() (tfprotov6.ProviderServer, error), keys *testKeys) map[string]func() (tfprotov6.ProviderServer, error) {
	providers["testkey"] = providerserver.NewProtocol6WithError(&testKeyProvider{keys: keys})

	return providers
}

// The framework finds the ephemeral resources by a type assertion, so this checks it at build time.
var _ provider.ProviderWithEphemeralResources = (*testKeyProvider)(nil)

// testKeyProvider is the testkey provider.
type testKeyProvider struct {
	// keys records the pairs its ephemeral resource gives.
	keys *testKeys
}

func (p *testKeyProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "testkey"
}

func (p *testKeyProvider) Schema(context.Context, provider.SchemaRequest, *provider.SchemaResponse) {
}

func (p *testKeyProvider) Configure(context.Context, provider.ConfigureRequest, *provider.ConfigureResponse) {
}

func (p *testKeyProvider) Resources(context.Context) []func() resource.Resource {
	return nil
}

func (p *testKeyProvider) DataSources(context.Context) []func() datasource.DataSource {
	return nil
}

func (p *testKeyProvider) EphemeralResources(context.Context) []func() ephemeral.EphemeralResource {
	return []func() ephemeral.EphemeralResource{
		func() ephemeral.EphemeralResource {
			return &testKeyPair{keys: p.keys}
		},
	}
}

// testKeyPair is testkey_pair.
type testKeyPair struct {
	// keys records the pairs it gives.
	keys *testKeys
}

func (e *testKeyPair) Metadata(_ context.Context, _ ephemeral.MetadataRequest, resp *ephemeral.MetadataResponse) {
	resp.TypeName = "testkey_pair"
}

func (e *testKeyPair) Schema(_ context.Context, _ ephemeral.SchemaRequest, resp *ephemeral.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"private_key": schema.StringAttribute{
				Computed:  true,
				Sensitive: true,
			},
		},
	}
}

func (e *testKeyPair) Open(ctx context.Context, _ ephemeral.OpenRequest, resp *ephemeral.OpenResponse) {
	pair := e.keys.next()
	resp.Diagnostics.Append(resp.Result.SetAttribute(ctx, path.Root("private_key"), pair.PrivateKey)...)
}
