package httpapi

import "github.com/danielgtaylor/huma/v2"

// WithNoStore is operation middleware that keeps the response out of browser
// and proxy caches, for a public operation that answers account data, e.g.
// sign-in: the access check sets the header only for the others. It runs
// before input validation, so failures carry it too.
func WithNoStore(ctx huma.Context, next func(huma.Context)) {
	ctx.SetHeader("Cache-Control", "no-store")
	next(ctx)
}
