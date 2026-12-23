//go:build ruleguard

// Package gorules holds amplop's own lint rules, which gocritic's
// ruleguard check reads. .golangci.yml says how each rule is proved.
package gorules

import (
	"strings"

	"github.com/quasilyte/go-ruleguard/dsl"
)

// mailService reports whether a value is a mail feature's service: a
// pointer to a type named Service in a package under internal/mail.
//
// NOTE: ruleguard's docs state neither the form a type prints in nor
// that a filter may call the strings package; both are known from runs.
// If the printed form changes, no call matches, and the calls in
// mailapi's callwithoutmember_test.go fail the lint run. If the strings
// call is refused, the rule file does not load and the lint run stops.
func mailService(ctx *dsl.VarFilterContext) bool {
	name := ctx.Type.String()
	return strings.HasPrefix(name, "*amplop/internal/mail/") && strings.HasSuffix(name, ".Service")
}

// callWithoutMember reports a call from a mail handler into a mail service
// that takes a context and passes no member after it.
//
// DESIGN: A handler holds a feature's whole service, and with it the
// methods a job or another feature calls. Those trust their caller: most
// take an account's or a message's ID and do not ask whose it is. A method
// without a context reads nothing stored and is let through. The rule does
// not check which member a call passes: a handler takes it from the
// checked session. Not seen either: a job's step that takes the member,
// e.g. search.Service.RebuildOwner, which a handler could then run beside
// the job that must be the only writer; a method kept in a variable, a
// context of a named type, both arguments coming from one call, a method
// reached through an interface or a type parameter or as a method
// expression, a struct that embeds the service, the service dereferenced
// or held as a value or through a type alias, and a service whose type is
// not named Service.
func callWithoutMember(m dsl.Matcher) {
	m.Import("amplop/internal/util/memberid")

	m.Match(`$service.$_($ctx, $member, $*_)`).
		Where(m.File().PkgPath.Matches(`^amplop/internal/mail/mailapi$`) &&
			m["service"].Filter(mailService) &&
			m["ctx"].Type.Is(`context.Context`) &&
			!m["member"].Type.Is(`memberid.ID`)).
		Report(`This call passes no member, so the method does not ask whose mail it reads or changes: a job or another feature calls it. A mail handler calls only methods that take the signed-in member as the argument after the context.`)

	m.Match(`$service.$_($ctx)`).
		Where(m.File().PkgPath.Matches(`^amplop/internal/mail/mailapi$`) &&
			m["service"].Filter(mailService) &&
			m["ctx"].Type.Is(`context.Context`)).
		Report(`This call passes no member, so the method does not ask whose mail it reads or changes: a job or another feature calls it. A mail handler calls only methods that take the signed-in member as the argument after the context.`)
}
