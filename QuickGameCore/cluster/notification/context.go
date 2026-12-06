package notification

import "context"

type scopeKey struct{}

func inHandler(ctx context.Context) bool { return ctx.Value(scopeKey{}) != nil }
