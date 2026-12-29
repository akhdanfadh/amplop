package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/gin-gonic/gin"
)

const (
	// ProblemContentType is the media type of every problem (RFC 9457).
	ProblemContentType = "application/problem+json"
	// ProblemPrefix starts every problem type amplop defines.
	ProblemPrefix = Prefix + "/problems/"
	// notFoundType is the type of the 404 for an address no operation takes.
	notFoundType = ProblemPrefix + "not-found"
)

// InputError identifies rejected input without storing its value.
type InputError struct {
	Location string `json:"location"`
	Message  string `json:"message"`
}

// Problem defines both the JSON response and Huma's generated error schema.
// Schema tags follow https://huma.rocks/features/request-validation/.
type Problem struct {
	Type     string       `json:"type" format:"uri-reference"`
	Status   int          `json:"status" minimum:"100" maximum:"599"`
	Title    string       `json:"title"`
	Detail   string       `json:"detail"`
	Errors   []InputError `json:"errors,omitempty" nullable:"false" minItems:"1"`
	Instance string       `json:"instance,omitempty" format:"uri-reference"`

	// raw holds Huma's details of a 4xx, which normalizeError makes safe for
	// the client: never JSON, never logged.
	raw *huma.ErrorModel
	// cause is the error behind a 5xx or a 499, for the request's log line,
	// never JSON.
	cause error
	// timedOut marks a service-busy problem built from a request that timed
	// out, or by [ServiceBusy], whose retry is announced.
	timedOut bool
	// routine marks a problem clients meet in ordinary use, from [Routine].
	routine bool
	// mapped marks the entire public response as explicitly selected as safe.
	mapped bool
}

// Error supplies the standard Go error message for this problem.
func (p *Problem) Error() string { return p.Detail }

// GetStatus tells Huma which HTTP status to send.
func (p *Problem) GetStatus() int { return p.Status }

// ContentType selects the Problem Details media type for Huma responses.
func (p *Problem) ContentType(string) string { return ProblemContentType }

// NewProblem constructs an explicitly mapped problem with safe public text.
// HTTP handlers choose its type, status, and any safe input messages. A
// feature builds a 5xx with [NewFailure].
func NewProblem(status int, typ, title, detail string, inputs ...InputError) *Problem {
	return &Problem{Type: typ, Status: status, Title: title, Detail: detail, Errors: inputs, mapped: true}
}

// NewFailure constructs an explicitly mapped problem for a request amplop
// failed, a 5xx, with safe public text. cause is the error behind it, which
// the request's log line holds as err and the client never sees.
func NewFailure(cause error, status int, typ, title, detail string) *Problem {
	failure := NewProblem(status, typ, title, detail)
	failure.cause = cause
	return failure
}

// requestProblem supplies shared defaults for Huma and Gin failures by status.
// Business problems use [NewProblem] with their own type and status.
func requestProblem(status int) *Problem {
	switch status {
	case http.StatusBadRequest:
		return NewProblem(status, ProblemPrefix+"invalid-request", "Invalid request", "The request could not be read. Check its format.")
	case http.StatusNotFound:
		return NewProblem(status, notFoundType, "Not found", "The requested route or resource was not found.")
	case http.StatusMethodNotAllowed:
		return NewProblem(status, ProblemPrefix+"method-not-allowed", "Method not allowed", "This route does not support that request method.")
	case http.StatusNotAcceptable:
		return NewProblem(status, ProblemPrefix+"not-acceptable", "Response format not supported", "Ask for a JSON response.")
	case http.StatusRequestTimeout:
		return NewProblem(status, ProblemPrefix+"request-timeout", "Request timeout", "Receiving the request took too long.")
	case http.StatusRequestEntityTooLarge:
		return NewProblem(status, ProblemPrefix+"request-too-large", "Request too large", "The request body is too large.")
	case http.StatusUnsupportedMediaType:
		return NewProblem(status, ProblemPrefix+"unsupported-media-type", "Unsupported media type", "Send the request as JSON.")
	case http.StatusUnprocessableEntity:
		return NewProblem(status, ProblemPrefix+"validation-error", "Invalid request", "Correct the rejected request inputs.")
	default:
		return NewProblem(http.StatusInternalServerError, ProblemPrefix+"internal-error", "Internal error", "Something went wrong on our side.")
	}
}

// invalidEmailMessage corrects an email address field; the web app shows
// the same text for an address its own check refuses.
const invalidEmailMessage = "Enter an email address, like name@example.com."

// InvalidInput returns the 422 for inputs a handler refuses after Huma's
// own checks passed.
func InvalidInput(inputs ...InputError) *Problem {
	invalid := requestProblem(http.StatusUnprocessableEntity)
	invalid.Errors = inputs
	return invalid
}

// InvalidEmail returns the 422 for an address [emailaddress.Parse]
// rejects at location, e.g. "body.email".
func InvalidEmail(location string) *Problem {
	// Huma's own failure of an "idn-email" field reads the same (see
	// publicInputError), so the response does not depend on which check
	// rejected the address.
	return InvalidInput(InputError{Location: location, Message: invalidEmailMessage})
}

// Routine returns p marked as one that clients meet in ordinary use and
// answer by themselves, e.g. by sending the request again, so a 429 or a
// 5xx above 500 with it is logged at info, not as a warning. It changes no
// other status's level. A GET answered 503 updating has no line at all
// (toldState).
func Routine(p *Problem) *Problem {
	p.routine = true
	return p
}

// answeredKey names the [Problem] a request was answered with in its Gin
// context, where [withRequestLog] reads it.
type answeredKey struct{}

// answeredProblem returns the problem ctx's request was answered with, or
// the zero one for none.
func answeredProblem(ctx *gin.Context) Problem {
	if p, ok := ctx.Get(answeredKey{}); ok {
		return *p.(*Problem)
	}
	return Problem{}
}

// writeProblem writes an already-safe problem for Gin fallbacks and recovery,
// and keeps it for the request's log line. These paths bypass Huma's response
// transformer.
func writeProblem(ctx *gin.Context, p *Problem) {
	ctx.Set(answeredKey{}, p)
	body, err := json.Marshal(p)
	if err != nil {
		ctx.AbortWithStatus(p.Status)
		return
	}

	// Replace the failed handler's content type, e.g. text/html after a panic,
	// so the client recognizes the replacement body as Problem Details.
	ctx.Header("Content-Type", ProblemContentType)
	ctx.Data(p.Status, ProblemContentType, body)
	ctx.Abort()
}
