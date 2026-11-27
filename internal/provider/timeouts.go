package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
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
