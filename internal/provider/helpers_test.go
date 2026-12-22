package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

var _ resource.ResourceWithConfigure = (*objectResource)(nil)

// testProviderBlock returns the tests' provider block with arguments added, one a line, such as
// `verify = { max_attempts = 4 }`. It sets a made-up API token and Bitbucket's own endpoint, which
// the test resource never calls, so the environment of the shell running a test cannot change it.
func testProviderBlock(arguments ...string) string {
	block := `
provider "bitbucket" {
  email     = "someone@example.com"
  api_token = "made-up"
  endpoint  = "https://api.bitbucket.org"
`
	for _, argument := range arguments {
		block += "  " + argument + "\n"
	}

	return block + "}\n"
}

// testFactories serves the provider with the test resource, which keeps its objects in store, and
// keeps in store the warnings each apply returns to Terraform.
func testFactories(store *objectStore) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"bitbucket": func() (tfprotov6.ProviderServer, error) {
			server, err := providerserver.NewProtocol6WithError(testProvider{
				bitbucketProvider: &bitbucketProvider{version: "test"},
				store:             store,
			})()

			return warningRecorder{ProviderServer: server, store: store}, err
		},
	}
}

// warningRecorder is the provider's server, with the warnings of each apply kept in the store:
// terraform-plugin-testing checks a step's errors, but not its warnings.
type warningRecorder struct {
	// ProviderServer is the provider's own server, which answers every call.
	tfprotov6.ProviderServer
	// store keeps the warnings.
	store *objectStore
}

func (s warningRecorder) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	resp, err := s.ProviderServer.ApplyResourceChange(ctx, req)
	if resp != nil {
		s.store.addWarnings(resp.Diagnostics)
	}

	return resp, err
}

// testProvider is the provider with a resource only these tests have, which drives the code every
// resource shares through Terraform as a real resource will.
type testProvider struct {
	// bitbucketProvider is the provider itself, whose schema, Configure and data sources it keeps.
	*bitbucketProvider

	// store keeps the test resource's objects.
	store *objectStore
}

func (p testProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource {
			return &objectResource{store: p.store}
		},
	}
}

// storedObject is one object of the store, as its write or its read answers it.
type storedObject struct {
	// workspace is the workspace the object is in.
	workspace string
	// uuid is the object's UUID, in braces, which the store's write gives a new object.
	uuid string
	// name is the object's name.
	name string
	// secret is a value Bitbucket would treat as sensitive.
	secret string
	// url is the object's address, which only a read answers, as with some of Bitbucket's attributes.
	url string
}

// objectStore stands in for Bitbucket: it keeps objects by UUID, and answers as Bitbucket can right
// after a write, late or with old values.
type objectStore struct {
	// mu guards the fields below.
	mu sync.Mutex
	// objects are the stored objects by UUID.
	objects map[string]storedObject
	// created counts the objects the store has made, which numbers their UUIDs.
	created int
	// hiddenReads is how many reads after each write answer 404, as reads right after a write can.
	hiddenReads int
	// staleName, when set, is the name every read answers.
	staleName string
	// writeDelay is how long a create or an update takes.
	writeDelay time.Duration
	// writes counts the creates and updates.
	writes int
	// reads counts the reads since the last write, which resets it.
	reads int
	// warnings are the summaries of the warnings the applies returned to Terraform.
	warnings []string
}

func newObjectStore() *objectStore {
	return &objectStore{objects: map[string]storedObject{}}
}

// write stores object, under a new UUID when it has none, and answers it without the url only a read
// answers, as Bitbucket's create does. It takes writeDelay, as a slow request would, and fails with
// ctx's cause when ctx ends first.
func (s *objectStore) write(ctx context.Context, object storedObject) (storedObject, error) {
	s.mu.Lock()
	delay := s.writeDelay
	s.mu.Unlock()

	// An ended ctx fails before the select, which picks either case when both are ready.
	if ctx.Err() != nil {
		return storedObject{}, fmt.Errorf("writing object: %w", context.Cause(ctx))
	}
	select {
	case <-ctx.Done():
		return storedObject{}, fmt.Errorf("writing object: %w", context.Cause(ctx))
	case <-time.After(delay):
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if object.uuid == "" {
		s.created++
		object.uuid = fmt.Sprintf("{00000000-0000-4000-8000-%012d}", s.created)
	}
	s.objects[object.uuid] = object
	s.writes++
	s.reads = 0

	return object, nil
}

// read answers the object under uuid in workspace as a read after a write sees it: a 404 while it
// is hidden, or when workspace is not the object's, as Bitbucket's path would. It fails with ctx's
// cause when ctx has ended.
func (s *objectStore) read(ctx context.Context, workspace, uuid string) (storedObject, error) {
	if ctx.Err() != nil {
		return storedObject{}, fmt.Errorf("reading object: %w", context.Cause(ctx))
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.reads++
	object, found := s.objects[uuid]
	if !found || object.workspace != workspace || s.reads <= s.hiddenReads {
		return storedObject{}, &client.APIError{
			Method:     http.MethodGet,
			Path:       fmt.Sprintf("/test/%s/%s", workspace, uuid),
			StatusCode: http.StatusNotFound,
			Message:    "not found",
		}
	}

	if s.staleName != "" {
		object.name = s.staleName
	}
	object.url = objectURL(object.workspace, object.uuid)

	return object, nil
}

// remove deletes the object under uuid, unless ctx has ended, as a request would fail then.
func (s *objectStore) remove(ctx context.Context, uuid string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("removing object: %w", context.Cause(ctx))
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.objects, uuid)

	return nil
}

// addWarnings keeps the summaries of the warnings among diagnostics.
func (s *objectStore) addWarnings(diagnostics []*tfprotov6.Diagnostic) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == tfprotov6.DiagnosticSeverityWarning {
			s.warnings = append(s.warnings, diagnostic.Summary)
		}
	}
}

// warningsSeen returns the summaries of the warnings the applies returned to Terraform.
func (s *objectStore) warningsSeen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.warnings)
}

// counts returns how many writes the store took, and how many reads it answered since the last.
func (s *objectStore) counts() (writes, reads int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.writes, s.reads
}

// objectURL is the url the store's read answers for the object under uuid in workspace.
func objectURL(workspace, uuid string) string {
	return fmt.Sprintf("https://example.com/%s/objects/%s", workspace, uuid)
}

// objectResource is bitbucket_test_object, the resource only these tests have. Its ImportState is in
// importid_test.go, and its MoveState and UpgradeState in drfaust92_test.go, next to their tests.
type objectResource struct {
	// store keeps the objects.
	store *objectStore
	// data is the provider's data, for the verify defaults.
	data *providerData
}

// objectModel is bitbucket_test_object's arguments and attributes.
type objectModel struct {
	// Workspace is the object's workspace; changing it makes a new object.
	Workspace types.String `tfsdk:"workspace"`
	// Name is the object's name.
	Name types.String `tfsdk:"name"`
	// Secret is a sensitive value the reads after a write compare too.
	Secret types.String `tfsdk:"secret"`
	// UUID is the object's UUID, in braces, from the store's answer to the create.
	UUID types.String `tfsdk:"uuid"`
	// URL is the object's address, which only a read answers: null after a create no read answered.
	URL types.String `tfsdk:"url"`
	// resourceSettings are the object's verify and timeouts.
	resourceSettings
}

func (r *objectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_test_object"
}

func (r *objectResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace": schema.StringAttribute{
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				Required: true,
			},
			"secret": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
			},
			"uuid": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"url": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		}),
	}
}

func (r *objectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

func (r *objectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan objectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if r.write(ctx, &plan, "create", plan.Timeouts.Create, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
}

func (r *objectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state objectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	object, err := r.store.read(ctx, state.Workspace.ValueString(), state.UUID.ValueString())
	if errors.Is(err, client.ErrNotFound) {
		tflog.Warn(ctx, "the object no longer exists in Bitbucket; removing it from the state", map[string]any{
			"workspace": state.Workspace.ValueString(),
			"uuid":      state.UUID.ValueString(),
		})
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Cannot read object %s", state.UUID.ValueString()), err.Error())
		return
	}

	state.Workspace = types.StringValue(object.workspace)
	state.Name = types.StringValue(object.name)
	state.URL = types.StringValue(object.url)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *objectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan objectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !only {
		if written := r.write(ctx, &plan, "update", plan.Timeouts.Update, &resp.Diagnostics); !written {
			return
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *objectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state objectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel, diags := r.data.withTimeout(ctx, "delete", state.Timeouts.Delete)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.store.remove(ctx, state.UUID.ValueString()); err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Cannot delete object %s", state.UUID.ValueString()), err.Error())
	}
}

// write stores the planned object within its timeout and reads it back as every resource does. It
// takes the UUID from the store's answer, and the url, when a create plans it, from the last read that
// answered. It reports whether the store holds the object, so the state is saved even when reads warn.
func (r *objectResource) write(ctx context.Context, plan *objectModel, setting string, timeout timeoutOf, diags *diag.Diagnostics) bool {
	ctx, cancel, timeoutDiags := r.data.withTimeout(ctx, setting, timeout)
	defer cancel()
	diags.Append(timeoutDiags...)
	if diags.HasError() {
		return false
	}

	written, err := r.store.write(ctx, storedObject{
		workspace: plan.Workspace.ValueString(),
		uuid:      plan.UUID.ValueString(),
		name:      plan.Name.ValueString(),
		secret:    plan.Secret.ValueString(),
	})
	if err != nil {
		diags.AddError("Cannot write object", err.Error())
		return false
	}

	last, answered, readDiags := verifyWrite(
		ctx,
		r.data.verify,
		plan.Verify,
		fmt.Sprintf("object %s", written.uuid),
		func(ctx context.Context) (storedObject, error) {
			return r.store.read(ctx, written.workspace, written.uuid)
		},
		func(object storedObject) checks {
			var c checks
			c.addString("name", plan.Name, object.name)
			c.addSensitiveString("secret", plan.Secret, object.secret)
			return c
		},
	)
	diags.Append(readDiags...)

	plan.UUID = types.StringValue(written.uuid)
	// An update plans the url the state holds, null or not; only a create leaves it to the reads.
	if plan.URL.IsUnknown() {
		plan.URL = types.StringNull()
		if answered {
			plan.URL = types.StringValue(last.url)
		}
	}

	return true
}
