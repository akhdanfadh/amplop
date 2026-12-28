package server_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/search"
	"amplop/internal/server/servertest"
	"amplop/internal/testkit/deployguide"
)

// Every success answer with a JSON body is an object whose one property,
// data, is required. A body that is not JSON, e.g. a message's HTML, has
// no properties to hold.
func TestContractData(t *testing.T) {
	spec := servertest.Spec(t)

	bodies := 0
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			for status, response := range op.Responses.Map() {
				if !strings.HasPrefix(status, "2") {
					continue
				}
				require.NotNil(t, response.Value, "%s (%s %s) answers %s", op.OperationID, method, path, status)
				for name, media := range response.Value.Content {
					mediaType, _, err := mime.ParseMediaType(name)
					require.NoError(t, err, "%s (%s %s) answers %s as %q", op.OperationID, method, path, status, name)
					// JSON, or a type built on it (RFC 6839).
					if mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
						continue
					}
					bodies++
					require.NotNil(t, media.Schema, "%s (%s %s) answers %s with no schema", op.OperationID, method, path, status)
					schema := media.Schema.Value
					assert.Equal(t, []string{"data"}, slices.Sorted(maps.Keys(schema.Properties)),
						"%s (%s %s) answers %s with a body that is not data alone: return it with httpapi.Data", op.OperationID, method, path, status)
					assert.Equal(t, []string{"data"}, schema.Required,
						"%s (%s %s) answers %s with a body that does not require data: return it with httpapi.Data", op.OperationID, method, path, status)
				}
			}
		}
	}
	assert.NotZero(t, bodies, "the contract has no JSON success body: the test reads it wrongly")
}

// Every answer of every operation declares Cache-Control: no-store as
// required, so the spec check holds each answer to it.
func TestContractNoStore(t *testing.T) {
	spec := servertest.Spec(t)

	responses := 0
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			for status, response := range op.Responses.Map() {
				responses++
				header := response.Value.Headers["Cache-Control"]
				require.NotNil(t, header, "%s (%s %s) answers %s without Cache-Control", op.OperationID, method, path, status)
				assert.True(t, header.Value.Required, "%s (%s %s) answers %s with Cache-Control optional", op.OperationID, method, path, status)
				assert.Equal(t, []any{"no-store"}, header.Value.Schema.Value.Enum, "%s (%s %s) answers %s with another Cache-Control", op.OperationID, method, path, status)
			}
		}
	}
	assert.NotZero(t, responses, "the contract has no response: the test reads it wrongly")
}

// Every refusal for too many requests that the contract shows has a row in
// the operator's guide, with the words the person reads, and the guide has no
// row for another. An operation must show one, but the flood guard's is
// enough: a second one it leaves out is not seen here.
func TestContractDeployGuide(t *testing.T) {
	spec := servertest.Spec(t)

	details := map[string]string{} // by problem type
	add := func(example any) {
		if problem, ok := example.(map[string]any); ok {
			problemType, detail := problem["type"].(string), problem["detail"].(string)
			if earlier, ok := details[problemType]; ok {
				assert.Equal(t, earlier, detail, "two operations word %s differently, and the guide has one row for it", problemType)
			}
			details[problemType] = detail
		}
	}
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			response := op.Responses.Value("429")
			if response == nil {
				continue
			}
			for _, media := range response.Value.Content {
				assert.True(t, media.Example != nil || len(media.Examples) > 0, "%s answers 429 and shows no example", op.OperationID)
				add(media.Example)
				for _, example := range media.Examples {
					add(example.Value.Value)
				}
			}
		}
	}

	// What the web app shows of the problems it does not answer with their
	// own words. The code that decides it is in web/src/features/mail: for a
	// search, retry in useSearchResults (conversations/search.ts); for a sync,
	// syncNotice (connected-accounts/text.ts) and checkRefusal
	// (conversations/text.ts).
	webShows := map[string]string{
		httpapi.ProblemPrefix + "searches-running": "usually nothing: the web app tries again by itself",
		httpapi.ProblemPrefix + "sync-throttled":   "in Connected accounts, that the account was checked moments ago; in the inbox nothing, as a check is running",
	}
	require.NotEmpty(t, details, "the contract has no 429: the test reads it wrongly")
	var inGuide []string // the problem types the guide has a row for
	for _, row := range deployguide.Rows(t) {
		if name, ok := strings.CutPrefix(row.InLog, "problem="); ok {
			inGuide = append(inGuide, httpapi.ProblemPrefix+name)
		}
	}
	assert.ElementsMatch(t, slices.Collect(maps.Keys(details)), inGuide, "the contract's refusals, and the guide's rows")
	for problemType, detail := range details {
		if shown, ok := webShows[problemType]; ok {
			detail = shown
		}
		row := deployguide.Limit(t, "problem="+strings.TrimPrefix(problemType, httpapi.ProblemPrefix))
		assert.Equal(t, detail, row.PersonSees, problemType)
	}
}

// Every allowedActions names its values, so a client can draw one control
// per value; the spec check refuses a value outside them.
func TestContractAllowedActions(t *testing.T) {
	spec := servertest.Spec(t)

	lists := 0
	for name, schema := range spec.Components.Schemas {
		actions := schema.Value.Properties["allowedActions"]
		if actions == nil {
			continue
		}
		lists++
		assert.NotEmpty(t, actions.Value.Items.Value.Enum, "%s lists allowedActions without their values", name)
	}
	assert.NotZero(t, lists, "no schema has allowedActions: the test reads the contract wrongly")
}

// publicOperations are the operations anyone may call, by operation ID, each
// with the security it lists: one list of cookies for each way to call it.
// createSession takes no cookie, or that of the session it replaces.
// createSessionWithCode takes the cookie of the challenge the password step
// started, alone or with that of the session it replaces. The others take none.
var publicOperations = map[string][][]string{
	"getHealth":                {},
	"getReady":                 {},
	"getSetupStatus":           {},
	"createFirstAdmin":         {},
	"createSession":            {nil, {httpapi.SessionScheme}},
	"createSessionWithCode":    {{"challengeCookie"}, {"challengeCookie", httpapi.SessionScheme}},
	"getRegistration":          {},
	"requestRegistrationLink":  {},
	"redeemRegistrationLink":   {},
	"requestPasswordResetLink": {},
	"redeemPasswordResetLink":  {},
	"redeemEmailVerification":  {},
}

// Every operation but [publicOperations] lists the session cookie as its
// one security scheme, so a client knows to sign in first; each public one
// lists what it does. An operation registered public by mistake, or a
// public one registered signed-in, shows here, whatever its tests call it
// as.
func TestContractSession(t *testing.T) {
	spec := servertest.Spec(t)

	public := map[string]bool{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			schemes := [][]string{}
			if op.Security != nil {
				for _, requirement := range *op.Security {
					schemes = append(schemes, slices.Sorted(maps.Keys(requirement)))
				}
			}
			want, ok := publicOperations[op.OperationID]
			if !ok {
				want = [][]string{{httpapi.SessionScheme}}
			}
			public[op.OperationID] = ok
			assert.Equal(t, want, schemes, "%s (%s %s)", op.OperationID, method, path)
		}
	}
	for id := range publicOperations {
		assert.True(t, public[id], "%s is no operation of the contract", id)
	}
}

// The session cookie is documented as the credential it is: a key a browser
// sends in the cookie the server sets.
func TestContractSessionScheme(t *testing.T) {
	spec := servertest.Spec(t)

	scheme := spec.Components.SecuritySchemes[httpapi.SessionScheme]

	require.NotNil(t, scheme)
	assert.Equal(t, "apiKey", scheme.Value.Type)
	assert.Equal(t, "cookie", scheme.Value.In)
	assert.Equal(t, "__Host-amplop-session", scheme.Value.Name)
}

// enrollmentOperations are the signed-in operations an administrator may
// call before setting up two-factor authentication, by operation ID: what
// setting it up needs, and signing out.
var enrollmentOperations = []string{
	"getCurrentSession", "deleteCurrentSession", "getTOTPStatus", "startTOTPEnrollment",
	"cancelTOTPEnrollment", "checkTOTPEnrollmentCode", "finishTOTPEnrollment", "showWaitingTOTPBackupCodes",
}

// Every operation that asks for a session, by its 401, also documents the
// 403 that sends an administrator without two-factor authentication to set
// it up, but [enrollmentOperations]. An operation above enrollment access
// registered at enrollment level, or the other way round, shows here.
func TestContractEnrollmentAccess(t *testing.T) {
	spec := servertest.Spec(t)

	var without []string
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			if hasExample(op, "401", "unauthenticated") && !hasExample(op, "403", "totpRequired") {
				without = append(without, op.OperationID)
			}
		}
	}

	assert.ElementsMatch(t, enrollmentOperations, without)
}

// hasExample reports whether op documents example in its answer with
// status.
func hasExample(op *openapi3.Operation, status, example string) bool {
	response := op.Responses.Value(status)
	if response == nil {
		return false
	}
	for _, media := range response.Value.Content {
		if media.Examples[example] != nil {
			return true
		}
	}
	return false
}

// memberWords are the words amplop's contract and code call a member by.
var memberWords = []string{
	"member", "members", "user", "users", "owner", "owners",
	"admin", "admins", "administrator", "administrators",
}

// No operation outside member administration, the operations tagged
// Members, names a member in its input, and every Members operation is
// for administrators only.
//
// DESIGN: the contract cannot tell a member's ID from another number, so
// the test holds the names a client writes: a path's fixed segments, the
// parameters, and the body's properties at any depth. A member's ID sent
// under a name that does not say so, e.g. a path's bare {id} or a
// property ownedBy, passes. Each feature's own tests hold that a member
// reaches only their own data.
func TestContractMemberID(t *testing.T) {
	spec := servertest.Spec(t)

	named, fields := 0, 0
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			read := fieldNames(item, op)
			fields += len(read)
			var names []string
			for _, name := range slices.Concat(pathNames(path), read) {
				if slices.ContainsFunc(words(name), func(word string) bool { return slices.Contains(memberWords, word) }) {
					names = append(names, name)
				}
			}
			if !slices.Contains(op.Tags, "Members") {
				assert.Empty(t, names, "%s (%s %s) names a member in its input: take the member from the session", op.OperationID, method, path)
				continue
			}
			named += len(names)
			assert.Contains(t, servertest.ProblemTypes(op, http.StatusForbidden), "/api/v0/problems/forbidden",
				"%s (%s %s) is tagged Members and is not for administrators only", op.OperationID, method, path)
		}
	}
	assert.NotZero(t, named, "no operation tagged Members names a member: the test reads the contract wrongly")
	assert.NotZero(t, fields, "no operation has a parameter or a body property: the test reads the contract wrongly")
}

// pathNames returns the fixed segments of path, a path of the contract.
func pathNames(path string) []string {
	var names []string
	for segment := range strings.SplitSeq(path, "/") {
		if segment != "" && !strings.HasPrefix(segment, "{") {
			names = append(names, segment)
		}
	}
	return names
}

// fieldNames returns the names of op's parameters, item's included, and
// of its body's properties at any depth.
func fieldNames(item *openapi3.PathItem, op *openapi3.Operation) []string {
	var names []string
	for _, parameter := range slices.Concat(item.Parameters, op.Parameters) {
		names = append(names, parameter.Value.Name)
	}
	if op.RequestBody != nil {
		for _, media := range op.RequestBody.Value.Content {
			names = propertyNames(media.Schema, names, map[*openapi3.Schema]bool{})
		}
	}
	return names
}

// propertyNames adds the names of schema's properties, at any depth, to
// names. seen holds the schemas already read, so a schema that holds
// itself ends.
func propertyNames(ref *openapi3.SchemaRef, names []string, seen map[*openapi3.Schema]bool) []string {
	if ref == nil || ref.Value == nil || seen[ref.Value] {
		return names
	}
	schema := ref.Value
	seen[schema] = true
	for name, property := range schema.Properties {
		names = append(names, name)
		names = propertyNames(property, names, seen)
	}
	names = propertyNames(schema.Items, names, seen)
	names = propertyNames(schema.AdditionalProperties.Schema, names, seen)
	for _, part := range slices.Concat(schema.AllOf, schema.AnyOf, schema.OneOf) {
		names = propertyNames(part, names, seen)
	}
	return names
}

// words splits name into its words, in lower case, at each character that
// is no letter and before each capital that follows a small letter, e.g.
// memberId into member and id, and user_ids into user and ids.
func words(name string) []string {
	var split []string
	runes := []rune(name)
	start := 0
	end := func(i int) {
		if i > start {
			split = append(split, strings.ToLower(string(runes[start:i])))
		}
	}
	for i, r := range runes {
		switch {
		case !unicode.IsLetter(r):
			end(i)
			start = i + 1
		case i > start && unicode.IsUpper(r) && unicode.IsLower(runes[i-1]):
			end(i)
			start = i
		}
	}
	end(len(runes))
	return split
}

// [words] splits a name at its case changes and separators, and keeps a
// lower-case word whole, so the system email's username is no user.
func TestWords(t *testing.T) {
	for name, want := range map[string][]string{
		"memberId": {"member", "id"},
		"user_ids": {"user", "ids"},
		"ownerID":  {"owner", "id"},
		"username": {"username"},
	} {
		assert.Equal(t, want, words(name), name)
	}
}

// Every operation lists exactly one declared tag, and every declared tag
// groups at least one operation.
func TestTags(t *testing.T) {
	spec := servertest.Spec(t)
	declared := make([]string, 0, len(spec.Tags))
	for _, tag := range spec.Tags {
		assert.NotEmpty(t, tag.Description, tag.Name)
		declared = append(declared, tag.Name)
	}

	used := map[string]bool{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			require.Len(t, op.Tags, 1, "%s (%s %s)", op.OperationID, method, path)
			assert.Contains(t, declared, op.Tags[0], "%s (%s %s)", op.OperationID, method, path)
			used[op.Tags[0]] = true
		}
	}
	for _, name := range declared {
		assert.True(t, used[name], "tag %q groups no operation", name)
	}
}

// titleSmallWords stay lowercase inside a title, as Chicago style has
// articles, conjunctions, and short prepositions. A particle such as "In"
// in "Sign In" is not one.
var titleSmallWords = []string{"a", "an", "the", "and", "but", "or", "nor", "for", "of", "to", "with", "at", "by"}

// Every summary is a Title Case title of at most five words, e.g. "Sign In
// with Code"; what an operation does in detail goes in its description.
func TestOperationSummaries(t *testing.T) {
	spec := servertest.Spec(t)

	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			words := strings.Fields(op.Summary)
			require.NotEmpty(t, words, op.OperationID)
			assert.LessOrEqual(t, len(words), 5, op.Summary)
			// Hyphenated parts follow the same rule, e.g. "State-of-the-Art".
			parts := strings.FieldsFunc(op.Summary, func(r rune) bool { return r == ' ' || r == '-' })
			for i, part := range parts {
				if i > 0 && i < len(parts)-1 && slices.Contains(titleSmallWords, strings.ToLower(part)) {
					assert.Equal(t, strings.ToLower(part), part, "%q in %q", part, op.Summary)
					continue
				}
				assert.True(t, unicode.IsUpper([]rune(part)[0]), "%q in %q", part, op.Summary)
			}
		}
	}
}

// The comparison with the last release (scripts/check-api.sh) reports
// nothing for a removal after a past x-sunset date or from an operation
// marked x-stability-level draft or alpha, so the contract carries neither
// extension.
func TestCompatibilityBlindSpots(t *testing.T) {
	exported, err := json.Marshal(servertest.Spec(t))
	require.NoError(t, err)
	var contract any
	require.NoError(t, json.Unmarshal(exported, &contract))

	var walk func(node any)
	walk = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			for key, value := range node {
				assert.NotContains(t, []string{"x-sunset", "x-stability-level"}, key)
				walk(value)
			}
		case []any:
			for _, value := range node {
				walk(value)
			}
		}
	}
	walk(contract)
}

// shownProblem is a Problem Details example the contract shows, and where.
type shownProblem struct {
	// where names the operation and status, or the shared example.
	where string
	value any
	// shared marks an example under components/examples, or an
	// operation's reference to one.
	shared bool
}

// shownProblems returns every Problem Details example in spec: each
// operation's, at each status, its references to shared ones followed,
// and each shared one under components/examples.
func shownProblems(spec *openapi3.T) []shownProblem {
	var shown []shownProblem
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			for status, response := range op.Responses.Map() {
				if response.Value == nil {
					continue
				}
				media := response.Value.Content.Get(problemContentType)
				if media == nil {
					continue
				}
				where := fmt.Sprintf("%s (%s %s) at %s", op.OperationID, method, path, status)
				if media.Example != nil {
					shown = append(shown, shownProblem{where: where, value: media.Example})
				}
				for name, example := range media.Examples {
					// A response under components/responses is shared, as is
					// every example it refers to.
					shared := response.Ref != "" || example.Ref != ""
					shown = append(shown, shownProblem{where: where + ", " + name, value: example.Value.Value, shared: shared})
				}
			}
		}
	}
	for name, example := range spec.Components.Examples {
		shown = append(shown, shownProblem{where: "components/examples/" + name, value: example.Value.Value, shared: true})
	}
	return shown
}

// problemContentType is the media type of every error amplop sends (RFC
// 9457).
const problemContentType = "application/problem+json"

// An operation documents only its own problems: a shared one it repeats
// would sit beside the reference the shared problem's rule adds.
func TestSharedProblemsNotRepeated(t *testing.T) {
	shown := shownProblems(servertest.Spec(t))

	var shared []any
	for _, s := range shown {
		if s.shared {
			shared = append(shared, s.value)
		}
	}
	require.NotEmpty(t, shared, "the contract has no shared problem: the test reads it wrongly")
	for _, own := range shown {
		if own.shared {
			continue
		}
		for _, value := range shared {
			assert.False(t, reflect.DeepEqual(value, own.value), "%s repeats a shared problem", own.where)
		}
	}
}

// Every Problem Details example is a problem whose type the contract
// lists in ProblemType: an example of another shape would leave its type
// out of the list silently.
func TestProblemExamples(t *testing.T) {
	spec := servertest.Spec(t)
	problemSchema := spec.Components.Schemas["Problem"]
	typeList := spec.Components.Schemas["ProblemType"]
	require.NotNil(t, problemSchema)
	require.NotNil(t, typeList)

	shown := shownProblems(spec)

	require.NotEmpty(t, shown)
	for _, s := range shown {
		require.NoError(t, problemSchema.Value.VisitJSON(s.value), s.where)
		typ := s.value.(map[string]any)["type"]
		assert.Contains(t, typeList.Value.Enum, typ, s.where)
	}
}

// Each problem type has one status and one title wherever it is shown,
// in an example or in the API overview's Problem types table, so the
// table's row describes every use.
func TestProblemTypeTitles(t *testing.T) {
	spec := servertest.Spec(t)
	type statusTitle struct {
		status string
		title  string
	}
	first := map[string]statusTitle{}
	see := func(where, typ string, seen statusTitle) {
		if want, ok := first[typ]; ok {
			assert.Equal(t, want, seen, "%s shows %s", where, typ)
			return
		}
		first[typ] = seen
	}

	for _, s := range shownProblems(spec) {
		problem := s.value.(map[string]any)
		see(s.where, problem["type"].(string), statusTitle{fmt.Sprint(problem["status"]), problem["title"].(string)})
	}
	rows := 0
	for line := range strings.Lines(spec.Info.Description) {
		// A row reads "| `type` | status | title | answered by |".
		if !strings.HasPrefix(line, "| `/") {
			continue
		}
		cells := strings.Split(line, " | ")
		require.Len(t, cells, 4, line)
		rows++
		see("the Problem types table", strings.Trim(cells[0], "| `"), statusTitle{cells[1], cells[2]})
	}
	assert.NotZero(t, rows, "the API overview has no Problem types table: the test reads it wrongly")
}

// The contract documents Retry-After, in whole seconds, on every 429 and
// every 503: a client waits that long, and the web words a 429's wait.
func TestRetryAfterDocumented(t *testing.T) {
	spec := servertest.Spec(t)

	counts := map[int]int{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
				response := op.Responses.Status(status)
				if response == nil {
					continue
				}
				counts[status]++
				header := response.Value.Headers["Retry-After"]
				require.NotNil(t, header, "%s %s %d", method, path, status)
				assert.True(t, header.Value.Required, "%s %s %d", method, path, status)
				assert.True(t, header.Value.Schema.Value.Type.Is(openapi3.TypeInteger), "%s %s %d", method, path, status)
			}
		}
	}
	assert.Positive(t, counts[http.StatusServiceUnavailable], "no operation documents a 503")
	assert.Equal(t, 21, counts[http.StatusTooManyRequests], "setup, sign-in, code sign-in, two-factor start, its code check, showing waiting codes, backup codes, turn-off, verification links, redeem, both registration writes, both password reset writes, both Gmail connection starts, the three sends, an account's sync, and search")
}

// The page and total limits of Search Conversations are the most matches a
// search counts ([search.MaxTotal]): a page past them would hold nothing.
func TestSearchConversationsBounds(t *testing.T) {
	spec := servertest.Spec(t)

	page := spec.Paths.Value("/conversations/search").Get.Parameters.GetByInAndName("query", "page")
	require.NotNil(t, page)
	results := spec.Components.Schemas["ConversationSearchPage"]
	require.NotNil(t, results)
	total := results.Value.Properties["total"]
	require.NotNil(t, total)

	require.NotNil(t, page.Schema.Value.Max)
	assert.InDelta(t, float64(search.MaxTotal), *page.Schema.Value.Max, 0)
	require.NotNil(t, total.Value.Max)
	assert.InDelta(t, float64(search.MaxTotal), *total.Value.Max, 0)
}
