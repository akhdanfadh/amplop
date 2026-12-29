package identityapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/duration"
)

// listedSession is one of the user's live sessions. Browser and OS are empty
// when the User-Agent does not name them.
type listedSession struct {
	ID           uuid.UUID `json:"id" format:"uuid"`
	Browser      string    `json:"browser"`
	OS           string    `json:"os"`
	SignedInAt   time.Time `json:"signedInAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
	SignedInFrom string    `json:"signedInFrom" doc:"Client address at sign-in. Empty when unknown."`
	Current      bool      `json:"current" doc:"True for the session that made this request."`
}

type listedSessions struct {
	Sessions    []listedSession `json:"sessions" nullable:"false" doc:"Live sessions, newest sign-in first."`
	MaxSessions int             `json:"maxSessions" minimum:"1" doc:"The most live sessions an account keeps."`
	// LastActiveDelaySeconds is [session.TouchInterval].
	LastActiveDelaySeconds int `json:"lastActiveDelaySeconds" minimum:"1" doc:"How far, at most, a session's lastActiveAt is behind its last request, in seconds."`
}

func registerListSessions(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "listSessions",
		Method:      http.MethodGet,
		Path:        sessionsPath,
		Summary:     "List Sessions",
		Tags:        []string{tagSessions},
		Description: "Lists the signed-in account's live sessions. An account keeps at most " + strconv.Itoa(session.MaxSessions) +
			" of them. A sign-in beyond that is not refused: it ends the one with the oldest lastActiveAt. A session's lastActiveAt can be up to " +
			duration.Words(session.TouchInterval) + " behind its last request.",
	}, handler.handleListSessions)
}

func (h sessionHandler) handleListSessions(ctx context.Context, _ *struct{}) (*httpapi.Output[listedSessions], error) {
	current := currentFrom(ctx)
	sessions, err := h.service.List(ctx, current)
	if err != nil {
		return nil, err
	}
	listed := listedSessions{
		Sessions: make([]listedSession, 0, len(sessions)), MaxSessions: session.MaxSessions,
		LastActiveDelaySeconds: int(session.TouchInterval / time.Second),
	}
	for _, l := range sessions {
		item := listedSession{
			ID: l.ID, Browser: l.Browser, OS: l.OS,
			SignedInAt: l.CreatedAt, LastActiveAt: l.LastUsedAt, Current: l.Current,
		}
		if l.SignedInFrom.IsValid() {
			item.SignedInFrom = l.SignedInFrom.String()
		}
		listed.Sessions = append(listed.Sessions, item)
	}
	return httpapi.Data(listed), nil
}

const (
	sessionNotFoundType  = httpapi.ProblemPrefix + "session-not-found"
	sessionIsCurrentType = httpapi.ProblemPrefix + "session-is-current"
)

// endedSessions counts the sessions a request ended.
type endedSessions struct {
	Ended int `json:"ended" minimum:"0"`
}

type sessionEndInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"Session ID from the session list."`
}

func registerDeleteSession(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "deleteSession",
		Method:      http.MethodDelete,
		Path:        sessionsPath + "/{id}",
		Summary:     "End Session",
		Tags:        []string{tagSessions},
		Description: "Ends another session of the signed-in account. To end the current session, sign out instead.",
		Responses:   deleteSessionResponses(api),
	}, handler.handleDeleteSession)
}

func (h sessionHandler) handleDeleteSession(ctx context.Context, in *sessionEndInput) (*httpapi.Output[endedSessions], error) {
	current := currentFrom(ctx)
	if err := h.service.End(ctx, current, in.ID); err != nil {
		return nil, deleteSessionProblem(err)
	}
	return httpapi.Data(endedSessions{Ended: 1}), nil
}

func deleteSessionResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusNotFound, http.StatusConflict)

	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The session has ended, expired, or is not one of this account's."
	notFound.Content[httpapi.ProblemContentType].Example = deleteSessionProblem(session.ErrNotFound)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The session is the one making this request. Sign out instead."
	conflict.Content[httpapi.ProblemContentType].Example = deleteSessionProblem(session.ErrCurrentSession)

	return responses
}

// deleteSessionProblem maps the errors of ending one session.
func deleteSessionProblem(err error) error {
	switch {
	case errors.Is(err, session.ErrNotFound):
		return httpapi.NewProblem(http.StatusNotFound, sessionNotFoundType, "Session not found", "The session has already ended or does not exist.")
	case errors.Is(err, session.ErrCurrentSession):
		return httpapi.NewProblem(http.StatusConflict, sessionIsCurrentType, "Session is current", "Sign out to end this browser's session.")
	default:
		return err
	}
}

func registerDeleteOtherSessions(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "deleteOtherSessions",
		Method:      http.MethodDelete,
		Path:        otherSessionsPath,
		Summary:     "End Other Sessions",
		Tags:        []string{tagSessions},
		Description: "Ends every session of the signed-in account except the current one. The count excludes sessions that had already expired.",
	}, handler.handleDeleteOtherSessions)
}

func (h sessionHandler) handleDeleteOtherSessions(ctx context.Context, _ *struct{}) (*httpapi.Output[endedSessions], error) {
	current := currentFrom(ctx)
	ended, err := h.service.EndOthers(ctx, current)
	if errors.Is(err, session.ErrUnauthenticated) {
		return nil, httpapi.Unauthenticated()
	}
	if err != nil {
		return nil, err
	}
	return httpapi.Data(endedSessions{Ended: ended}), nil
}
