package provider

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/alserda-nl/go-bitbucket-cloud/client"
)

// verifyWriteOr reads an object back as verifyWrite does, and returns the last object a read answered,
// or written when none did.
func verifyWriteOr[T any](
	ctx context.Context,
	providerVerify verifySettings,
	resourceVerify types.Object,
	what string,
	written T,
	read func(context.Context) (T, error),
	compare func(T) checks,
) (T, diag.Diagnostics) {
	last, answered, diags := verifyWrite(ctx, providerVerify, resourceVerify, what, read, compare)
	if !answered {
		return written, diags
	}

	return last, diags
}

// verifyWrite reads an object back after a create or an update until compare finds it as configured,
// at the provider's verify settings overridden by the resource's, and warns when the reads end first.
// It returns the last object a read answered, and whether one did. read must call the client with the
// ctx it is given, which sends each read once: the client's own retries would multiply the reads.
// The test resource's write, in helpers_test.go, shows how a resource calls it.
func verifyWrite[T any](
	ctx context.Context,
	providerVerify verifySettings,
	resourceVerify types.Object,
	what string,
	read func(context.Context) (T, error),
	compare func(T) checks,
) (T, bool, diag.Diagnostics) {
	var last T
	settings, diags := providerVerify.overriddenBy(ctx, resourceVerify)
	if diags.HasError() {
		return last, false, diags
	}

	var reads readBack
	err := client.Verify(
		ctx,
		func(ctx context.Context) (bool, error) {
			reads.count++
			object, err := read(ctx)
			reads.lastErr = err
			if err != nil {
				reads.notFound = reads.notFound || errors.Is(err, client.ErrNotFound)
				return false, err
			}

			last, reads.answered = object, true
			reads.differing = compare(object).differing()
			return len(reads.differing) == 0, nil
		},
		client.WithInterval(settings.interval),
		client.WithMaxAttempts(settings.maxAttempts),
	)

	tflog.Debug(ctx, "bitbucket reads after a write", map[string]any{
		"object":  what,
		"reads":   reads.count,
		"matched": err == nil,
	})
	if err != nil {
		diags.Append(reads.warning(what, err, settings))
	}

	return last, reads.answered, diags
}

// readBack is what the reads after a write found, for the warning when they end without a match.
type readBack struct {
	// count is how many reads there were.
	count int
	// answered says whether a read answered.
	answered bool
	// differing are the checks that differ in the last answer.
	differing checks
	// lastErr is the last read's own error, nil when it answered.
	lastErr error
	// notFound says whether Bitbucket answered a read that the object does not exist.
	notFound bool
}

// warning describes reads that ended before a match, as ended words their end: by the last answer's
// differences when a read answered, as an object not shown yet when a read found none, and otherwise
// by the last read's own error.
func (r readBack) warning(what string, verifyErr error, settings verifySettings) diag.Diagnostic {
	ended := r.ended(verifyErr, settings)

	switch {
	case r.answered:
		reads := "The reads ended"
		if r.lastErr != nil {
			reads = "The reads after it failed"
		}

		return diag.NewWarningDiagnostic(
			fmt.Sprintf("Bitbucket answers the %s with other values", what),
			fmt.Sprintf(
				"It was written, but the last answer to a read after the write showed:\n%s\n%s: %s.\n"+
					"The state keeps the configured values, and the next plan shows the difference if it stays.",
				r.differing,
				reads,
				ended,
			),
		)
	case r.notFound:
		return diag.NewWarningDiagnostic(
			fmt.Sprintf("Bitbucket does not show the %s yet", what),
			fmt.Sprintf(
				"It was written, but no read after the write found it: %s.\n"+
					"The state keeps the configured values, and the next plan reads it again. If Bitbucket still does not "+
					"show it then, that plan proposes creating it again: wait and plan again rather than apply it.",
				ended,
			),
		)
	default:
		return diag.NewWarningDiagnostic(
			fmt.Sprintf("Cannot read the %s back after the write", what),
			fmt.Sprintf(
				"It was written, but reading it back failed: %s.\n"+
					"The state keeps the configured values, and the next plan reads it again.",
				ended,
			),
		)
	}
}

// ended says how the reads ended: verifyErr from client.Verify, and the verify settings that allowed
// them when their count ran out.
func (r readBack) ended(verifyErr error, settings verifySettings) string {
	if r.count < settings.maxAttempts {
		return verifyErr.Error()
	}

	return fmt.Sprintf(
		"%v; verify.max_attempts of %d ran out, at a verify.interval of %s",
		verifyErr,
		settings.maxAttempts,
		settings.interval,
	)
}

// check is one configured attribute against Bitbucket's answer.
type check struct {
	// attribute is the attribute's name in the configuration.
	attribute string
	// configured is the configured value as the warning shows it, empty for a sensitive attribute.
	configured string
	// answered is Bitbucket's value as the warning shows it, empty for a sensitive attribute.
	answered string
	// differs says whether the two values differ.
	differs bool
	// sensitive says the check holds neither value, only whether they differ.
	sensitive bool
}

// checks are what a read of the object is compared with. A resource adds one per attribute its
// configuration sets; one it leaves out, or Terraform does not know yet, is not compared. Values are
// compared exactly as rendered, so a set, or a value Bitbucket normalises, needs a check of its own:
//
//	var c checks
//	c.addString("name", plan.Name, variable.Name)
//	c.addSensitiveString("value", plan.Value, variable.Value)
type checks []check

func (c *checks) addString(attribute string, configured types.String, answered string) {
	c.add(configured, shown(attribute, strconv.Quote(configured.ValueString()), strconv.Quote(answered)))
}

// addSensitiveString compares the two values at once and keeps only whether they differ, so no
// formatting of the check can show them.
func (c *checks) addSensitiveString(attribute string, configured types.String, answered string) {
	c.add(configured, check{
		attribute: attribute,
		differs:   configured.ValueString() != answered,
		sensitive: true,
	})
}

// addContent compares a file's content and shows each side by its size, as a file can be long.
func (c *checks) addContent(attribute string, configured types.String, answered []byte) {
	answeredSize := fmt.Sprintf("a file of %d bytes", len(answered))
	if len(answered) == len(configured.ValueString()) {
		answeredSize = fmt.Sprintf("another file of %d bytes", len(answered))
	}

	c.add(configured, check{
		attribute:  attribute,
		configured: fmt.Sprintf("a file of %d bytes", len(configured.ValueString())),
		answered:   answeredSize,
		differs:    configured.ValueString() != string(answered),
	})
}

func (c *checks) addBool(attribute string, configured types.Bool, answered bool) {
	c.add(configured, shown(attribute, strconv.FormatBool(configured.ValueBool()), strconv.FormatBool(answered)))
}

func (c *checks) addInt64(attribute string, configured types.Int64, answered int64) {
	c.add(configured, shown(attribute, strconv.FormatInt(configured.ValueInt64(), 10), strconv.FormatInt(answered, 10)))
}

// add appends next, unless the configuration leaves the attribute out or Terraform does not know it yet.
func (c *checks) add(configured attr.Value, next check) {
	if configured.IsNull() || configured.IsUnknown() {
		return
	}

	*c = append(*c, next)
}

// shown is a check that shows both values as rendered, and compares them so.
func shown(attribute, configured, answered string) check {
	return check{
		attribute:  attribute,
		configured: configured,
		answered:   answered,
		differs:    configured != answered,
	}
}

// differing returns the checks whose values differ.
func (c checks) differing() checks {
	var differ checks
	for _, check := range c {
		if check.differs {
			differ = append(differ, check)
		}
	}

	return differ
}

// String lists the checks, one a line, a sensitive one without its values:
//
//	name: configured "deploy", Bitbucket answered "Deploy"
//	value: differs from the configured value (sensitive)
func (c checks) String() string {
	lines := make([]string, 0, len(c))
	for _, check := range c {
		if check.sensitive {
			lines = append(lines, fmt.Sprintf("%s: differs from the configured value (sensitive)", check.attribute))
			continue
		}

		lines = append(lines, fmt.Sprintf("%s: configured %s, Bitbucket answered %s", check.attribute, check.configured, check.answered))
	}

	return strings.Join(lines, "\n")
}
