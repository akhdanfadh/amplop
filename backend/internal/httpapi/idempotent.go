package httpapi

// idempotent returns the extensions that mark a write a client may send
// again by itself after an answer it never got: the same request, its
// Idempotency-Key included where it takes one, saves nothing new and
// answers with what the first saved, as it stands now.
//
// DESIGN: The mark is stricter than RFC 9110's idempotent methods (section
// 9.2.2): a repeated PUT or DELETE changes nothing more, but may answer
// differently, e.g. 404 once deleted, which would report a done write as
// failed. A write without the mark is never repeated by the web app, so
// leaving it off is the safe mistake.
func idempotent() map[string]any {
	return map[string]any{"x-idempotent": true}
}
