package provider

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	providerschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// verifyDescription describes a verify setting, in the provider block and in a resource.
const verifyDescription = "How the provider waits for Bitbucket to show a write. It reads an object back after creating or " +
	"updating it until it answers as configured, every `interval`, at most `max_attempts` times, and paces its other waits " +
	"the same way, such as a create sent again while Bitbucket answers 404 for a parent made moments before. Bitbucket can " +
	"answer with an old version, or not at all, for a while after a write. " +
	"When the reads run out the provider warns and keeps the configured values in the state."

// verifySettings are the reads after a create or an update.
type verifySettings struct {
	// interval is the time between two reads.
	interval time.Duration
	// maxAttempts is how many reads at most.
	maxAttempts int
}

// verifyModel is a `verify = { interval, max_attempts }` setting, in the provider block or a resource.
type verifyModel struct {
	// Interval is the time between two reads, a Go duration such as "3s".
	Interval types.String `tfsdk:"interval"`
	// MaxAttempts is how many reads at most.
	MaxAttempts types.Int64 `tfsdk:"max_attempts"`
}

// defaultVerify reads every 3 seconds, at most 20 times: about a minute, as Bitbucket can take half a
// minute or more to show a new project.
func defaultVerify() verifySettings {
	return verifySettings{
		interval:    3 * time.Second,
		maxAttempts: 20,
	}
}

// overriddenBy returns s with what a verify setting sets; what it leaves out keeps s's value, and a
// null or unknown setting leaves s as it is. The provider's verify overrides the defaults, and a
// resource's overrides the provider's:
//
//	defaultVerify() overridden by verify = { max_attempts = 1 }  -> every 3s, at most 1 read
func (s verifySettings) overriddenBy(ctx context.Context, setting types.Object) (verifySettings, diag.Diagnostics) {
	if setting.IsNull() || setting.IsUnknown() {
		return s, nil
	}

	var model verifyModel
	diags := setting.As(ctx, &model, basetypes.ObjectAsOptions{})
	if diags.HasError() {
		return s, diags
	}

	if !model.Interval.IsNull() && !model.Interval.IsUnknown() {
		// The schema's validator has refused an interval that does not parse.
		if interval, err := time.ParseDuration(model.Interval.ValueString()); err == nil {
			s.interval = interval
		}
	}
	if !model.MaxAttempts.IsNull() && !model.MaxAttempts.IsUnknown() {
		s.maxAttempts = int(model.MaxAttempts.ValueInt64())
	}

	return s, nil
}

// unknownVerify reports whether Terraform does not know a verify setting yet, or one of its values.
func unknownVerify(setting types.Object) bool {
	if setting.IsUnknown() {
		return true
	}

	for _, value := range setting.Attributes() {
		if value.IsUnknown() {
			return true
		}
	}

	return false
}

// refuseUnknownVerify adds an error when Terraform does not know the provider block's verify yet, or
// one of its values: the provider is configured before anything is created.
func refuseUnknownVerify(diags *diag.Diagnostics, setting types.Object) {
	if !unknownVerify(setting) {
		return
	}

	diags.AddAttributeError(
		path.Root("verify"),
		"Unknown verify",
		"verify depends on something Terraform has not created yet; set a value it knows.",
	)
}

// intervalDescription describes verify's interval, with the default.
func intervalDescription() string {
	return fmt.Sprintf("The time between two reads, such as `%s`, the default, or `500ms`.", defaultVerify().interval)
}

// maxAttemptsDescription describes verify's max_attempts, with the default.
func maxAttemptsDescription() string {
	return fmt.Sprintf(
		"How many reads at most, %d by default. With 1, the provider reads once, right after the write, and never waits.",
		defaultVerify().maxAttempts,
	)
}

// intervalValidators check verify's interval, in the provider block and in a resource.
func intervalValidators() []validator.String {
	return []validator.String{nonNegativeDuration{}}
}

// maxAttemptsValidators check verify's max_attempts, in the provider block and in a resource: at
// least one read, and few enough to fit an int on a 32-bit build.
func maxAttemptsValidators() []validator.Int64 {
	return []validator.Int64{
		int64validator.AtLeast(1),
		int64validator.AtMost(math.MaxInt32),
	}
}

// providerVerifyAttribute is the provider block's verify setting.
func providerVerifyAttribute() providerschema.Attribute {
	return providerschema.SingleNestedAttribute{
		MarkdownDescription: fmt.Sprintf("%s A resource's own `verify` overrides it.", verifyDescription),
		Optional:            true,
		Attributes: map[string]providerschema.Attribute{
			"interval": providerschema.StringAttribute{
				MarkdownDescription: intervalDescription(),
				Optional:            true,
				Validators:          intervalValidators(),
			},
			"max_attempts": providerschema.Int64Attribute{
				MarkdownDescription: maxAttemptsDescription(),
				Optional:            true,
				Validators:          maxAttemptsValidators(),
			},
		},
	}
}

// nonNegativeDuration accepts a Go duration of 0 or more, such as "3s" or "500ms".
type nonNegativeDuration struct{}

func (nonNegativeDuration) Description(context.Context) string {
	return "a duration of 0 or more, such as 3s or 500ms"
}

func (v nonNegativeDuration) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (nonNegativeDuration) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	duration, err := time.ParseDuration(req.ConfigValue.ValueString())
	if err != nil || duration < 0 {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid duration",
			fmt.Sprintf("%q is not a duration of 0 or more, such as 3s or 500ms.", req.ConfigValue.ValueString()),
		)
	}
}
