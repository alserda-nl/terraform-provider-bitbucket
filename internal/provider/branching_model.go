package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
	"github.com/alserda-nl/go-bitbucket-cloud/models"
)

// prefixLimit is the longest prefix the provider sends for a branch type.
const prefixLimit = 255

// branchTypeKinds are the four kinds of branch type, in the order the provider sends them.
//
//nolint:gochecknoglobals // a fixed table of Bitbucket's
var branchTypeKinds = []string{models.BranchTypeBugfix, models.BranchTypeFeature, models.BranchTypeHotfix, models.BranchTypeRelease}

// developmentTypes are the attribute types of the development branch.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var developmentTypes = map[string]attr.Type{
	"name":                  types.StringType,
	"use_mainbranch":        types.BoolType,
	"branch_does_not_exist": types.BoolType,
}

// productionTypes are the attribute types of the production branch.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var productionTypes = map[string]attr.Type{
	"enabled":               types.BoolType,
	"name":                  types.StringType,
	"use_mainbranch":        types.BoolType,
	"branch_does_not_exist": types.BoolType,
}

// branchTypeTypes are the attribute types of a branch type.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var branchTypeTypes = map[string]attr.Type{
	"kind":    types.StringType,
	"enabled": types.BoolType,
	"prefix":  types.StringType,
}

// branchTypeElement is the type of an element of the branch_type set.
//
//nolint:gochecknoglobals // a fixed table of the schema's
var branchTypeElement = types.ObjectType{AttrTypes: branchTypeTypes}

// branchingModelFields are the attributes every branching model resource has; its model embeds them
// next to those naming its repository or project. An argument left out stands for Bitbucket's default,
// which the provider sends.
type branchingModelFields struct {
	// Development is the development branch: an object of developmentTypes.
	Development types.Object `tfsdk:"development"`
	// Production is the production branch: an object of productionTypes.
	Production types.Object `tfsdk:"production"`
	// BranchType is a set of objects of branchTypeTypes.
	BranchType types.Set `tfsdk:"branch_type"`
	// DefaultBranchDeletion says whether a pull request's merge deletes its source branch by default.
	DefaultBranchDeletion types.Bool `tfsdk:"default_branch_deletion"`
	// resourceSettings are the model's verify and timeouts.
	resourceSettings
}

// modelBranchNames are what a model's documentation says of its branches: whose main branch
// use_mainbranch follows, and which names Bitbucket takes.
type modelBranchNames struct {
	// mainBranch is whose main branch use_mainbranch follows, such as "the repository's".
	mainBranch string
	// taken says which names Bitbucket takes for a branch.
	taken string
}

// branchingModelAttributes are the schema's attributes of branchingModelFields.
func branchingModelAttributes(names modelBranchNames) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"development": modelBranchAttribute("The branch that features are merged into. Left out, the main branch.", names, nil),
		"production": modelBranchAttribute("The branch that is deployed to production. Left out, off.", names, map[string]schema.Attribute{
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the model has a production branch. False by default. Bitbucket keeps a " +
					"`name` sent for a production branch that is off.",
				Optional: true,
				Computed: true,
			},
		}),
		"branch_type": branchTypeAttribute(),
		"default_branch_deletion": schema.BoolAttribute{
			MarkdownDescription: "Whether merging a pull request deletes its source branch by default. Left out, it " +
				"stays as Bitbucket has it: null until someone sets it.",
			Optional:      true,
			Computed:      true,
			PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
		},
	}
}

// modelBranchAttribute is the development or the production branch, with the attributes both have and
// those in more.
func modelBranchAttribute(description string, names modelBranchNames, more map[string]schema.Attribute) schema.Attribute {
	attributes := map[string]schema.Attribute{
		"name": schema.StringAttribute{
			MarkdownDescription: fmt.Sprintf("The branch's name, with `use_mainbranch` false. %s", names.taken),
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"use_mainbranch": schema.BoolAttribute{
			MarkdownDescription: fmt.Sprintf("Whether the branch is %s main branch. Left out, true when `name` is left "+
				"out and false otherwise.", names.mainBranch),
			Optional: true,
			Computed: true,
		},
		"branch_does_not_exist": schema.BoolAttribute{
			MarkdownDescription: "Accepted for configurations written for other providers; Bitbucket ignores it.",
			Optional:            true,
			DeprecationMessage:  "branch_does_not_exist does nothing, as Bitbucket ignores it: remove it.",
		},
	}
	maps.Copy(attributes, more)

	return schema.SingleNestedAttribute{
		MarkdownDescription: description,
		Optional:            true,
		Computed:            true,
		Attributes:          attributes,
	}
}

// branchTypeAttribute is the set of branch types.
func branchTypeAttribute() schema.Attribute {
	return schema.SetNestedAttribute{
		MarkdownDescription: "The branch types and their prefixes. A kind left out is on, with its kind and a slash as its " +
			"prefix, such as `feature/`. Bitbucket refuses an enabled type's prefix that is empty, holds a `*` or starts " +
			"another enabled type's prefix.",
		Optional: true,
		Computed: true,
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"kind": schema.StringAttribute{
					MarkdownDescription: fmt.Sprintf("Which branch type the element sets: %s.", codeList(branchTypeKinds)),
					Required:            true,
					Validators:          []validator.String{stringvalidator.OneOf(branchTypeKinds...)},
				},
				"enabled": schema.BoolAttribute{
					MarkdownDescription: "Whether the branch type is on. True by default.",
					Optional:            true,
					Computed:            true,
				},
				"prefix": schema.StringAttribute{
					MarkdownDescription: fmt.Sprintf("The prefix of the type's branches, at most %d characters. The kind and "+
						"a slash by default.", prefixLimit),
					Optional: true,
					Computed: true,
				},
			},
		},
	}
}

// addProblems adds to diags an error for each part of the model Bitbucket would refuse.
func (m branchingModelFields) addProblems(diags *diag.Diagnostics) {
	for _, problem := range m.branchProblems() {
		diags.AddAttributeError(path.Root(problem.attribute), "Invalid branch", problem.text)
	}
	for _, problem := range m.branchTypeProblems() {
		diags.AddAttributeError(path.Root("branch_type"), "Invalid branch type", problem)
	}
}

// planned sets in the plan what config leaves out at Bitbucket's defaults, and keeps state's branch
// types when they make the same four, so a model Bitbucket already holds plans nothing.
func (m *branchingModelFields) planned(config branchingModelFields, state *branchingModelFields) diag.Diagnostics {
	diags := m.withDefaults(config)
	if state != nil && m.makesTheBranchTypesOf(*state) {
		m.BranchType = state.BranchType
	}

	return diags
}

// branchingModelCalls read and write the branching model of one repository or project.
type branchingModelCalls struct {
	// what names the model in messages, such as "branching model of repository website".
	what string
	// get reads the model.
	get func(context.Context) (*models.BranchingModelSettings, error)
	// update writes the whole model and answers it.
	update func(context.Context, models.BranchingModelSettingsUpdate) (*models.BranchingModelSettings, error)
}

// write sends the whole model, again at settings' interval while Bitbucket answers 404, reads it back,
// and sets the default_branch_deletion the plan does not know. It returns the write's error.
func (m *branchingModelFields) write(ctx context.Context, data *providerData, calls branchingModelCalls, settings verifySettings, diags *diag.Diagnostics) error {
	update := m.update()
	written, err := callAgain(ctx, settings, calls.what, func() (*models.BranchingModelSettings, error) {
		return calls.update(ctx, update)
	})
	if err != nil {
		return err
	}

	answered, readDiags := verifyWriteOr(
		ctx,
		data.verify,
		m.Verify,
		calls.what,
		written,
		calls.get,
		func(model *models.BranchingModelSettings) checks {
			return modelChecks(update, model)
		},
	)
	diags.Append(readDiags...)

	if m.DefaultBranchDeletion.IsUnknown() {
		m.DefaultBranchDeletion = answeredDeletion(answered)
	}

	return nil
}

// putBackDefault puts back Bitbucket's default model unless it changed since the last read, as when
// another resource wrote it; default_branch_deletion stays, as Bitbucket ignores null.
func (m branchingModelFields) putBackDefault(ctx context.Context, data *providerData, calls branchingModelCalls) diag.Diagnostics {
	var diags diag.Diagnostics
	current, err := calls.get(ctx)
	if errors.Is(err, client.ErrNotFound) {
		return diags
	}
	if err != nil {
		diags.Append(callError(fmt.Sprintf("Cannot read the %s", calls.what), err, data.credential))
		return diags
	}

	// The state as a write would send it, against Bitbucket's model now.
	if changed := modelChecks(m.update(), current).differing(); len(changed) > 0 {
		tflog.Info(ctx, "left the branching model, as it changed since the last read", map[string]any{
			"model":   calls.what,
			"changed": changed.String(),
		})
		return diags
	}

	var defaults branchingModelFields
	_, err = calls.update(ctx, defaults.update())
	if err != nil && !errors.Is(err, client.ErrNotFound) {
		diags.Append(callError(fmt.Sprintf("Cannot put back the default %s", calls.what), err, data.credential))
	}

	return diags
}

// modelChecks compares what a write sent with Bitbucket's answer.
func modelChecks(sent models.BranchingModelSettingsUpdate, model *models.BranchingModelSettings) checks {
	var c checks
	for _, branch := range []struct {
		attribute string
		sent      *models.BranchingModelBranchUpdate
		answered  models.BranchingModelBranch
	}{
		{
			attribute: "development",
			sent:      sent.Development,
			answered:  model.Development,
		},
		{
			attribute: "production",
			sent:      sent.Production,
			answered:  model.Production,
		},
	} {
		c.addString(branch.attribute+".name", types.StringValue(valueOr(branch.sent.Name, "")), valueOr(branch.answered.Name, ""))
		if branch.sent.UseMainBranch != nil {
			c.addBool(branch.attribute+".use_mainbranch", types.BoolValue(*branch.sent.UseMainBranch), branch.answered.UseMainBranch)
		}
		if branch.sent.Enabled != nil {
			c.addBool(branch.attribute+".enabled", types.BoolValue(*branch.sent.Enabled), valueOr(branch.answered.Enabled, false))
		}
	}

	for _, sentType := range sent.BranchTypes {
		answered := models.BranchType{Kind: sentType.Kind}
		if i := slices.IndexFunc(model.BranchTypes, func(t models.BranchType) bool { return t.Kind == sentType.Kind }); i >= 0 {
			answered = model.BranchTypes[i]
		}

		c.addBool(fmt.Sprintf("branch_type %s enabled", sentType.Kind), types.BoolValue(sentType.Enabled), answered.Enabled)
		c.addString(fmt.Sprintf("branch_type %s prefix", sentType.Kind), types.StringValue(sentType.Prefix), answered.Prefix)
	}

	if sent.DefaultBranchDeletion != nil {
		c.addBool("default_branch_deletion", types.BoolValue(bool(*sent.DefaultBranchDeletion)), bool(valueOr(model.DefaultBranchDeletion, false)))
	}

	return c
}

// valueOr returns what pointer points at, or fallback when it is nil.
func valueOr[T any](pointer *T, fallback T) T {
	if pointer == nil {
		return fallback
	}

	return *pointer
}

// branchSettings are a development or production branch's configured arguments, null when left out.
type branchSettings struct {
	// enabled says whether a production branch is on.
	enabled types.Bool
	// name is the branch's name.
	name types.String
	// useMainBranch says whether the branch is the main branch.
	useMainBranch types.Bool
	// branchDoesNotExist is the argument Bitbucket ignores.
	branchDoesNotExist types.Bool
}

// branchSettingsOf reads a development or production object; a null or unknown object reads as nulls.
func branchSettingsOf(object types.Object) branchSettings {
	attributes := object.Attributes()
	settings := branchSettings{
		enabled:            types.BoolNull(),
		name:               types.StringNull(),
		useMainBranch:      types.BoolNull(),
		branchDoesNotExist: types.BoolNull(),
	}
	if value, ok := attributes["enabled"].(types.Bool); ok {
		settings.enabled = value
	}
	if value, ok := attributes["name"].(types.String); ok {
		settings.name = value
	}
	if value, ok := attributes["use_mainbranch"].(types.Bool); ok {
		settings.useMainBranch = value
	}
	if value, ok := attributes["branch_does_not_exist"].(types.Bool); ok {
		settings.branchDoesNotExist = value
	}

	return settings
}

// usesMainBranch returns use_mainbranch, or its default when left out: true when name is left out too.
func (s branchSettings) usesMainBranch() bool {
	if s.useMainBranch.IsNull() || s.useMainBranch.IsUnknown() {
		return s.name.IsNull()
	}

	return s.useMainBranch.ValueBool()
}

// plannedUseMainBranch returns use_mainbranch as the plan holds it: as configured, or its default.
func (s branchSettings) plannedUseMainBranch() types.Bool {
	if s.useMainBranch.IsNull() {
		return types.BoolValue(s.name.IsNull())
	}

	return s.useMainBranch
}

// branchUpdate is what a write sends for the branch, with enabled when the branch can be switched off.
func (s branchSettings) branchUpdate(withEnabled bool) *models.BranchingModelBranchUpdate {
	update := &models.BranchingModelBranchUpdate{UseMainBranch: new(s.usesMainBranch())}
	if !s.name.IsNull() {
		update.Name = new(s.name.ValueString())
	}
	if withEnabled {
		update.Enabled = new(s.enabled.ValueBool())
	}

	return update
}

// modelBranch is a model's development or production branch.
type modelBranch struct {
	// attribute is the branch's attribute.
	attribute string
	// settings are the branch's settings.
	settings branchSettings
	// on says whether the branch is on, as the development branch always is.
	on bool
}

// branches returns the model's development and production branches.
func (m branchingModelFields) branches() []modelBranch {
	return []modelBranch{
		{
			attribute: "development",
			settings:  branchSettingsOf(m.Development),
			on:        true,
		},
		{
			attribute: "production",
			settings:  branchSettingsOf(m.Production),
			on:        m.productionOn(),
		},
	}
}

// productionOn reports whether the configured production branch is on, which it is not by default.
func (m branchingModelFields) productionOn() bool {
	enabled := branchSettingsOf(m.Production).enabled

	return !enabled.IsNull() && !enabled.IsUnknown() && enabled.ValueBool()
}

// branchTypeValues returns the kind, enabled and prefix of a branch_type element, null when it has none.
func branchTypeValues(object types.Object) (types.String, types.Bool, types.String) {
	attributes := object.Attributes()
	kind, _ := attributes["kind"].(types.String)
	enabled, _ := attributes["enabled"].(types.Bool)
	prefix, _ := attributes["prefix"].(types.String)

	return kind, enabled, prefix
}

// configuredBranchType is a configured branch type with its defaults filled in.
type configuredBranchType struct {
	// kind is the type's kind.
	kind string
	// enabled is false only when configured so.
	enabled bool
	// prefix is the configured prefix, or the kind and a slash.
	prefix string
	// known says whether Terraform knows every configured value of the type.
	known bool
}

// branchTypes returns the configured branch types in the order configured, each with its defaults.
func (m branchingModelFields) branchTypes() []configuredBranchType {
	var configured []configuredBranchType
	for _, element := range m.BranchType.Elements() {
		object, ok := element.(types.Object)
		if !ok {
			continue
		}

		kind, enabled, prefix := branchTypeValues(object)
		typed := configuredBranchType{
			kind:    kind.ValueString(),
			enabled: enabled.IsNull() || enabled.ValueBool(),
			prefix:  defaultBranchType(kind.ValueString()).Prefix,
			known:   !kind.IsUnknown() && !enabled.IsUnknown() && !prefix.IsUnknown(),
		}
		if !prefix.IsNull() {
			typed.prefix = prefix.ValueString()
		}

		configured = append(configured, typed)
	}

	return configured
}

// makesTheBranchTypesOf reports whether the model makes the same four branch types as state, which may
// hold a kind the model leaves out at its default.
func (m branchingModelFields) makesTheBranchTypesOf(state branchingModelFields) bool {
	if m.BranchType.IsUnknown() || state.BranchType.IsNull() {
		return false
	}
	for _, typed := range m.branchTypes() {
		if !typed.known {
			return false
		}
	}

	return slices.Equal(m.allBranchTypes(), state.allBranchTypes())
}

// allBranchTypes returns the four branch types as a write sends them: as configured, or at the default.
func (m branchingModelFields) allBranchTypes() []models.BranchType {
	configured := make([]models.BranchType, 0, len(branchTypeKinds))
	for _, typed := range m.branchTypes() {
		configured = append(configured, models.BranchType{
			Enabled: typed.enabled,
			Kind:    typed.kind,
			Prefix:  typed.prefix,
		})
	}

	return withDefaultBranchTypes(configured)
}

// update is the whole model as a write sends it.
func (m branchingModelFields) update() models.BranchingModelSettingsUpdate {
	update := models.BranchingModelSettingsUpdate{
		BranchTypes: m.allBranchTypes(),
		Development: branchSettingsOf(m.Development).branchUpdate(false),
		Production:  branchSettingsOf(m.Production).branchUpdate(true),
	}
	if !m.DefaultBranchDeletion.IsNull() && !m.DefaultBranchDeletion.IsUnknown() {
		update.DefaultBranchDeletion = new(models.StringBool(m.DefaultBranchDeletion.ValueBool()))
	}

	return update
}

// branchProblem is a development or production branch Bitbucket would refuse.
type branchProblem struct {
	// attribute is the branch's attribute.
	attribute string
	// text says what Bitbucket would refuse.
	text string
}

// branchProblems returns what Bitbucket would refuse of the development branch, and of the production
// branch when it is on: use_mainbranch true next to a name, or false without one.
func (m branchingModelFields) branchProblems() []branchProblem {
	var problems []branchProblem
	for _, branch := range m.branches() {
		useMainBranch, name := branch.settings.useMainBranch, branch.settings.name
		if !branch.on || useMainBranch.IsNull() || useMainBranch.IsUnknown() || name.IsUnknown() {
			continue
		}

		switch {
		case useMainBranch.ValueBool() && !name.IsNull():
			problems = append(problems, branchProblem{attribute: branch.attribute, text: fmt.Sprintf(
				"%s has use_mainbranch true next to a name, which Bitbucket refuses: leave name out to follow the main "+
					"branch, or set use_mainbranch to false to name a branch.", branch.attribute)})
		case !useMainBranch.ValueBool() && name.IsNull():
			problems = append(problems, branchProblem{attribute: branch.attribute, text: fmt.Sprintf(
				"%s has use_mainbranch false without a name, which Bitbucket refuses: name the branch.", branch.attribute)})
		}
	}

	return problems
}

// branchTypeProblems returns what Bitbucket would refuse of the branch types: a kind twice, and of an
// enabled type a prefix that is empty, holds a *, is too long, or starts with another enabled type's.
func (m branchingModelFields) branchTypeProblems() []string {
	configured := m.branchTypes()
	if slices.ContainsFunc(configured, func(t configuredBranchType) bool { return !t.known }) {
		return nil
	}

	var problems []string
	for i, typed := range configured {
		if slices.ContainsFunc(configured[:i], func(earlier configuredBranchType) bool { return earlier.kind == typed.kind }) {
			problems = append(problems, fmt.Sprintf("branch_type names the kind %s twice.", typed.kind))
		}
	}

	var enabled []models.BranchType
	for _, sent := range m.allBranchTypes() {
		if !sent.Enabled {
			continue
		}

		switch {
		case sent.Prefix == "":
			problems = append(problems, fmt.Sprintf("The %s branch type is on with an empty prefix, which Bitbucket refuses.", sent.Kind))
		case strings.Contains(sent.Prefix, "*"):
			problems = append(problems, fmt.Sprintf("The %s branch type's prefix, %s, holds a *, which Bitbucket refuses.", sent.Kind, sent.Prefix))
		case utf8.RuneCountInString(sent.Prefix) > prefixLimit:
			problems = append(problems, fmt.Sprintf("The %s branch type's prefix has %d characters, more than %d.", sent.Kind, utf8.RuneCountInString(sent.Prefix), prefixLimit))
		}

		enabled = append(enabled, sent)
	}

	for _, typed := range enabled {
		for _, other := range enabled {
			// Two types with the same prefix are named once.
			same := typed.Prefix == other.Prefix && typed.Kind > other.Kind
			if typed.Kind != other.Kind && other.Prefix != "" && strings.HasPrefix(typed.Prefix, other.Prefix) && !same {
				problems = append(problems, fmt.Sprintf(
					"The %s branch type's prefix, %s, starts with the %s prefix %s, which Bitbucket refuses for two types that are on.",
					typed.Kind, typed.Prefix, other.Kind, other.Prefix,
				))
			}
		}
	}

	return problems
}

// answered sets the model from Bitbucket's answer, keeping branch_does_not_exist, which it ignores.
func (m *branchingModelFields) answered(model *models.BranchingModelSettings) diag.Diagnostics {
	var diags, objectDiags diag.Diagnostics
	m.Development, objectDiags = types.ObjectValue(developmentTypes, map[string]attr.Value{
		"name":                  answeredName(model.Development),
		"use_mainbranch":        types.BoolValue(model.Development.UseMainBranch),
		"branch_does_not_exist": branchSettingsOf(m.Development).branchDoesNotExist,
	})
	diags.Append(objectDiags...)

	m.Production, objectDiags = types.ObjectValue(productionTypes, map[string]attr.Value{
		"enabled":               types.BoolValue(valueOr(model.Production.Enabled, false)),
		"name":                  answeredName(model.Production),
		"use_mainbranch":        types.BoolValue(model.Production.UseMainBranch),
		"branch_does_not_exist": branchSettingsOf(m.Production).branchDoesNotExist,
	})
	diags.Append(objectDiags...)

	branchTypes, typesDiags := m.answeredBranchTypes(model.BranchTypes)
	diags.Append(typesDiags...)
	m.BranchType = branchTypes
	m.DefaultBranchDeletion = answeredDeletion(model)

	return diags
}

// answeredBranchTypes returns the branch types the state holds: the kinds it held, and any other that
// Bitbucket answers otherwise than its default, so a configuration naming some kinds plans nothing for
// the others.
func (m branchingModelFields) answeredBranchTypes(answered []models.BranchType) (types.Set, diag.Diagnostics) {
	held := map[string]bool{}
	for _, typed := range m.branchTypes() {
		held[typed.kind] = true
	}

	var elements []attr.Value
	var diags diag.Diagnostics
	for _, answer := range withDefaultBranchTypes(answered) {
		if !held[answer.Kind] && answer == defaultBranchType(answer.Kind) {
			continue
		}

		element, elementDiags := types.ObjectValue(branchTypeTypes, map[string]attr.Value{
			"kind":    types.StringValue(answer.Kind),
			"enabled": types.BoolValue(answer.Enabled),
			"prefix":  types.StringValue(answer.Prefix),
		})
		diags.Append(elementDiags...)
		elements = append(elements, element)
	}

	if len(elements) == 0 && m.BranchType.IsNull() {
		return types.SetNull(branchTypeElement), diags
	}

	set, setDiags := types.SetValue(branchTypeElement, elements)
	diags.Append(setDiags...)

	return set, diags
}

// defaultBranchType is a branch type as Bitbucket's default model has it: on, with its kind and a
// slash as its prefix.
func defaultBranchType(kind string) models.BranchType {
	return models.BranchType{
		Enabled: true,
		Kind:    kind,
		Prefix:  kind + "/",
	}
}

// withDefaultBranchTypes returns the four kinds in branchTypeKinds' order, each as answered, or at
// Bitbucket's default when the answer leaves it out.
func withDefaultBranchTypes(answered []models.BranchType) []models.BranchType {
	all := make([]models.BranchType, 0, len(branchTypeKinds))
	for _, kind := range branchTypeKinds {
		typed := defaultBranchType(kind)
		if i := slices.IndexFunc(answered, func(t models.BranchType) bool { return t.Kind == kind }); i >= 0 {
			typed = answered[i]
		}

		all = append(all, typed)
	}

	return all
}

// answeredName returns a branch's answered name, null when it has none.
func answeredName(branch models.BranchingModelBranch) types.String {
	return nullIfEmpty(valueOr(branch.Name, ""))
}

// answeredDeletion returns the answered default_branch_deletion, null until someone sets it.
func answeredDeletion(model *models.BranchingModelSettings) types.Bool {
	if model.DefaultBranchDeletion == nil {
		return types.BoolNull()
	}

	return types.BoolValue(bool(*model.DefaultBranchDeletion))
}

// withDefaults sets in the plan what config leaves out, at Bitbucket's defaults: the development branch
// on the main branch, production off, and a branch type on with its kind and a slash as its prefix.
func (m *branchingModelFields) withDefaults(config branchingModelFields) diag.Diagnostics {
	var diags, objectDiags diag.Diagnostics
	development := branchSettingsOf(config.Development)
	m.Development, objectDiags = types.ObjectValue(developmentTypes, map[string]attr.Value{
		"name":                  development.name,
		"use_mainbranch":        development.plannedUseMainBranch(),
		"branch_does_not_exist": development.branchDoesNotExist,
	})
	diags.Append(objectDiags...)
	if config.Development.IsUnknown() {
		m.Development = types.ObjectUnknown(developmentTypes)
	}

	production := branchSettingsOf(config.Production)
	enabled := production.enabled
	if enabled.IsNull() {
		enabled = types.BoolValue(false)
	}
	m.Production, objectDiags = types.ObjectValue(productionTypes, map[string]attr.Value{
		"enabled":               enabled,
		"name":                  production.name,
		"use_mainbranch":        production.plannedUseMainBranch(),
		"branch_does_not_exist": production.branchDoesNotExist,
	})
	diags.Append(objectDiags...)
	if config.Production.IsUnknown() {
		m.Production = types.ObjectUnknown(productionTypes)
	}

	branchTypes, typesDiags := plannedBranchTypes(config.BranchType)
	diags.Append(typesDiags...)
	m.BranchType = branchTypes

	return diags
}

// plannedBranchTypes returns the configured branch types with what each leaves out at its default.
func plannedBranchTypes(configured types.Set) (types.Set, diag.Diagnostics) {
	if configured.IsNull() || configured.IsUnknown() {
		return configured, nil
	}

	var diags diag.Diagnostics
	elements := make([]attr.Value, 0, len(configured.Elements()))
	for _, element := range configured.Elements() {
		object, ok := element.(types.Object)
		if !ok {
			continue
		}

		kind, enabled, prefix := branchTypeValues(object)
		if enabled.IsNull() {
			enabled = types.BoolValue(true)
		}
		switch {
		case !prefix.IsNull():
		case kind.IsUnknown():
			prefix = types.StringUnknown()
		default:
			prefix = types.StringValue(defaultBranchType(kind.ValueString()).Prefix)
		}

		planned, elementDiags := types.ObjectValue(branchTypeTypes, map[string]attr.Value{
			"kind":    kind,
			"enabled": enabled,
			"prefix":  prefix,
		})
		diags.Append(elementDiags...)
		elements = append(elements, planned)
	}

	set, setDiags := types.SetValue(branchTypeElement, elements)
	diags.Append(setDiags...)

	return set, diags
}

// drfaust92BranchingModel converts the blocks of DrFaust92's branching models into nested attributes,
// and its default_branch_deletion, null where the type has none.
func drfaust92BranchingModel(ctx context.Context, old drfaust92State) (branchingModelFields, diag.Diagnostics) {
	var diags diag.Diagnostics
	model := branchingModelFields{
		Development:           types.ObjectNull(developmentTypes),
		Production:            types.ObjectNull(productionTypes),
		DefaultBranchDeletion: old.BoolAt("default_branch_deletion"),
		resourceSettings:      noSettings(ctx),
	}

	if development := old.BlockAt("development"); development != nil {
		var objectDiags diag.Diagnostics
		model.Development, objectDiags = types.ObjectValue(developmentTypes, map[string]attr.Value{
			"name":                  development.StringAt("name"),
			"use_mainbranch":        development.BoolAt("use_mainbranch"),
			"branch_does_not_exist": trueOrNull(development.BoolAt("branch_does_not_exist")),
		})
		diags.Append(objectDiags...)
	}
	if production := old.BlockAt("production"); production != nil {
		var objectDiags diag.Diagnostics
		model.Production, objectDiags = types.ObjectValue(productionTypes, map[string]attr.Value{
			"enabled":               production.BoolAt("enabled"),
			"name":                  production.StringAt("name"),
			"use_mainbranch":        production.BoolAt("use_mainbranch"),
			"branch_does_not_exist": trueOrNull(production.BoolAt("branch_does_not_exist")),
		})
		diags.Append(objectDiags...)
	}

	branchTypes, typesDiags := drfaust92BranchTypes(old)
	diags.Append(typesDiags...)
	model.BranchType = branchTypes

	return model, diags
}

// drfaust92BranchTypes converts DrFaust92's branch_type blocks, null when it has none.
func drfaust92BranchTypes(old drfaust92State) (types.Set, diag.Diagnostics) {
	entries, _ := old["branch_type"].([]any)
	if len(entries) == 0 {
		return types.SetNull(branchTypeElement), nil
	}

	var diags diag.Diagnostics
	elements := make([]attr.Value, 0, len(entries))
	for _, entry := range entries {
		block, _ := entry.(map[string]any)
		typed := drfaust92State(block)
		element, elementDiags := types.ObjectValue(branchTypeTypes, map[string]attr.Value{
			"kind":    typed.StringAt("kind"),
			"enabled": typed.BoolAt("enabled"),
			"prefix":  typed.StringAt("prefix"),
		})
		diags.Append(elementDiags...)
		elements = append(elements, element)
	}

	set, setDiags := types.SetValue(branchTypeElement, elements)
	diags.Append(setDiags...)

	return set, diags
}
