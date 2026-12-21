// Package reqctx carries per-request metadata (request ID, client IP, user
// agent, client type) in a context.Context, so services and the audit log can
// read it without depending on the HTTP framework.
package reqctx

import "context"

// Client types, from the X-Client request header.
const (
	ClientWeb    = "web"
	ClientMobile = "mobile"
)

// Meta is the request metadata. Every field may be empty outside an HTTP request.
type Meta struct {
	RequestID string
	IP        string
	UserAgent string
	Client    string
}

type ctxKey struct{}

// With returns a copy of ctx carrying m.
func With(ctx context.Context, m Meta) context.Context {
	return context.WithValue(ctx, ctxKey{}, m)
}

// From returns the metadata stored in ctx, or a zero Meta with Client "web".
func From(ctx context.Context) Meta {
	if m, ok := ctx.Value(ctxKey{}).(Meta); ok {
		return m
	}
	return Meta{Client: ClientWeb}
}
