package identityapi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/members"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/memberid"
)

const membersPath = "/members"

const (
	memberNotFoundType        = httpapi.ProblemPrefix + "member-not-found"
	memberIsAdministratorType = httpapi.ProblemPrefix + "member-is-administrator"
)

type membersHandler struct {
	sessions *session.Service
	service  *members.Service
}

func registerMembers(api *httpapi.API, sessions *session.Service, service *members.Service) {
	handler := membersHandler{sessions: sessions, service: service}

	registerListMembers(api, handler)
	registerDeactivateMember(api, handler)
	registerReactivateMember(api, handler)
}

// member is an account as the member list shows it, administrators included.
// It holds nothing about the account's mail or activity.
type member struct {
	ID            int64        `json:"id" minimum:"1"`
	Email         string       `json:"email"`
	Role          account.Role `json:"role" enum:"member,admin"`
	JoinedAt      time.Time    `json:"joinedAt"`
	EmailVerified bool         `json:"emailVerified"`
	TOTPEnabled   bool         `json:"totpEnabled" doc:"Whether a confirmed authenticator protects sign-in."`
	DeactivatedAt *time.Time   `json:"deactivatedAt" nullable:"true" doc:"When the account was deactivated; null while it is active."`
	// Listed here, so every client offers only what the service accepts
	// instead of restating its rule (AGENTS.md, "API contract").
	AllowedActions []string `json:"allowedActions" nullable:"false" doc:"What an administrator can ask of this account now: deactivate (Deactivate Member) and reactivate (Reactivate Member). Empty for an administrator's account, which can't be deactivated or reactivated. An action that would change nothing, e.g. deactivating an account already deactivated, is listed and succeeds without a change; one that asks for the password checks it then too. A listed action can still be refused when the account changed since this read. Clients ignore values they don't know."`
}

// TransformSchema lists allowedActions' values from [members.Actions].
func (member) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	actions := members.Actions()
	values := make([]any, 0, len(actions))
	for _, action := range actions {
		values = append(values, memberActionNames[action])
	}
	s.Properties["allowedActions"].Items.Enum = values
	return s
}

// memberActionNames are the API's names of [members.Action] values.
var memberActionNames = map[members.Action]string{
	members.ActionDeactivate: "deactivate",
	members.ActionReactivate: "reactivate",
}

// memberOf returns the response form of m.
func memberOf(m members.Member) member {
	// Empty, not nil: the contract promises a list, never null.
	allowed := m.AllowedActions()
	actions := make([]string, 0, len(allowed))
	for _, action := range allowed {
		actions = append(actions, memberActionNames[action])
	}
	return member{
		ID: m.ID.Int64(), Email: m.Email, Role: m.Role, JoinedAt: m.JoinedAt,
		EmailVerified: m.EmailVerified, TOTPEnabled: m.TOTPEnabled, DeactivatedAt: m.DeactivatedAt,
		AllowedActions: actions,
	}
}

// memberChangeInput names the member a deactivation or reactivation acts on.
type memberChangeInput struct {
	ID int64 `path:"id" minimum:"1" doc:"Member ID from the member list."`
}

// MemberChangeInput names memberChangeInput for embedding.
//
// NOTE: Huma leaves out the parameters of an embedded struct whose field
// name is unexported; embedding this alias gives the field an exported name.
type MemberChangeInput = memberChangeInput

// reactivateMemberInput names the member to reactivate and carries the
// account's current password, with the client address the password check
// counts attempts by.
type reactivateMemberInput struct {
	MemberChangeInput
	addr netip.Addr
	Body passwordProof
}

// Resolve fills the client address for throttling.
func (in *reactivateMemberInput) Resolve(ctx huma.Context) []error {
	return httpapi.ClientAddr(ctx, &in.addr)
}

// changedMember is the member as a deactivation or reactivation saved it.
type changedMember struct {
	Member member `json:"member"`
}

// memberChangeResponses returns the responses deactivation documents beyond
// success, which reactivation adds its password's to.
func memberChangeResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity)

	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "No account has this ID."
	notFound.Content[httpapi.ProblemContentType].Example = memberChangeProblem(account.ErrUserNotFound)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The account is an administrator's. Administrators can't be deactivated or reactivated."
	conflict.Content[httpapi.ProblemContentType].Example = memberChangeProblem(members.ErrAdminTarget)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The ID is not a positive whole number."

	return responses
}

// memberChangeProblem returns the public problem for a known deactivation or
// reactivation error, or err unchanged.
func memberChangeProblem(err error) error {
	switch {
	case errors.Is(err, account.ErrUserNotFound):
		return httpapi.NewProblem(http.StatusNotFound, memberNotFoundType, "Member not found", "This account doesn't exist.")
	case errors.Is(err, members.ErrAdminTarget):
		return httpapi.NewProblem(http.StatusConflict, memberIsAdministratorType, "Member is an administrator", "Administrators can't be deactivated or reactivated.")
	default:
		return err
	}
}

type listedMembers struct {
	Members []member `json:"members" nullable:"false" doc:"Every account, oldest first."`
}

func registerListMembers(api *httpapi.API, handler membersHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "listMembers",
		Method:      http.MethodGet,
		Path:        membersPath,
		Summary:     "List Members",
		Tags:        []string{tagMembers},
		Description: "Lists every account, administrators included, oldest first.",
	}, handler.handleListMembers)
}

func (h membersHandler) handleListMembers(ctx context.Context, _ *struct{}) (*httpapi.Output[listedMembers], error) {
	accounts, err := h.service.List(ctx)
	if err != nil {
		return nil, err
	}
	listed := listedMembers{Members: make([]member, 0, len(accounts))}
	for _, m := range accounts {
		listed.Members = append(listed.Members, memberOf(m))
	}
	return httpapi.Data(listed), nil
}

func registerDeactivateMember(api *httpapi.API, handler membersHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "deactivateMember",
		Method:      http.MethodPost,
		Path:        membersPath + "/{id}/deactivate",
		Summary:     "Deactivate Member",
		Tags:        []string{tagMembers},
		Description: "Ends the member's sessions and unfinished sign-ins, and stops them from signing in until they are reactivated. " +
			"Verification and password reset links already emailed to them stop working for good. " +
			"Until they are reactivated, their mail does not sync, and a message waiting to be sent fails. " +
			"Their account, password, authenticator, and mail are kept. Deactivating a deactivated member changes nothing. " +
			"The change is recorded in the audit log.",
		Responses: memberChangeResponses(api),
	}, handler.handleDeactivateMember)
}

func (h membersHandler) handleDeactivateMember(ctx context.Context, in *memberChangeInput) (*httpapi.Output[changedMember], error) {
	// The actor is the checked session's account, never a request value.
	actor := currentFrom(ctx).Identity.User
	changed, err := h.service.Deactivate(ctx, actor.ID, memberid.From(in.ID))
	if err != nil {
		return nil, memberChangeProblem(err)
	}
	return httpapi.Data(changedMember{Member: memberOf(changed)}), nil
}

func registerReactivateMember(api *httpapi.API, handler membersHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "reactivateMember",
		Method:      http.MethodPost,
		Path:        membersPath + "/{id}/reactivate",
		Summary:     "Reactivate Member",
		Tags:        []string{tagMembers},
		Description: "Checks the signed-in account's password, then lets a deactivated member sign in again with their existing password and authenticator. " +
			"Reactivating an active member changes nothing, and still checks it. The change is recorded in the audit log. " +
			"Wrong passwords count toward the sign-in limits.",
		Responses: reactivateMemberResponses(api),
	}, handler.handleReactivateMember)
}

// reactivateMemberResponses returns the responses reactivation documents
// beyond success.
func reactivateMemberResponses(api *httpapi.API) map[string]*huma.Response {
	responses := memberChangeResponses(api)
	maps.Copy(responses, api.ProblemResponses(http.StatusTooManyRequests))
	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The ID is not a positive whole number, or the signed-in account's password is missing or wrong."
	passwordProofResponses(responses)
	return responses
}

func (h membersHandler) handleReactivateMember(ctx context.Context, in *reactivateMemberInput) (*httpapi.Output[changedMember], error) {
	// The actor is the checked session's account, never a request value.
	actor := currentFrom(ctx).Identity.User
	// Reactivating lets someone in, so a session alone must not do it.
	if err := verifyPasswordProof(ctx, h.sessions, in.Body.CurrentPassword.Text, in.addr); err != nil {
		return nil, err
	}
	changed, err := h.service.Reactivate(ctx, actor.ID, memberid.From(in.ID))
	if err != nil {
		return nil, memberChangeProblem(err)
	}
	return httpapi.Data(changedMember{Member: memberOf(changed)}), nil
}
