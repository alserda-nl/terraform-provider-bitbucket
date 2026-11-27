package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// defaultTimeout bounds a create, an update or a delete, its reads included, unless timeouts sets
// another: long enough that normally the reads, not the timeout, end a wait.
const defaultTimeout = 5 * time.Minute

// timeoutOf is the method of a resource's timeouts that gives one operation's limit, such as
// plan.Timeouts.Create: the configured duration, or the default it is handed.
type timeoutOf func(context.Context, time.Duration) (time.Duration, diag.Diagnostics)

// withTimeout bounds ctx by the timeout timeouts sets for one operation, named by setting, or by
// defaultTimeout, and refuses one of zero or less. A request still running when it ends fails, and
// reads still running end as reads that ran out; both say which setting ran out:
//
//	ctx, cancel, diags := withTimeout(ctx, "create", plan.Timeouts.Create)
func withTimeout(ctx context.Context, setting string, timeout timeoutOf) (context.Context, context.CancelFunc, diag.Diagnostics) {
	limit, diags := timeout(ctx, defaultTimeout)
	if limit <= 0 {
		diags.AddAttributeError(
			path.Root("timeouts").AtName(setting),
			"Invalid timeout",
			fmt.Sprintf("timeouts.%s is %s; a timeout must be more than 0, such as 10m.", setting, limit),
		)
	}

	ctx, cancel := context.WithTimeoutCause(ctx, limit, fmt.Errorf("timeouts.%s of %s ran out", setting, limit))

	return ctx, cancel, diags
}

// positiveTimeout refuses a timeout of 0 or less when Terraform validates the configuration, so it
// never reaches the state, where it would fail the next operation it bounds, a destroy included.
type positiveTimeout struct{}

func (positiveTimeout) Description(context.Context) string {
	return "a duration of more than 0, such as 10m"
}

func (v positiveTimeout) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (positiveTimeout) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	// A value that is not a duration is the timeouts library's own validator's to refuse.
	duration, err := time.ParseDuration(req.ConfigValue.ValueString())
	if err == nil && duration <= 0 {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid timeout",
			fmt.Sprintf("%s is %s; a timeout must be more than 0, such as 10m.", req.Path, duration),
		)
	}
}
