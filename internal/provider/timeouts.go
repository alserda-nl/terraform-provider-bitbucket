package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// defaultTimeout bounds a create, an update or a delete, its reads included, unless timeouts sets
// another. rate_limit_timeout comes on top of it: normally the reads, not the timeout, end a wait.
const defaultTimeout = 5 * time.Minute

// timeoutOf is the method of a resource's timeouts that gives one operation's limit, such as
// plan.Timeouts.Create: the configured duration, or the default it is handed.
type timeoutOf func(context.Context, time.Duration) (time.Duration, diag.Diagnostics)

// withTimeout bounds ctx by the resource's timeout for one operation, such as plan.Timeouts.Create for
// the setting "create", or by the default when none is set. A request still running when it ends
// fails, and reads still running end as reads that ran out, which name the setting:
//
//	ctx, cancel, diags := r.data.withTimeout(ctx, "create", plan.Timeouts.Create)
func (d *providerData) withTimeout(ctx context.Context, setting string, timeout timeoutOf) (context.Context, context.CancelFunc, diag.Diagnostics) {
	// The waits after a 429 count here too, and the client should give up first: its error says what to do.
	limit, diags := timeout(ctx, defaultTimeout+d.rateLimitTimeout)
	ctx, cancel := context.WithTimeoutCause(ctx, limit, timeoutRanOut{setting: setting, limit: limit})

	return ctx, cancel, diags
}

// timeoutRanOut is the cause withTimeout gives its context: it names the setting that ran out, and
// matches context.DeadlineExceeded, as the error of a context without a cause does.
type timeoutRanOut struct {
	// setting is the operation's timeout setting, such as "create".
	setting string
	// limit is how long the setting allowed.
	limit time.Duration
}

func (e timeoutRanOut) Error() string {
	return fmt.Sprintf("timeouts.%s of %s ran out", e.setting, e.limit)
}

// Is makes errors.Is(err, context.DeadlineExceeded) true.
func (timeoutRanOut) Is(target error) bool {
	return target == context.DeadlineExceeded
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
