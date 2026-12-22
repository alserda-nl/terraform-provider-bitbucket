package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// pipelineScheduleType is the resource's type, the same as DrFaust92's.
const pipelineScheduleType = "bitbucket_pipeline_schedule"

// scheduledRefType is the only kind of reference Bitbucket schedules.
const scheduledRefType = "branch"

// selectorTypes are the attribute types of a schedule's selector.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var selectorTypes = map[string]attr.Type{
	"type":    types.StringType,
	"pattern": types.StringType,
}

// targetTypes are the attribute types of a schedule's target.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var targetTypes = map[string]attr.Type{
	"ref_name": types.StringType,
	"ref_type": types.StringType,
	"selector": types.ObjectType{AttrTypes: selectorTypes},
}

// pipelineScheduleModel is bitbucket_pipeline_schedule's arguments and attributes.
type pipelineScheduleModel struct {
	// Workspace is the workspace the repository is in.
	Workspace types.String `tfsdk:"workspace"`
	// Repository is the slug of the repository the schedule runs pipelines of.
	Repository types.String `tfsdk:"repository"`
	// Enabled says whether the schedule runs.
	Enabled types.Bool `tfsdk:"enabled"`
	// CronPattern is when the schedule runs, a Quartz cron pattern.
	CronPattern types.String `tfsdk:"cron_pattern"`
	// Target is the branch and the pipeline the schedule runs: an object of targetTypes.
	Target types.Object `tfsdk:"target"`
	// UUID is the schedule's UUID, in braces, by which the provider addresses it.
	UUID types.String `tfsdk:"uuid"`
	// resourceSettings are the schedule's verify and timeouts.
	resourceSettings
}

// The framework finds each of these interfaces by a type assertion, so this checks them at build time.
var _ interface {
	resource.ResourceWithConfigure
	resource.ResourceWithModifyPlan
	resource.ResourceWithImportState
	resource.ResourceWithMoveState
	resource.ResourceWithUpgradeState
} = (*pipelineScheduleResource)(nil)

// pipelineScheduleResource is bitbucket_pipeline_schedule.
type pipelineScheduleResource struct {
	// data is the provider's data: the client and the verify defaults.
	data *providerData
}

// newPipelineScheduleResource is bitbucket_pipeline_schedule.
func newPipelineScheduleResource() resource.Resource {
	return &pipelineScheduleResource{}
}

// scheduleImportID is the schedule's import id, DrFaust92's form too.
func scheduleImportID() importID {
	return importID{
		resourceType: pipelineScheduleType,
		parts: []importPart{
			{attribute: "workspace", slug: true},
			{attribute: "repository"},
			{attribute: "uuid", uuid: true},
		},
	}
}

func (r *pipelineScheduleResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = pipelineScheduleType
}

func (r *pipelineScheduleResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A schedule that runs a pipeline of a branch at the times its cron pattern gives. Bitbucket changes " +
			"only whether a schedule is enabled, so a new `cron_pattern` or `target` makes a new schedule. It takes the same " +
			"schedule twice, and at most 100 in a repository. An API token needs the scopes `read:pipeline:bitbucket` and " +
			"`write:pipeline:bitbucket`.",
		Version: schemaVersion,
		Attributes: withSettings(ctx, map[string]schema.Attribute{
			"workspace":  workspaceAttribute(),
			"repository": repositoryAttribute(),
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the schedule runs. Changing it turns the schedule on or off.",
				Required:            true,
			},
			"cron_pattern": schema.StringAttribute{
				MarkdownDescription: "When the schedule runs: a Quartz cron pattern of seconds, minutes, hours, day of month, month, " +
					"day of week and an optional year, with `?` in exactly one of the two days, such as `0 0 * * * ? *` for " +
					"every hour. Changing it makes a new schedule.",
				Required:      true,
				Validators:    []validator.String{quartzCron{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"target": targetAttribute(),
			"uuid": schema.StringAttribute{
				MarkdownDescription: "The schedule's UUID, in braces, which its import id ends in.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		}),
	}
}

// targetAttribute is the branch and the pipeline a schedule runs; a change replaces the schedule.
func targetAttribute() schema.Attribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "The branch and the pipeline the schedule runs. Bitbucket checks neither: it takes a branch or a " +
			"pipeline that does not exist. Changing it makes a new schedule.",
		Required:      true,
		PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplace()},
		Attributes: map[string]schema.Attribute{
			"ref_name": schema.StringAttribute{
				MarkdownDescription: "The branch's name.",
				Required:            true,
			},
			"ref_type": schema.StringAttribute{
				MarkdownDescription: "`branch`, the only kind of reference Bitbucket schedules.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(scheduledRefType)},
			},
			"selector": schema.SingleNestedAttribute{
				MarkdownDescription: "Which pipeline of the branch's pipelines file runs.",
				Required:            true,
				Attributes: map[string]schema.Attribute{
					"type": schema.StringAttribute{
						MarkdownDescription: "The section of the pipelines file that holds the pipeline, such as `custom` or `branches`.",
						Required:            true,
					},
					"pattern": schema.StringAttribute{
						MarkdownDescription: "The pipeline's name in that section, such as a custom pipeline's name.",
						Optional:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
				},
			},
		},
	}
}

func (r *pipelineScheduleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = withCredential(req.ProviderData, &resp.Diagnostics)
}

// ModifyPlan plans the provider's workspace where the configuration leaves it out.
func (r *pipelineScheduleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	planWorkspace(ctx, r.data, req, resp)
}

func (r *pipelineScheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan pipelineScheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	settings, diags := r.data.verify.overriddenBy(ctx, plan.Verify)
	resp.Diagnostics.Append(diags...)
	ctx, cancel, diags := r.data.withTimeout(ctx, "create", plan.Timeouts.Create)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository := plan.Workspace.ValueString(), plan.Repository.ValueString()
	request := models.PipelineScheduleRequest{
		CronPattern: plan.CronPattern.ValueString(),
		Enabled:     plan.Enabled.ValueBool(),
		Target:      targetRequest(plan.Target),
	}

	// The create goes out again while it answers 404, as a repository can straight after its create.
	created, err := callAgain(ctx, settings, plan.name(), func() (*models.PipelineSchedule, error) {
		return r.data.client.Pipelines.CreateSchedule(ctx, workspace, repository, request)
	})
	if err != nil {
		resp.Diagnostics.Append(repositoryCallError(fmt.Sprintf("Cannot create the %s", plan.name()), workspace, repository, err, settings, r.data.credential))
		return
	}

	plan.UUID = types.StringValue(created.UUID)
	resp.Diagnostics.Append(r.readBack(ctx, plan, created)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *pipelineScheduleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state pipelineScheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, repository, uuid := state.Workspace.ValueString(), state.Repository.ValueString(), state.UUID.ValueString()
	schedule, err := r.data.client.Pipelines.GetSchedule(ctx, workspace, repository, uuid)
	if errors.Is(err, client.ErrNotFound) {
		removeMissing(ctx, resp, "pipeline schedule", map[string]any{
			"workspace":  workspace,
			"repository": repository,
			"uuid":       uuid,
			"error":      err.Error(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot read pipeline schedule %s", uuid), err, r.data.credential))
		return
	}

	state.Enabled = types.BoolValue(schedule.Enabled)
	state.CronPattern = types.StringValue(schedule.CronPattern)
	state.Target = targetOf(schedule.Target)
	state.UUID = types.StringValue(schedule.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update turns the schedule on or off: a change of anything else Bitbucket holds replaces it.
func (r *pipelineScheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan pipelineScheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	only, diags := settingsOnly(ctx, req)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if only {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		return
	}

	ctx, cancel, diags := r.data.withTimeout(ctx, "update", plan.Timeouts.Update)
	defer cancel()
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.data.client.Pipelines.UpdateSchedule(ctx, plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.UUID.ValueString(),
		models.PipelineScheduleUpdate{Enabled: plan.Enabled.ValueBool()})
	if err != nil {
		resp.Diagnostics.Append(callError(fmt.Sprintf("Cannot update the %s", plan.name()), err, r.data.credential))
		return
	}

	resp.Diagnostics.Append(r.readBack(ctx, plan, updated)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *pipelineScheduleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state pipelineScheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := fmt.Sprintf("Cannot delete the %s", state.name())
	resp.Diagnostics.Append(r.data.deleteObject(ctx, state.Timeouts.Delete, summary, func(ctx context.Context) error {
		return r.data.client.Pipelines.DeleteSchedule(ctx, state.Workspace.ValueString(), state.Repository.ValueString(), state.UUID.ValueString())
	})...)
}

func (r *pipelineScheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scheduleImportID().importState(ctx, req, resp)
}

// MoveState moves DrFaust92's bitbucket_pipeline_schedule through a moved block.
func (r *pipelineScheduleResource) MoveState(context.Context) []resource.StateMover {
	return pipelineScheduleConversion().movers()
}

// UpgradeState converts DrFaust92's bitbucket_pipeline_schedule after a provider switch.
func (r *pipelineScheduleResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return pipelineScheduleConversion().upgraders()
}

// importForm returns the resource's import id form, for the documentation's test.
func (r *pipelineScheduleResource) importForm() importID {
	return scheduleImportID()
}

// readBack reads the schedule back after a write until it holds what was sent.
func (r *pipelineScheduleResource) readBack(ctx context.Context, plan pipelineScheduleModel, written *models.PipelineSchedule) diag.Diagnostics {
	workspace, repository, uuid := plan.Workspace.ValueString(), plan.Repository.ValueString(), plan.UUID.ValueString()
	sent := targetRequest(plan.Target)

	_, diags := verifyWriteOr(
		ctx,
		r.data.verify,
		plan.Verify,
		plan.name(),
		written,
		func(ctx context.Context) (*models.PipelineSchedule, error) {
			return r.data.client.Pipelines.GetSchedule(ctx, workspace, repository, uuid)
		},
		func(schedule *models.PipelineSchedule) checks {
			var c checks
			c.addBool("enabled", plan.Enabled, schedule.Enabled)
			c.addString("cron_pattern", plan.CronPattern, schedule.CronPattern)
			c.addString("target.ref_name", types.StringValue(sent.RefName), schedule.Target.RefName)
			c.addString("target.ref_type", types.StringValue(sent.RefType), schedule.Target.RefType)
			c.addString("target.selector.type", types.StringValue(sent.Selector.Type), schedule.Target.Selector.Type)
			c.addString("target.selector.pattern", types.StringValue(sent.Selector.Pattern), schedule.Target.Selector.Pattern)

			return c
		},
	)

	return diags
}

// name names the schedule in messages by its pattern and branch, such as
// "pipeline schedule 0 0 * * * ? * on main".
func (m pipelineScheduleModel) name() string {
	return fmt.Sprintf("pipeline schedule %s on %s", m.CronPattern.ValueString(), targetRequest(m.Target).RefName)
}

// targetRequest returns the target a create sends, from the target object.
func targetRequest(target types.Object) models.PipelineScheduleTarget {
	attributes := target.Attributes()
	selector, _ := attributes["selector"].(types.Object)
	selectorAttributes := selector.Attributes()

	return models.PipelineScheduleTarget{
		RefName: stringAttribute(attributes, "ref_name"),
		RefType: stringAttribute(attributes, "ref_type"),
		Selector: models.PipelineSelector{
			Type:    stringAttribute(selectorAttributes, "type"),
			Pattern: stringAttribute(selectorAttributes, "pattern"),
		},
	}
}

// targetOf returns the target object of Bitbucket's answer, the selector's pattern null without one.
func targetOf(target models.PipelineScheduleTarget) types.Object {
	return types.ObjectValueMust(targetTypes, map[string]attr.Value{
		"ref_name": types.StringValue(target.RefName),
		"ref_type": types.StringValue(target.RefType),
		"selector": types.ObjectValueMust(selectorTypes, map[string]attr.Value{
			"type":    types.StringValue(target.Selector.Type),
			"pattern": nullIfEmpty(target.Selector.Pattern),
		}),
	})
}

// stringAttribute returns the string attribute name of an object's attributes, empty when it is null or
// not known yet.
func stringAttribute(attributes map[string]attr.Value, name string) string {
	value, _ := attributes[name].(types.String)

	return value.ValueString()
}

// quartzCron refuses a cron pattern Bitbucket refuses, and one with spaces around it, which Bitbucket
// would store with them.
type quartzCron struct{}

func (quartzCron) Description(context.Context) string {
	return `a Quartz cron pattern of six or seven fields, with "?" in exactly one of day of month and day of week`
}

func (v quartzCron) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (quartzCron) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	pattern := req.ConfigValue.ValueString()
	if problem := cronProblem(pattern); problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid cron pattern", fmt.Sprintf(
			"%s is %q, which %s. Bitbucket takes a Quartz cron pattern of seconds, minutes, hours, day of month, month, "+
				`day of week and an optional year, with "?" in exactly one of the two days, such as "0 0 * * * ? *" for every hour.`,
			req.Path, pattern, problem,
		))
	}
}

// cronProblem says what keeps Bitbucket from taking pattern as configured, or nothing.
func cronProblem(pattern string) string {
	fields := strings.Fields(pattern)

	switch {
	case pattern != strings.TrimSpace(pattern):
		return "starts or ends with a space"
	case len(fields) != 6 && len(fields) != 7:
		return fmt.Sprintf("has %d fields", len(fields))
	case fields[3] == "?" && fields[5] == "?":
		return `has "?" in both day of month and day of week`
	case fields[3] != "?" && fields[5] != "?":
		return `has "?" in neither day of month nor day of week`
	default:
		return ""
	}
}

// pipelineScheduleConversion converts DrFaust92's bitbucket_pipeline_schedule: its target block with
// its selector block becomes the target object.
func pipelineScheduleConversion() drfaust92Conversion[pipelineScheduleModel] {
	return drfaust92Conversion[pipelineScheduleModel]{
		typeName:     pipelineScheduleType,
		identifiedBy: []string{"workspace", "repository", "uuid"},
		convert: func(ctx context.Context, old drfaust92State) (pipelineScheduleModel, diag.Diagnostics) {
			target := types.ObjectNull(targetTypes)
			if block := old.BlockAt("target"); block != nil {
				selector := types.ObjectNull(selectorTypes)
				if selectorBlock := block.BlockAt("selector"); selectorBlock != nil {
					selector = types.ObjectValueMust(selectorTypes, map[string]attr.Value{
						"type":    selectorBlock.StringAt("type"),
						"pattern": selectorBlock.StringAt("pattern"),
					})
				}

				target = types.ObjectValueMust(targetTypes, map[string]attr.Value{
					"ref_name": block.StringAt("ref_name"),
					"ref_type": block.StringAt("ref_type"),
					"selector": selector,
				})
			}

			return pipelineScheduleModel{
				Workspace:        old.WorkspaceAt("workspace"),
				Repository:       old.StringAt("repository"),
				Enabled:          old.BoolAt("enabled"),
				CronPattern:      old.StringAt("cron_pattern"),
				Target:           target,
				UUID:             old.StringAt("uuid"),
				resourceSettings: noSettings(ctx),
			}, nil
		},
	}
}
