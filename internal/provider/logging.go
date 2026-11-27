package provider

import (
	"context"
	"log/slog"
	"maps"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// tflogHandler writes the client's log lines to Terraform's log, each at its own level, where TF_LOG
// and TF_LOG_PROVIDER show them; client.WithLogger says what the client logs and at which level:
//
//	[DEBUG] provider.terraform-provider-bitbucket: bitbucket request: attempt=1 duration=182ms method=GET path=/2.0/workspaces/acme status=200
type tflogHandler struct {
	// fields are the attributes WithAttrs gave every line.
	fields map[string]any
	// prefix goes in front of the attributes of a group WithGroup opened, such as "request.".
	prefix string
}

func (tflogHandler) Enabled(context.Context, slog.Level) bool {
	return true
}

func (h tflogHandler) Handle(ctx context.Context, record slog.Record) error {
	fields := make(map[string]any, len(h.fields)+record.NumAttrs())
	maps.Copy(fields, h.fields)

	record.Attrs(func(attribute slog.Attr) bool {
		addField(fields, h.prefix, attribute)
		return true
	})

	switch {
	case record.Level >= slog.LevelError:
		tflog.Error(ctx, record.Message, fields)
	case record.Level >= slog.LevelWarn:
		tflog.Warn(ctx, record.Message, fields)
	case record.Level >= slog.LevelInfo:
		tflog.Info(ctx, record.Message, fields)
	default:
		tflog.Debug(ctx, record.Message, fields)
	}

	return nil
}

func (h tflogHandler) WithAttrs(attributes []slog.Attr) slog.Handler {
	fields := make(map[string]any, len(h.fields)+len(attributes))
	maps.Copy(fields, h.fields)

	for _, attribute := range attributes {
		addField(fields, h.prefix, attribute)
	}

	return tflogHandler{fields: fields, prefix: h.prefix}
}

func (h tflogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}

	return tflogHandler{fields: h.fields, prefix: h.prefix + name + "."}
}

// addField adds an attribute to a line's fields under its name, a group's members under
// "group.member", and a duration or a time as text rather than a number. An empty one adds nothing.
func addField(fields map[string]any, prefix string, attribute slog.Attr) {
	if attribute.Equal(slog.Attr{}) {
		return
	}

	value := attribute.Value.Resolve()

	switch value.Kind() {
	case slog.KindGroup:
		if attribute.Key != "" {
			prefix += attribute.Key + "."
		}

		for _, member := range value.Group() {
			addField(fields, prefix, member)
		}
	case slog.KindDuration:
		fields[prefix+attribute.Key] = value.Duration().String()
	case slog.KindTime:
		fields[prefix+attribute.Key] = value.Time().Format(time.RFC3339Nano)
	default:
		fields[prefix+attribute.Key] = value.Any()
	}
}
