package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// hiddenReviewers is the summary of the warning that names reviewers Bitbucket keeps but leaves out of
// its lists.
const hiddenReviewers = "Default reviewers who cannot read the repository"

// defaultReviewersFields are the attributes both default reviewer resources have; its model embeds them
// next to those naming its repository or project.
type defaultReviewersFields struct {
	// Reviewers are the reviewers' UUIDs, in braces.
	Reviewers types.Set `tfsdk:"reviewers"`
	// resourceSettings are the set's verify and timeouts.
	resourceSettings
}

// defaultReviewersModel is a default reviewer resource's model, whose methods its pointer has.
type defaultReviewersModel interface {
	// defaultReviewers returns the set's own attributes.
	defaultReviewers() *defaultReviewersFields
	// parents returns the values of the path parameters before the reviewer, in the API's order.
	parents() []string
}

// defaultReviewersKind is what one default reviewer resource has of its own: its type, its parent and
// its calls.
type defaultReviewersKind struct {
	// typeName is the resource's type.
	typeName string
	// parent names the repository or project in messages, such as "repository".
	parent string
	// description is the resource's description in the documentation.
	description string
	// reviewers is the reviewers attribute's description in the documentation.
	reviewers string
	// parentAttributes are the schema's attributes for the parents.
	parentAttributes map[string]schema.Attribute
	// importID is the resource's import id.
	importID importID
	// list returns the UUIDs of the reviewers Bitbucket lists.
	list func(context.Context, *client.Client, []string) ([]string, error)
	// add and remove add and remove one reviewer, by UUID.
	add    func(context.Context, *client.Client, []string, string) error
	remove func(context.Context, *client.Client, []string, string) error
	// hidden reads a reviewer the list leaves out, as a repository's leaves out one who cannot read it:
	// no error while Bitbucket keeps them, one matching client.ErrNotFound once they are gone. A kind
	// whose list holds every reviewer has none.
	hidden func(context.Context, *client.Client, []string, string) error
	// notAReviewer reports whether remove's error says the user is no reviewer, which counts as removed.
	notAReviewer func(error) bool
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
} = (*defaultReviewersResource[repositoryDefaultReviewersModel, *repositoryDefaultReviewersModel])(nil)

// defaultReviewersResource is a default reviewer resource: the model M, whose pointer P implements
// defaultReviewersModel, and its kind.
type defaultReviewersResource[M any, P interface {
	*M
	defaultReviewersModel
}] struct {
	// kind is what the resource has of its own.
	kind defaultReviewersKind
	// conversion converts DrFaust92's state of the resource.
	conversion drfaust92Conversion[M]
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

func (r *defaultReviewersResource[M, P]) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.kind.typeName
}

func (r *defaultReviewersResource[M, P]) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := maps.Clone(r.kind.parentAttributes)
	attributes["reviewers"] = schema.SetAttribute{
		MarkdownDescription: r.kind.reviewers,
		ElementType:         types.StringType,
		Required:            true,
		Validators: []validator.Set{
			setvalidator.SizeAtLeast(1),
			setvalidator.ValueStringsAre(accountUUID()),
		},
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: r.kind.description,
		Version:             schemaVersion,
		Attributes:          withSettings(ctx, attributes),
	}
}

func (r *defaultReviewersResource[M, P]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out.
func (r *defaultReviewersResource[M, P]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
}

// Create adds every reviewer to a list it finds empty. What it added before a failed add stays in the
// state, which Terraform then marks tainted, so the next apply removes it before it adds again.
func (r *defaultReviewersResource[M, P]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&plan)
	fields := model.defaultReviewers()
	settings, diags := r.data.verify.overriddenBy(ctx, fields.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := r.data.withTimeout(ctx, "create", fields.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	parents := model.parents()
	summary := fmt.Sprintf("Cannot create the default reviewers of %s", r.parentName(parents))

	// A repository or project made moments before can answer 404 for a while.
	listed, err := callAgain(ctx, settings, r.name(parents), func() ([]string, error) {
		return r.kind.list(ctx, r.data.client, parents)
	})
	switch {
	case errors.Is(err, client.ErrNotFound):
		resp.Diagnostics.AddError(summary, fmt.Sprintf(
			"Bitbucket does not find the %s, which does not exist or does not show yet: %v. The list was read up to %d times, "+
				"every %s; `verify` sets how long it waits for a %s made moments before.",
			r.parentName(parents), err, settings.maxAttempts, settings.interval, r.kind.parent,
		))
		return
	case err != nil:
		resp.Diagnostics.Append(callError(summary, err, r.data.credential))
		return
	case len(listed) > 0:
		resp.Diagnostics.Append(r.kind.importID.alreadyThere(r.name(parents), parents...))
		return
	}

	held, err := r.write(ctx, parents, nil, setStrings(fields.Reviewers), nil)
	if err != nil {
		resp.Diagnostics.Append(callError(summary, err, r.data.credential))
		if len(held) > 0 {
			resp.Diagnostics.Append(r.setHeld(ctx, &resp.State, &plan, held)...)
		}
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(r.readBack(ctx, model)...)
}

// Read takes the reviewers Bitbucket holds, and warns about those it keeps but leaves out of its list.
func (r *defaultReviewersResource[M, P]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	parents := model.parents()
	held, hidden, err := r.held(ctx, parents, setStrings(model.defaultReviewers().Reviewers))
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, fmt.Sprintf("%s of default reviewers", r.kind.parent), map[string]any{
			"parents": r.kind.importID.named(parents),
			"error":   err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read the default reviewers of %s", r.parentName(parents)), err, r.data.credential))
		return
	}

	if len(hidden) > 0 {
		resp.Diagnostics.AddWarning(hiddenReviewers, fmt.Sprintf(
			"Bitbucket keeps %s as default reviewers of %s, but leaves them out of its default reviewer lists, the "+
				"effective one too, until they can read the repository again. Give them read access, or remove them from "+
				"reviewers, which removes them in Bitbucket too.",
			strings.Join(hidden, ", "), r.parentName(parents),
		))
	}

	resp.Diagnostics.Append(r.setHeld(ctx, &resp.State, &state, held)...)
}

// Update adds the reviewers the plan has and the state lacks, and removes those the plan drops. What a
// failed call leaves changed stays in the state, so the next plan shows what is left.
func (r *defaultReviewersResource[M, P]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if only {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		return
	}

	model := P(&plan)
	fields := model.defaultReviewers()
	ctx, cancel, diags := r.data.withTimeout(ctx, "update", fields.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	planned, stated := setStrings(fields.Reviewers), setStrings(P(&state).defaultReviewers().Reviewers)
	held, err := r.write(ctx, model.parents(), stated, missingFrom(planned, stated), missingFrom(stated, planned))
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update the %s", r.name(model.parents())), err, r.data.credential))
		resp.Diagnostics.Append(r.setHeld(ctx, &resp.State, &plan, held)...)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(r.readBack(ctx, model)...)
}

// Delete removes every reviewer in the state; one already gone counts as removed.
func (r *defaultReviewersResource[M, P]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model := P(&state)
	fields := model.defaultReviewers()
	stated := setStrings(fields.Reviewers)
	summary := fmt.Sprintf("Cannot delete the %s", r.name(model.parents()))
	resp.Diagnostics.Append(r.data.deleteObject(ctx, fields.Timeouts.Delete, summary, func(ctx context.Context) error {
		_, err := r.write(ctx, model.parents(), stated, nil, stated)
		return err
	})...)
}

func (r *defaultReviewersResource[M, P]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.kind.importID.importState(ctx, req, resp)
}

func (r *defaultReviewersResource[M, P]) MoveState(context.Context) []resource.StateMover {
	return r.conversion.movers()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *defaultReviewersResource[M, P]) importForm() importID {
	return r.kind.importID
}

// write adds the reviewers in add, then removes those in remove, one call each in sorted order, and
// returns from as the calls that went well left it. A remove of a reviewer already gone counts as done.
func (r *defaultReviewersResource[M, P]) write(ctx context.Context, parents, from, add, remove []string) ([]string, error) {
	held := slices.Clone(from)
	for _, reviewer := range sorted(add) {
		if err := r.kind.add(ctx, r.data.client, parents, reviewer); err != nil {
			return held, fmt.Errorf("adding %s: %w", reviewer, err)
		}

		held = append(held, reviewer)
	}

	for _, reviewer := range sorted(remove) {
		if err := r.kind.remove(ctx, r.data.client, parents, reviewer); err != nil && !r.gone(err) {
			return held, fmt.Errorf("removing %s: %w", reviewer, err)
		}

		held = slices.DeleteFunc(held, func(kept string) bool {
			return kept == reviewer
		})
	}

	return held, nil
}

// gone reports whether a remove's error says the reviewer is not there, which counts as removed.
func (r *defaultReviewersResource[M, P]) gone(err error) bool {
	return errors.Is(err, client.ErrNotFound) || (r.kind.notAReviewer != nil && r.kind.notAReviewer(err))
}

// held returns the reviewers Bitbucket holds: those it lists, and those of stated the list leaves out
// that the kind's hidden still finds, which it returns as hidden too.
func (r *defaultReviewersResource[M, P]) held(ctx context.Context, parents, stated []string) ([]string, []string, error) {
	listed, err := r.kind.list(ctx, r.data.client, parents)
	if err != nil || r.kind.hidden == nil {
		return listed, nil, err
	}

	held := listed
	var hidden []string
	for _, reviewer := range missingFrom(stated, listed) {
		err := r.kind.hidden(ctx, r.data.client, parents, reviewer)
		if errors.Is(err, client.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("reading reviewer %s: %w", reviewer, err)
		}

		held = append(held, reviewer)
		hidden = append(hidden, reviewer)
	}

	return held, hidden, nil
}

// readBack reads the reviewers back after a write until Bitbucket holds the configured set.
func (r *defaultReviewersResource[M, P]) readBack(ctx context.Context, model P) diag.Diagnostics {
	fields := model.defaultReviewers()
	parents := model.parents()
	configured := setStrings(fields.Reviewers)
	_, _, diags := verifyWrite(
		ctx,
		r.data.verify,
		fields.Verify,
		r.name(parents),
		func(ctx context.Context) ([]string, error) {
			held, _, err := r.held(ctx, parents, configured)
			return held, err
		},
		func(held []string) checks {
			var c checks
			c.addString("reviewers", types.StringValue(strings.Join(sorted(configured), ", ")), strings.Join(sorted(held), ", "))

			return c
		},
	)

	return diags
}

// setHeld sets state to model with held as its reviewers.
func (r *defaultReviewersResource[M, P]) setHeld(ctx context.Context, state *tfsdk.State, model *M, held []string) diag.Diagnostics {
	reviewers, diags := types.SetValueFrom(ctx, types.StringType, nonNil(held))
	P(model).defaultReviewers().Reviewers = reviewers
	diags.Append(state.Set(ctx, model)...)

	return diags
}

// name names the set in messages: "default reviewers of repository acme/website".
func (r *defaultReviewersResource[M, P]) name(parents []string) string {
	return fmt.Sprintf("default reviewers of %s", r.parentName(parents))
}

// parentName names the repository or project: "repository acme/website".
func (r *defaultReviewersResource[M, P]) parentName(parents []string) string {
	return fmt.Sprintf("%s %s", r.kind.parent, strings.Join(parents, "/"))
}

// missingFrom returns the values of from that in lacks, in from's order.
func missingFrom(from, in []string) []string {
	var missing []string
	for _, value := range from {
		if !slices.Contains(in, value) {
			missing = append(missing, value)
		}
	}

	return missing
}
