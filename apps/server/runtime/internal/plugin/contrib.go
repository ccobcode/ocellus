package plugin

import (
	"context"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

func textOr(t contrib.Text, s string) contrib.Text {
	if t.IsZero() {
		return contrib.TextOf(s)
	}
	return t
}

func withLocaleParam(ctx context.Context, params map[string]any) map[string]any {
	if l := contrib.LocaleOf(ctx); l != "" {
		params["locale"] = l
	}
	return params
}
