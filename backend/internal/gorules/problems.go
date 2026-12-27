//go:build ruleguard

package gorules

import "github.com/quasilyte/go-ruleguard/dsl"

// failureWithoutCause reports a 5xx built without the error behind it, and a
// 4xx built with one.
//
// DESIGN: the log line of a request amplop failed says why, as err, so
// whoever runs amplop can tell a used-up quota from an outage. An error
// dropped where it becomes an answer is in no line. Not seen: a status, a
// nil, or the function itself held in a variable, a Problem written as a
// literal, and the calls inside httpapi, which builds its own 5xx.
func failureWithoutCause(m dsl.Matcher) {
	m.Import("amplop/internal/infra/httpapi")

	m.Match(`httpapi.NewProblem($status, $*_)`).
		Where(m["status"].Const && m["status"].Value.Int() >= 500).
		Report(`This problem drops the error behind it, so the log cannot say why the request failed. Build a 5xx with httpapi.NewFailure, which takes that error.`)

	m.Match(`httpapi.NewFailure(nil, $*_)`, `httpapi.ServiceBusy(nil)`).
		Report(`Pass the error behind this answer: the request's log line holds it as err.`)

	m.Match(`httpapi.NewFailure($_, $status, $*_)`).
		Where(m["status"].Const && m["status"].Value.Int() < 500).
		Report(`The request's log line holds this error, and the errors behind a 4xx were not checked for what their text holds. Build a 4xx with httpapi.NewProblem.`)
}
