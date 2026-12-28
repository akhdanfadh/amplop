package httpapi

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/util/access"
)

// sharedProblem is a problem an operation answers from outside its own
// handler: a middleware's refusal, Huma's while it reads the request, the
// one [configureErrors] makes of a handler's unexpected error, or updating,
// which a copy that is not ready answers in the operation's place. A
// handler may return one too, e.g. [Unauthenticated] or [ServiceBusy].
type sharedProblem struct {
	problem *Problem
	// listed reports whether a request to op can be answered with the
	// problem. It calls the same check the sender makes: the middleware's,
	// e.g. [withAccess]'s, or, for a problem Huma sends while reading the
	// request, the same condition on op that Huma tests. A copy that is not
	// ready does not know the operations, so the rule for updating is written
	// here alone. It is nil for a problem that answers only requests no
	// operation takes, also on a ready copy.
	listed func(op *huma.Operation) bool
	// summary is a short text saying when the problem is sent: its
	// example's summary, and the description of the response it answers
	// alone.
	summary string
	// answeredBy says which requests it answers, in the API overview's
	// Problem types table.
	answeredBy string
}

// sharedProblems returns every shared problem with the rule that lists it
// on an operation: the kit's own, with refusals, the access check's, after
// its 401.
func sharedProblems(refusals []sharedProblem) []sharedProblem {
	shared := []sharedProblem{
		{requestProblem(http.StatusBadRequest), readsBody,
			"The body is missing or cannot be read as JSON.", "Operations with a body"},
		{Unauthenticated(), needsSession,
			unauthenticatedDescription, "Operations that need a session"},
	}
	shared = append(shared, refusals...)
	return append(shared, []sharedProblem{
		{crossOriginProblem(), func(op *huma.Operation) bool { return crossOriginChecked(op.Method) },
			"The write comes from another site, or names no source.", "Writes"},
		{fetchDestProblem(), everyOperation,
			"A browser loads the answer as something this operation does not answer.", "Every operation"},
		{requestProblem(http.StatusRequestTimeout), readsBody,
			"Receiving the body took too long.", "Operations with a body"},
		{requestProblem(http.StatusRequestEntityTooLarge), readsBody,
			"The body is too large.", "Operations with a body"},
		{requestProblem(http.StatusUnsupportedMediaType), readsBody,
			"The body is not sent as JSON.", "Operations with a body"},
		{requestProblem(http.StatusUnprocessableEntity), mayRefuseInput,
			"An input is refused, e.g. one that breaks its schema.", "Operations with a body or checked parameters"},
		{tooManyRequestsProblem(), rateLimited,
			rateLimitCause, "Writes that need no session"},
		{requestProblem(http.StatusInternalServerError), everyOperation,
			"Something unexpected failed on amplop's side.", "Every operation"},
		{serviceBusyProblem(), everyOperation,
			"The request's time ran out.", "Every operation"},
		{updatingProblem(), func(op *huma.Operation) bool { return op.OperationID != healthOperation },
			"The copy is starting or updating the database, and did not handle the request.", "Every operation but Check Health"},
		// Gin answers these for a request no operation takes.
		{problem: requestProblem(http.StatusNotFound), answeredBy: "Addresses no operation takes"},
		{problem: requestProblem(http.StatusMethodNotAllowed), answeredBy: "Methods an address does not take"},
	}...)
}

// AddRefusal documents p, a refusal of the [Checker], on every operation
// at one of the levels listedAt: summary says when it is sent, and
// answeredBy which operations list it, in the API overview's Problem types
// table. Call it before the first [API.Handler] or [API.OpenAPI] call: a
// call after it panics.
func (a *API) AddRefusal(p *Problem, listedAt []access.Level, summary, answeredBy string) {
	a.requireOpen(p.Type)
	listed := func(op *huma.Operation) bool { return slices.Contains(listedAt, operationAccess(op)) }
	a.refusals = append(a.refusals, sharedProblem{p, listed, summary, answeredBy})
}

// mixedDescription describes a response that holds several shared problems
// and none of the operation's own; each example's summary says when it is
// sent.
const mixedDescription = "Refused for one of the reasons its examples show."

// sharedAlsoDescription ends the description of an operation's own
// response that shared problems join, whose own text names only its own
// causes.
const sharedAlsoDescription = "Or for one of the reasons its other examples show."

// everyOperation reports true for any operation: [withFetchDest],
// [configureErrors]' unexpected error, and [withTimeout]'s deadline reach
// each one.
func everyOperation(*huma.Operation) bool { return true }

// readsBody reports whether Huma reads a body for op, and so can refuse
// it with 400, 408, 413, or 415. Huma 2.41.0 reads one only for an
// operation with a request body (huma.go, Register).
func readsBody(op *huma.Operation) bool { return op.RequestBody != nil }

// mayRefuseInput reports whether Huma can refuse op's input with 422: a
// body that breaks its schema, or a parameter. Huma 2.41.0 checks
// parameters against their schemas unless
// [huma.Operation.SkipValidateParams] is set; a parameter that does not
// parse is refused even then, so an operation that sets it takes only
// strings, which always parse.
func mayRefuseInput(op *huma.Operation) bool {
	return op.RequestBody != nil || (len(op.Parameters) > 0 && !op.SkipValidateParams)
}

// exampleName names a problem's example after its type, e.g.
// crossOriginRequest for cross-origin-request.
func exampleName(p *Problem) string {
	words := strings.Split(strings.TrimPrefix(p.Type, ProblemPrefix), "-")
	for i := 1; i < len(words); i++ {
		words[i] = upperFirst(words[i])
	}
	return strings.Join(words, "")
}

// responseName names the shared response of a problem after its type, e.g.
// InternalError for internal-error.
func responseName(p *Problem) string {
	return upperFirst(exampleName(p))
}

// upperFirst returns word, a problem type's ASCII word, with its first
// letter in upper case.
func upperFirst(word string) string {
	if word == "" {
		return word
	}
	return strings.ToUpper(word[:1]) + word[1:]
}

// documentSharedProblems lists on each operation every status a problem of
// shared, from [sharedProblems], gives it by its rule, and removes the
// default response Huma adds.
// A status only one shared problem answers, and the operation does not
// answer itself, refers to that problem's response in
// components/responses. Any other status is written in the operation:
// its own problems, and each shared one as a reference to an example in
// components/examples, named after its type and summarized there. The
// response keeps the operation's own description, followed by
// [sharedAlsoDescription], or is described by [mixedDescription] when the
// operation does not answer the status itself. Call it once, after every
// operation is registered, before [registerProblemTypes]. It panics on an
// operation whose own example would take a shared example's name, or
// whose own response at a shared status is no problem.
//
// DESIGN: listing every status keeps the contract exact, so a client and
// a check against it know which failures an operation can answer. The
// references keep the shared problems written once, and leave an
// operation's own responses as it set them.
func documentSharedProblems(api huma.API, shared []sharedProblem) {
	doc := api.OpenAPI()
	if doc.Components.Responses == nil {
		doc.Components.Responses = map[string]*huma.Response{}
	}
	if doc.Components.Examples == nil {
		doc.Components.Examples = map[string]*huma.Example{}
	}
	for _, op := range operations(doc) {
		// NOTE: Huma 2.41.0 gives an operation registered with one response
		// or none a default response of its own (defineErrors in huma.go).
		delete(op.Responses, "default")

		var statuses []string
		byStatus := map[string][]sharedProblem{}
		for _, s := range shared {
			if s.listed == nil || !s.listed(op) {
				continue
			}
			status := strconv.Itoa(s.problem.Status)
			if byStatus[status] == nil {
				statuses = append(statuses, status)
			}
			byStatus[status] = append(byStatus[status], s)
		}

		for _, status := range statuses {
			problems := byStatus[status]
			own, answered := op.Responses[status]
			if !answered && len(problems) == 1 {
				op.Responses[status] = sharedResponse(api, problems[0])
				continue
			}
			if answered {
				own.Description += " " + sharedAlsoDescription
			} else {
				own = problemResponses(api, problems[0].problem.Status)[status]
				own.Description = mixedDescription
				op.Responses[status] = own
			}
			addSharedExamples(api, op, own, problems)
		}
	}
}

// sharedResponse returns a reference to s's response in components/responses,
// adding the response there the first time.
func sharedResponse(api huma.API, s sharedProblem) *huma.Response {
	name := responseName(s.problem)
	components := api.OpenAPI().Components.Responses
	if _, ok := components[name]; !ok {
		status := strconv.Itoa(s.problem.Status)
		response := problemResponses(api, s.problem.Status)[status]
		response.Description = s.summary
		response.Content[ProblemContentType].Examples = map[string]*huma.Example{
			exampleName(s.problem): sharedExample(api, s),
		}
		components[name] = response
	}
	return &huma.Response{Ref: "#/components/responses/" + name}
}

// sharedExample returns a reference to s's example in components/examples,
// adding the example there, with its summary, the first time.
func sharedExample(api huma.API, s sharedProblem) *huma.Example {
	name := exampleName(s.problem)
	components := api.OpenAPI().Components.Examples
	if _, ok := components[name]; !ok {
		components[name] = &huma.Example{Summary: s.summary, Value: s.problem}
	}
	return &huma.Example{Ref: "#/components/examples/" + name}
}

// addSharedExamples adds each of problems to response, op's own response
// at their status, as an example beside op's own. An own example set alone
// moves among the examples, named after its type.
func addSharedExamples(api huma.API, op *huma.Operation, response *huma.Response, problems []sharedProblem) {
	media := response.Content[ProblemContentType]
	if media == nil {
		panic(fmt.Sprintf("httpapi: %s answers %d with no problem, which shared problems answer too", op.OperationID, problems[0].problem.Status))
	}
	if media.Examples == nil {
		media.Examples = map[string]*huma.Example{}
	}
	if media.Example != nil {
		p, ok := media.Example.(*Problem)
		if !ok {
			panic(fmt.Sprintf("httpapi: %s's example of status %d is no problem", op.OperationID, problems[0].problem.Status))
		}
		media.Examples[exampleName(p)] = &huma.Example{Value: p}
		media.Example = nil
	}
	for _, s := range problems {
		name := exampleName(s.problem)
		if _, taken := media.Examples[name]; taken {
			panic(fmt.Sprintf("httpapi: %s's own example %q takes a shared problem's name: name it in Examples instead", op.OperationID, name))
		}
		media.Examples[name] = sharedExample(api, s)
	}
}
