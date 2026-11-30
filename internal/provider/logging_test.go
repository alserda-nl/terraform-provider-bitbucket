package provider

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/slogtest"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflogtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTflogHandler_WritesEachLineAtItsLevel(t *testing.T) {
	var output bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &output)
	logger := slog.New(tflogHandler{})

	logger.LogAttrs(
		ctx,
		slog.LevelDebug,
		"bitbucket request",
		slog.String("method", "GET"),
		slog.Duration("duration", 182*time.Millisecond),
		slog.Int("status", 200),
	)
	logger.LogAttrs(ctx, slog.LevelWarn, "bitbucket request", slog.Int("status", 503))
	logger.LogAttrs(ctx, slog.LevelInfo, "an info line")
	logger.LogAttrs(ctx, slog.LevelError, "an error line")

	lines, err := tflogtest.MultilineJSONDecode(&output)
	require.NoError(t, err)
	require.Len(t, lines, 4)

	assert.Equal(t, "debug", lines[0]["@level"])
	assert.Equal(t, "bitbucket request", lines[0]["@message"])
	assert.Equal(t, "GET", lines[0]["method"])
	assert.Equal(t, "182ms", lines[0]["duration"], "a duration reads as text")
	assert.InDelta(t, 200, lines[0]["status"], 0)

	assert.Equal(t, "warn", lines[1]["@level"])
	assert.Equal(t, "info", lines[2]["@level"])
	assert.Equal(t, "error", lines[3]["@level"])
}

func TestTflogHandler_KeepsAttributesAndGroups(t *testing.T) {
	var output bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &output)
	at := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	logger := slog.New(tflogHandler{}).With(slog.String("workspace", "acme")).WithGroup("request")

	logger.LogAttrs(
		ctx,
		slog.LevelDebug,
		"line",
		slog.String("path", "/2.0/x"),
		slog.Group("timing", slog.Time("at", at)),
	)

	lines, err := tflogtest.MultilineJSONDecode(&output)
	require.NoError(t, err)
	require.Len(t, lines, 1)

	assert.Equal(t, "acme", lines[0]["workspace"])
	assert.Equal(t, "/2.0/x", lines[0]["request.path"])
	assert.Equal(t, "2020-01-01T00:00:00Z", lines[0]["request.timing.at"])
}

func TestTflogHandler_WithGroupWithoutANameAddsNone(t *testing.T) {
	handler := tflogHandler{prefix: "request."}

	assert.Equal(t, handler, handler.WithGroup(""))
}

func TestTflogHandler_KeepsSlogsHandlerContract(t *testing.T) {
	var output *bytes.Buffer
	timed := new(bool)

	slogtest.Run(
		t,
		func(t *testing.T) slog.Handler {
			output = &bytes.Buffer{}
			return testLogContext{
				Handler: tflogHandler{},
				ctx:     tflogtest.RootLogger(t.Context(), output),
				timed:   timed,
			}
		},
		func(t *testing.T) map[string]any {
			lines, err := tflogtest.MultilineJSONDecode(output)
			require.NoError(t, err)
			require.Len(t, lines, 1)

			// tflog writes its own time on every line, which tflogtest leaves out: this stands in for it.
			result := map[string]any{}
			if *timed {
				result[slog.TimeKey] = "written by tflog"
			}

			for key, value := range lines[0] {
				switch key {
				case "@level":
					result[slog.LevelKey] = value
				case "@message":
					result[slog.MessageKey] = value
				case "@module":
				default:
					nest(result, strings.Split(key, "."), value)
				}
			}

			return result
		},
	)
}

// testLogContext hands its handler a context that carries tflog's test logger, which slogtest's
// lines lack, and notes whether the last record had a time.
type testLogContext struct {
	// Handler is the handler under test.
	slog.Handler
	// ctx carries tflog's test logger.
	ctx context.Context
	// timed is set when the last record had a time.
	timed *bool
}

func (h testLogContext) Handle(_ context.Context, record slog.Record) error {
	*h.timed = !record.Time.IsZero()
	return h.Handler.Handle(h.ctx, record)
}

func (h testLogContext) WithAttrs(attributes []slog.Attr) slog.Handler {
	h.Handler = h.Handler.WithAttrs(attributes)
	return h
}

func (h testLogContext) WithGroup(name string) slog.Handler {
	h.Handler = h.Handler.WithGroup(name)
	return h
}

// nest sets value in fields under keys, a group's keys in a map of its own, as slogtest reads them:
// "request", "timing", "at" gives fields["request"]["timing"]["at"].
func nest(fields map[string]any, keys []string, value any) {
	for _, key := range keys[:len(keys)-1] {
		group, ok := fields[key].(map[string]any)
		if !ok {
			group = map[string]any{}
			fields[key] = group
		}
		fields = group
	}

	fields[keys[len(keys)-1]] = value
}
