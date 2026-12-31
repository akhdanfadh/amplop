package httpapi

import (
	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/util/access"
)

// levels are the access levels an operation's group gives it, in the order
// [New] makes their groups.
var levels = []access.Level{access.Public, access.Session, access.Member, access.Admin}

// levelStamp is the access level an operation's group gives it. Only this
// package makes one, so an operation's level is one of [levels] or none.
type levelStamp struct{ level access.Level }

// addGroups makes one group per level. Each group stamps its operations
// with its level and runs the three checks before their handlers.
func (a *API) addGroups(limiter *rateLimiter) {
	a.groups = make(map[access.Level]huma.API, len(levels))
	for _, level := range levels {
		group := huma.NewGroup(a.api)
		group.UseSimpleModifier(func(op *huma.Operation) { a.stamp(op, level) })

		// Floods are refused before the access check and body parsing, and
		// a request of a kind the operation does not answer, e.g. an image,
		// before the access check reads its session.
		group.UseMiddleware(withRateLimit(limiter), withFetchDest(), withAccess(a.api, a.checker, level))
		a.groups[level] = group
	}
}

// requireOpen panics once registration has closed: what it adds, named
// what, would miss the closing pass.
func (a *API) requireOpen(what string) {
	if a.closed.Load() {
		panic("httpapi: " + what + " added after the API was served or exported")
	}
}

// stamp gives op level, and a session's security requirement when level
// needs one. It panics once registration has closed.
func (a *API) stamp(op *huma.Operation, level access.Level) {
	if a.closed.Load() {
		panic("httpapi: " + op.OperationID + " registered after the API was served or exported")
	}

	// NOTE: Huma v2.41.0 runs a group's modifiers twice per registration,
	// for the document and for the router; its docs give no count. So
	// this only assigns, and the result is the same either way.
	if op.Metadata == nil {
		op.Metadata = map[string]any{}
	}
	op.Metadata[accessKey] = levelStamp{level: level}
	if level != access.Public {
		op.Security = []map[string][]string{{SessionScheme: {}}}
	}
}

// Public returns the group of operations anyone may call.
func (a *API) Public() huma.API {
	return a.groups[access.Public]
}

// Session returns the group of operations any live session may call, also one
// that maintenance keeps out.
func (a *API) Session() huma.API {
	return a.groups[access.Session]
}

// Member returns the group of operations the session of anyone who may use
// amplop now may call: not one that maintenance keeps out.
func (a *API) Member() huma.API {
	return a.groups[access.Member]
}

// Admin returns the group of operations only an administrator may call.
func (a *API) Admin() huma.API {
	return a.groups[access.Admin]
}
