package logger

import (
	"context"
	"log/slog"
	"sort"
	"strings"
)

type fieldsKey struct{}

// WithFields attaches structured correlation fields to ctx. Later calls merge
// with earlier fields (a later value for the same key wins), so middleware can
// add identity after request setup.
func WithFields(ctx context.Context, attrs ...any) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	next := make(map[string]any)
	for k, v := range fieldsFromContext(ctx) {
		next[k] = v
	}
	for i := 0; i+1 < len(attrs); i += 2 {
		key, ok := attrs[i].(string)
		if !ok || strings.TrimSpace(key) == "" {
			continue
		}
		next[key] = attrs[i+1]
	}
	return context.WithValue(ctx, fieldsKey{}, next)
}

// From returns base (or slog.Default when base is nil) enriched with the
// correlation fields attached to ctx.
func From(ctx context.Context, base *slog.Logger) *slog.Logger {
	if base == nil {
		base = slog.Default()
	}
	if ctx == nil {
		return base
	}
	fields := fieldsFromContext(ctx)
	if len(fields) == 0 {
		return base
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	attrs := make([]any, 0, len(keys)*2)
	for _, key := range keys {
		attrs = append(attrs, key, fields[key])
	}
	return base.With(attrs...)
}

func fieldsFromContext(ctx context.Context) map[string]any {
	if ctx == nil {
		return nil
	}
	if fields, ok := ctx.Value(fieldsKey{}).(map[string]any); ok {
		return fields
	}
	return nil
}

// MaskNumber masks the leading characters of a phone/extension number while
// preserving trailing digits for correlation. Longer numbers keep the last
// four digits; numbers of six or fewer characters keep the last two (for
// example 1001 -> **01) so short extensions stay distinguishable without
// logging the full number.
func MaskNumber(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if len(runes) == 1 {
		return "*"
	}
	keep := 4
	if len(runes) <= 6 {
		keep = 2
	}
	if keep >= len(runes) {
		keep = len(runes) - 1
	}
	masked := len(runes) - keep
	return strings.Repeat("*", masked) + string(runes[len(runes)-keep:])
}

// MaskSecret replaces any credential-like value with a fixed marker.
func MaskSecret(value string) string {
	if value == "" {
		return ""
	}
	return "***"
}
