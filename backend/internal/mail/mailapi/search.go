package mailapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"sync"
	"time"
	"unicode/utf16"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/conversation"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/search"
	"amplop/internal/util/duration"
	"amplop/internal/util/memberid"
)

type searchHandler struct {
	searches *search.Service
	running  *runningSearches
}

// registerSearch adds searching, which logs a search that panics to logger.
func registerSearch(api *httpapi.API, searches *search.Service, logger *slog.Logger) {
	registerSearchConversations(api, searchHandler{
		searches: searches,
		running:  newRunningSearches(maxRunningSearches, api.RequestTimeout()+searchRunMargin, logger),
	})
}

const (
	searchUnavailableType = httpapi.ProblemPrefix + "search-unavailable"
	searchesRunningType   = httpapi.ProblemPrefix + "searches-running"
)

// searchUnavailableRetry is the Retry-After of a search the index did not
// answer, amplop's choice: about how long Meilisearch takes to start again.
const searchUnavailableRetry = 15 * time.Second

// maxRunningSearches is how many searches one member may have running at
// once, amplop's choice: the web runs one per search box, but a search the
// member typed past still runs while the next starts, until it ends. A
// member past it, e.g. a script, takes no more of the index's time from
// other members; [conversationSearchInput.Limit] says what a search costs.
// Only the member's own searches count toward it.
const maxRunningSearches = 2

// runningSearchRetry is the Retry-After of a search refused for
// [maxRunningSearches]: a search usually ends within a second.
const runningSearchRetry = time.Second

// searchRunMargin is how long a search may run past its request's time,
// so a search always ends and gives its slot back, while a slow one
// outlasts its request and still answers that the server is busy.
const searchRunMargin = 5 * time.Second

// hasAttachment is the has parameter's one value.
const hasAttachment = "attachment"

type conversationSearchInput struct {
	// 200 characters is amplop's choice: only a query's first 10 words
	// count, and no 10 words of mail need more.
	Q       string `query:"q" pattern:"\\S" maxLength:"200" doc:"The words to find, as the member typed them. A word long enough, as the operation's description says, also matches a typo or two away, but a number that stands alone only exactly; the last word also matches as the start of a longer word; \"quoted words\" match as a phrase; -word leaves out what has it. Every word must match; only the first 10 count. Left out, every message the other parameters keep matches, newest first."`
	Account int64  `query:"account" minimum:"1" doc:"A connected account's id, to search only its mail; every account's when left out."`
	// 20 places is amplop's choice: every view and more labels than a
	// member ticks, while each place adds a clause the index checks for
	// every message.
	Place []string `query:"place,explode" nullable:"false" maxItems:"20" doc:"Where to search: a view, inbox, starred, sent, all, spam, or trash, or the id of one of the account's labels from List Places, each as List Conversations reads it. A conversation in any of them matches. Repeat it for each. Left out, all: every conversation but those only in Spam or Trash."`
	// places are Place parsed, by Resolve.
	places []conversation.Place
	// 10 senders is amplop's choice: a person's or a company's few
	// addresses. 254 characters is amplop's choice too, after the 254
	// octets RFC 5321 leaves a mailbox in an SMTP path.
	From []string `query:"from,explode" nullable:"false" maxItems:"10" format:"idn-email" maxLength:"254" doc:"Senders, by email address, as a message's from lists them: a message from any of them matches, ignoring case. Repeat it for each."`
	// Instants with their offset, not dates: a day starts at another
	// moment in each time zone, which the client knows.
	Since  time.Time `query:"since" doc:"Only messages the provider received at or after this instant, e.g. the member's local midnight, as 2026-11-01T00:00:00+07:00."`
	Before time.Time `query:"before" doc:"Only messages the provider received before this instant, which must be later than since."`
	// Also not found, beside what the operation's description leaves out: a
	// message whose fetch failed for good, and one older than the fetch's
	// window when it reached amplop, e.g. imported, or before its turn came.
	// Mail of an account connected moments ago is found once the body fetch
	// catches up.
	Has string `query:"has" enum:"attachment" doc:"attachment: only messages with a file to download, e.g. a PDF or a photo, but not a logo shown in the text."`
	// A page past the maximum holds nothing: a search counts at most
	// [search.MaxTotal] matches, which TestSearchConversationsBounds ties to
	// it.
	Page int `query:"page" minimum:"1" maximum:"1000" default:"1" doc:"Which page of results, from 1."`
	// 50 is amplop's choice: the web's results page, and an index's time
	// per search grows with each result's body text it cuts. On 100 crafted
	// messages of 64 KiB, a page of 100 took 0.76 s, against 4 ms for their
	// IDs alone (Meilisearch v1.56.1, 15 November 2026).
	Limit int `query:"limit" minimum:"1" maximum:"50" default:"50" doc:"How many results a page holds, at most."`
}

// Resolve parses the places, and refuses what Huma lets through: a list
// of senders whose first is empty, and an instant given that equals Go's
// zero time, which every layer below reads as no bound. Huma calls it
// after parsing the request, before the handler.
//
// DESIGN: Huma decides whether a parameter is there from its first value
// alone, so a list that starts with an empty sender skips the whole
// parameter, its checks included, and would search every sender. Any
// other list Huma checks itself, a value that is no address anywhere
// included, so only that one case is refused here; the rest of such a
// list is checked once the first value is fixed. Places are read from the
// URL for the same reason: an empty first place would search All mail.
func (in *conversationSearchInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	query := u.Query()
	var errs []error
	in.places = nil
	for n, text := range query["place"] {
		place, err := conversation.ParsePlace(text)
		if err != nil {
			errs = append(errs, &huma.ErrorDetail{Location: "query.place[" + strconv.Itoa(n) + "]", Message: httpapi.SafeMessage(placeMessage)})
			continue
		}
		in.places = append(in.places, place)
	}
	if senders := query["from"]; len(senders) > 0 && senders[0] == "" {
		errs = append(errs, &huma.ErrorDetail{Location: "query.from[0]", Message: "expected an email address"})
	}
	bounds := []struct {
		name string
		at   time.Time
	}{{"since", in.Since}, {"before", in.Before}}
	for _, bound := range bounds {
		if query.Get(bound.name) != "" && bound.at.IsZero() {
			errs = append(errs, &huma.ErrorDetail{Location: "query." + bound.name, Message: zeroInstantMessage})
		}
	}
	return errs
}

// textMatch is where a search matched a text.
type textMatch struct {
	Start  int `json:"start" minimum:"0" doc:"Where the match starts, in UTF-16 code units from the text's start, as a JavaScript string counts."`
	Length int `json:"length" minimum:"1" doc:"How long the match is, in UTF-16 code units."`
}

// searchMatch is the message a search result matched through, as the
// result shows it.
type searchMatch struct {
	MessageID      uuid.UUID     `json:"messageId" format:"uuid" doc:"The message's id."`
	Date           time.Time     `json:"date" doc:"When the provider received it."`
	From           []mailAddress `json:"from" nullable:"false" doc:"Its From, perhaps empty."`
	Subject        string        `json:"subject" doc:"Its subject, as sent."`
	SubjectMatches []textMatch   `json:"subjectMatches" nullable:"false" doc:"Where the search matched the subject, in order, none overlapping."`
	Preview        string        `json:"preview" doc:"Its body's text around the best match, starting or ending with an ellipsis where cut, when the search matched its body; otherwise a plain-text excerpt of its body, as the provider made it."`
	PreviewMatches []textMatch   `json:"previewMatches" nullable:"false" doc:"Where the search matched the preview, in order, none overlapping; empty when it shows the provider's excerpt."`
}

// foundConversation is one search result: a conversation as a list shows
// it, and its best-matching message.
type foundConversation struct {
	Conversation conversationRow `json:"conversation" doc:"The conversation, as List Conversations shows it."`
	Match        searchMatch     `json:"match" doc:"Its best-matching message, or without q its newest, which passes every filter itself."`
}

type conversationSearchPage struct {
	Results []foundConversation `json:"results" nullable:"false" doc:"Most relevant first, each conversation once. A page can hold fewer than limit and still not be the last: keep paging while page times limit is below total."`
	Total   int                 `json:"total" minimum:"0" maximum:"1000"`
}

// TransformSchema describes total with [search.MaxTotal], where it stops.
func (conversationSearchPage) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["total"].Description = fmt.Sprintf("How many conversations match, over every page; %[1]d means %[1]d or more.", search.MaxTotal)
	return s
}

func registerSearchConversations(api *httpapi.API, handler searchHandler) {
	responses := placeResponses(api, http.StatusTooManyRequests, http.StatusServiceUnavailable)
	tooMany := responses[strconv.Itoa(http.StatusTooManyRequests)]
	tooMany.Description = "The signed-in account already has as many searches running as it may; Retry-After says when to try again."
	tooMany.Content[httpapi.ProblemContentType].Example = searchesRunningProblem()
	unavailable := responses[strconv.Itoa(http.StatusServiceUnavailable)]
	unavailable.Description = "The search index is not answering, e.g. while it restarts."
	unavailable.Content[httpapi.ProblemContentType].Example = searchUnavailableProblem(search.ErrUnavailable)
	huma.Register(api.Member(), huma.Operation{
		OperationID: "searchConversations",
		Method:      http.MethodGet,
		Path:        conversationsPath + "/search",
		Summary:     "Search Conversations",
		Tags:        []string{tagConversations},
		Description: "Finds the signed-in account's conversations in any of the places given, across its connected accounts or one of them, " +
			"with a message whose subject, sender, To or Cc recipients, or body text match q, most relevant first, and that passes every filter given: from, since, before, and has. " +
			"Without q, every message the filters keep matches, newest first. " +
			"Each conversation appears once, through its best-matching message, or without q its newest. " +
			"A place holds the conversations List Conversations lists there, found through their messages in neither Spam, Trash, nor drafts; " +
			"spam and trash through any message but a draft. A message whose body is not stored yet is found by its headers. " +
			"has=attachment finds only messages whose content amplop has fetched: most mail of the last " + duration.Words(mailsync.Window) +
			" outside Spam and Trash, a while after it arrives, and any message opened. " +
			"The search index catches up with new mail within moments, so a message synchronized a moment ago may not be found yet. " +
			fmt.Sprintf("The signed-in account may have %d searches running at once.", maxRunningSearches) +
			"\n\nA search does not find:\n\n" + searchMisses(),
		Responses: responses,
	}, handler.handleSearchConversations)
}

// searchMisses returns what a search does not find, as a Markdown list.
// The root README's Limitations names these in words, without numbers or the
// rule on quotes: change it when a gap comes or goes.
func searchMisses() string {
	return "- An attachment by its name or the text in it.\n" +
		fmt.Sprintf("- A misspelled word of fewer than %d letters, as typed. One of %d to %d letters may be one typo away and a longer one two: "+
			"a letter missing, added, changed, or swapped with its neighbour. "+
			"A wrong first letter counts as two, so only a word of %d letters or more forgives it. Between quotes, no typo is forgiven.\n",
			search.OneTypoWordSize, search.OneTypoWordSize, search.TwoTyposWordSize-1, search.TwoTyposWordSize) +
		"- Another form of a word, unless it starts with the last word typed or is a typo away: \"running\" does not find \"run\".\n" +
		"- In most languages, a word by its middle or end: \"voice\" does not find \"invoice\".\n" +
		"- Often, a word or an amount typed without a symbol that touches it in the message, since many symbols count as letters: " +
		"\"12.50\" does not find \"$12.50\", nor \"acme shop\" \"Acme® shop\".\n" +
		// NOTE: Measured, not a rule Meilisearch states: on v1.56.1, 28
		// November 2026, with 2,000 Tatoeba sentences per language among
		// 26,000 messages, the first 50 results held 0.72 of the messages
		// with a typed Japanese dictionary word and 0.68 with any other run
		// of letters, and 0.58 and 0.08 for Thai.
		"- Some Japanese and Thai text, which has no spaces between words: a message can be missed though it holds exactly what was typed. " +
		"In Thai most are, when what was typed is not a whole word.\n" +
		fmt.Sprintf("- A message's text past its first %d KiB. Large images embedded in its HTML, "+
			"or a comma, full stop, or similar mark after nearly every word, can cut it off sooner. "+
			"Such a message is found by its start, or by its subject and addresses.", search.MaxBodyText>>10)
}

func (h searchHandler) handleSearchConversations(ctx context.Context, in *conversationSearchInput) (*httpapi.Output[conversationSearchPage], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID

	// 1. Refuse a range nothing is in before taking a slot, so the answer
	// says what to correct rather than to wait.
	if err := search.ValidateRange(in.Since, in.Before); err != nil {
		return nil, searchConversationsProblem(err)
	}

	// 2. Search, in one of the member's slots.
	request := search.Request{
		Text:           in.Q,
		Account:        in.Account,
		Places:         in.places,
		From:           in.From,
		Since:          in.Since,
		Before:         in.Before,
		WithAttachment: in.Has == hasAttachment,
		Page:           in.Page,
		Limit:          in.Limit,
	}
	page, err := h.running.run(ctx, memberID, func(runCtx context.Context) (search.Page, error) {
		return h.searches.Search(runCtx, memberID, request)
	})
	if err != nil {
		return nil, searchConversationsProblem(err)
	}
	out := conversationSearchPage{Results: make([]foundConversation, 0, len(page.Found)), Total: page.Total}
	for _, f := range page.Found {
		out.Results = append(out.Results, foundConversation{
			Conversation: conversationRowOf(f.Conversation),
			Match: searchMatch{
				MessageID:      f.Message.ID,
				Date:           f.Message.Date,
				From:           mailAddressesOf(f.Message.From),
				Subject:        f.Message.Subject,
				SubjectMatches: textMatchesOf(f.Message.Subject, f.SubjectMatches),
				Preview:        f.Preview,
				PreviewMatches: textMatchesOf(f.Preview, f.PreviewMatches),
			},
		})
	}
	return httpapi.Data(out), nil
}

// textMatchesOf returns spans, byte offsets in text, as UTF-16 offsets.
// Each span lies in text and starts and ends on a character's first byte,
// as [search.Found] promises.
func textMatchesOf(text string, spans []search.Span) []textMatch {
	out := make([]textMatch, 0, len(spans))
	for _, s := range spans {
		start := utf16Length(text[:s.Start])
		out = append(out, textMatch{Start: start, Length: utf16Length(text[s.Start : s.Start+s.Length])})
	}
	return out
}

// utf16Length returns how many UTF-16 code units text takes, as
// JavaScript counts a string: two for a character past U+FFFF, e.g. most
// emoji, and one for any other.
func utf16Length(text string) int {
	n := 0
	// Ranging over a string reads a byte that is not UTF-8 as U+FFFD, as
	// encoding/json writes it, so RuneLen never returns -1 here.
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

// searchConversationsProblem maps the errors of a search.
func searchConversationsProblem(err error) error {
	switch {
	case errors.Is(err, conversation.ErrAccountNotFound), errors.Is(err, conversation.ErrLabelNotFound):
		return placeProblem(err)
	case errors.Is(err, search.ErrBadRange):
		return badRangeProblem()
	case errors.Is(err, errSearchesRunning):
		return huma.ErrorWithHeaders(searchesRunningProblem(), http.Header{httpapi.RetryAfterHeader: {httpapi.RetryAfterSeconds(runningSearchRetry)}})
	case errors.Is(err, search.ErrUnavailable):
		return huma.ErrorWithHeaders(searchUnavailableProblem(err), http.Header{httpapi.RetryAfterHeader: {httpapi.RetryAfterSeconds(searchUnavailableRetry)}})
	default:
		return err
	}
}

// badRangeProblem returns the 422 for a since not before before, on
// before, the bound a member changes; its text names no parameter.
func badRangeProblem() *httpapi.Problem {
	return httpapi.InvalidInput(httpapi.InputError{Location: "query.before", Message: "Choose an end after the start."})
}

// searchesRunningProblem returns the 429 for a search past
// [maxRunningSearches]; [searchConversationsProblem] adds its Retry-After.
func searchesRunningProblem() *httpapi.Problem {
	// The web meets it while a member types and sends the search again by
	// itself, so as a warning it would fill the log with lines that ask
	// nothing of an operator.
	return httpapi.Routine(httpapi.NewProblem(http.StatusTooManyRequests, searchesRunningType, "Too many searches", "Too many searches are running for this account. Try again in a moment."))
}

// searchUnavailableProblem returns the 503 for a search the index did not
// answer; [searchConversationsProblem] adds its Retry-After.
func searchUnavailableProblem(cause error) *httpapi.Problem {
	return httpapi.NewFailure(cause, http.StatusServiceUnavailable, searchUnavailableType, "Search unavailable", "Search is not available right now. Try again shortly.")
}

// Errors of [runningSearches.run].
var (
	errSearchesRunning = errors.New("the member already runs as many searches as they may")
	errSearchPanicked  = errors.New("search panicked") // logged where it did
)

// runningSearches runs members' searches, each for at most a timeout and in
// one of its member's slots, which it counts in this process. It logs a
// search that panics. It is safe for concurrent use.
type runningSearches struct {
	limit   int // each member's slots
	timeout time.Duration
	logger  *slog.Logger

	mu      sync.Mutex
	members map[memberid.ID]int // the slots taken of each member with a search running, never 0
}

// newRunningSearches returns counts that let each member run at most limit
// searches at once, each for at most timeout, logging a search that panics
// to logger.
func newRunningSearches(limit int, timeout time.Duration, logger *slog.Logger) *runningSearches {
	return &runningSearches{limit: limit, timeout: timeout, logger: logger, members: map[memberid.ID]int{}}
}

// searchOutcome is what a search running apart from its request returns.
type searchOutcome struct {
	page search.Page
	err  error
}

// run runs find for member apart from ctx and returns what it returned. It
// returns errSearchesRunning without calling find when member already runs
// the limit, and ctx's error when ctx ends first; find then runs on, for at
// most the timeout, and member's slot is given back only when it ends. A
// find that panics is logged and returns errSearchPanicked.
//
// DESIGN: a client that gives up would otherwise free its slot while the
// index still works on its search, and could send the next.
func (r *runningSearches) run(ctx context.Context, member memberid.ID, find func(context.Context) (search.Page, error)) (search.Page, error) {
	if !r.take(member) {
		return search.Page{}, errSearchesRunning
	}

	done := make(chan searchOutcome, 1)
	go func() {
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.timeout)
		defer cancel()
		var outcome searchOutcome
		defer func() {
			// withRecovery covers only the request's own goroutine: a panic
			// here would end the process. Logged here, as the request may
			// have ended.
			if v := recover(); v != nil {
				r.logger.ErrorContext(runCtx, "search panicked", slog.Any("panic", v), slog.String("stack", string(debug.Stack())))
				outcome = searchOutcome{err: errSearchPanicked}
			}
			// Free the slot before answering, so the client's next search
			// finds it free.
			r.release(member)
			done <- outcome
		}()
		outcome.page, outcome.err = find(runCtx)
	}()

	select {
	case outcome := <-done:
		return outcome.page, outcome.err
	case <-ctx.Done():
		return search.Page{}, ctx.Err()
	}
}

// take takes one of member's slots and returns true, or returns false when
// none is free.
func (r *runningSearches) take(member memberid.ID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.members[member] >= r.limit {
		return false
	}
	r.members[member]++
	return true
}

// release gives one of member's slots back.
func (r *runningSearches) release(member memberid.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.members[member]--; r.members[member] <= 0 {
		delete(r.members, member)
	}
}
