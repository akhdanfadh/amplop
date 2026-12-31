package httpapi

import "strings"

// The API overview is three texts of the kit around two an area may add: an
// example of input errors, at the end of overviewWrites, and a rule its writes
// share, after it. Each text describes the kit's own rules; an example inside
// one names a feature only in passing.
const (
	overviewErrors = `## Errors

Errors use application/problem+json. The HTTP status describes the broad
failure; type identifies the specific problem. The body includes type,
status, title, and detail. Quote the X-Request-ID response header when
reporting a failure.

Each operation lists every status it may answer, with examples of its
problems. A problem sent from outside the operation's own work, e.g. a
refused session or a request that timed out, is defined once under
components and referenced; Problem types below says which requests each
one answers. A route that matches no operation answers 404, or 405
with the route's methods in the Allow header.

A client that closed only its sending side may still receive 499, which
no operation lists; treat it as any unknown 4xx, a 400.

Write requests require Sec-Fetch-Site or Origin. Command-line clients can
send an Origin matching the request's target.

A browser request a route does not answer, e.g. an image naming an API
address, answers 403 with type fetch-destination-refused; the browser's
Sec-Fetch-Dest header says what it loads the answer as. Requests without
that header, e.g. from the command line, pass.`

	overviewWrites = `The server checks every write itself. Where it refuses some actions on some
items, the item lists the ones it accepts now in allowedActions, e.g. a
member's deactivate and reactivate, which an administrator's account lacks;
offer only those. A listed action can still be refused when the item changed
since it was read; the refusal's type says why. Ignore values you don't know.

Writes that need no session, such as sign-in, also limit how fast one client
can send each of them. Past that limit they answer 429 with type
too-many-requests and Retry-After, before reading the request body.

A request still waiting when its time runs out, e.g. for a busy resource,
answers 503 with type service-busy and Retry-After. A write may have taken
effect before the time ran out.

While amplop starts, which includes updating its database, every address
under /api but Check Health's answers 503 with type updating and Retry-After,
also one no operation has. The request was not handled, so nothing was read
or changed, and any request may be sent again. A page load of any such address
but Check Readiness's gets a page with the same status that loads the address
again once amplop is ready.

A write marked x-idempotent may be sent again by the client itself after a
503 service-busy or an answer it never got: the same request, its
Idempotency-Key included, saves nothing new and answers with what the first
saved, as it stands now. Repeat no other write by itself, a PUT or DELETE
included: its repeat may answer differently, e.g. 404 once deleted. The one
exception is a problem whose description here says that the request was not
handled, e.g. updating.

Input errors can include an errors list with field locations and safe
correction messages.`

	overviewEnd = `Use the actual HTTP status for request decisions. Handle unfamiliar problem
types by showing their safe detail. An intermediary, such as a proxy, may
return an error without a Problem Details body.
`
)

// DescribeInputExample adds text, an example of a 422 with input errors,
// to the API overview, after the sentence on input errors. It panics when
// called twice, or after the first [API.Handler] or [API.OpenAPI] call.
func (a *API) DescribeInputExample(text string) {
	a.requireOpen("the input example")
	if a.inputExample != "" {
		panic("httpapi: the input example was added twice")
	}
	a.inputExample = text
}

// DescribeWrites adds text, a paragraph on a rule several of an area's writes
// share, to the API overview, after the kit's own rules on writes. It panics
// when called twice, or after the first [API.Handler] or [API.OpenAPI] call.
func (a *API) DescribeWrites(text string) {
	a.requireOpen("the paragraph on writes")
	if a.writesText != "" {
		panic("httpapi: the paragraph on writes was added twice")
	}
	a.writesText = text
}

// overview returns the API overview, with what an area added.
func (a *API) overview() string {
	var text strings.Builder
	text.WriteString(overviewErrors)
	text.WriteString("\n\n" + overviewWrites)
	if a.inputExample != "" {
		text.WriteString(" " + a.inputExample)
	}
	if a.writesText != "" {
		text.WriteString("\n\n" + a.writesText)
	}
	text.WriteString("\n\n" + overviewEnd)
	return text.String()
}
