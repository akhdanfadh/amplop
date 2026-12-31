package identityapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/session"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/duration"
	"amplop/internal/util/emailaddress"
)

const systemEmailPath = "/system-email"

const (
	emailNotSentType         = httpapi.ProblemPrefix + "email-not-sent"
	testMessageThrottledType = httpapi.ProblemPrefix + "test-message-throttled"
)

type systemEmailHandler struct {
	sessions *session.Service
	service  *systememail.Service
}

func registerSystemEmail(api *httpapi.API, sessions *session.Service, service *systememail.Service) {
	handler := systemEmailHandler{sessions: sessions, service: service}

	registerGetSystemEmail(api, handler)
	registerSaveSystemEmail(api, handler)
	registerSendSystemEmailTestMessage(api, handler)
}

// emailNotSentProblem returns the 502 problem for a system email whose send
// failed as failed says.
func emailNotSentProblem(failed *systememail.SendError) *httpapi.Problem {
	// The step alone: [systememail.Service.Send] has logged the failure with
	// the same request ID, and the server's reply, which can name the
	// username, only where the message holds no secret.
	cause := fmt.Errorf("send failed at %s", failed.Reason)
	return httpapi.NewFailure(cause, http.StatusBadGateway, emailNotSentType, "Email not sent", "The email could not be sent. Try again later.")
}

type systemEmail struct {
	Settings *systemEmailSettings `json:"settings,omitempty" doc:"Absent while no settings are saved."`
}

type systemEmailSettings struct {
	Host             string               `json:"host"`
	Port             int                  `json:"port"`
	Security         systememail.Security `json:"security" enum:"tls,starttls,none"`
	Username         string               `json:"username" doc:"Empty when the server needs no sign-in."`
	HasPassword      bool                 `json:"hasPassword" doc:"Whether a password is saved. The password itself is never returned."`
	FromAddress      string               `json:"fromAddress"`
	FromName         string               `json:"fromName"`
	TestedAt         *time.Time           `json:"testedAt" nullable:"true" doc:"When these settings last passed a test message; null if they have not, or if a later test failed or their password can't be read."`
	SavedAt          time.Time            `json:"savedAt" doc:"When these settings were saved."`
	SavedByEmail     string               `json:"savedByEmail" doc:"The email address of the administrator whose account saved them."`
	ChangeShownUntil *time.Time           `json:"changeShownUntil" nullable:"true" doc:"Until when a client tells every administrator that these settings replaced others; null when they replaced none, and once that time has passed."`
}

func registerGetSystemEmail(api *httpapi.API, handler systemEmailHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "getSystemEmail",
		Method:      http.MethodGet,
		Path:        systemEmailPath,
		Summary:     "Get System Email Settings",
		Tags:        []string{tagSystemEmail},
		Description: "The instance's own sender, separate from members' mailboxes. The password is never returned.",
	}, handler.handleGetSystemEmail)
}

func (h systemEmailHandler) handleGetSystemEmail(ctx context.Context, _ *struct{}) (*httpapi.Output[systemEmail], error) {
	settings, err := h.service.Settings(ctx)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		return httpapi.Data(systemEmail{}), nil
	}
	return httpapi.Data(systemEmail{Settings: systemEmailSettingsOf(*settings)}), nil
}

func systemEmailSettingsOf(settings systememail.Settings) *systemEmailSettings {
	return &systemEmailSettings{
		Host:             settings.Host,
		Port:             settings.Port,
		Security:         settings.Security,
		Username:         settings.Username,
		HasPassword:      settings.HasPassword,
		FromAddress:      settings.FromAddress,
		FromName:         settings.FromName,
		TestedAt:         settings.TestedAt,
		SavedAt:          settings.SavedAt,
		SavedByEmail:     settings.SavedByEmail,
		ChangeShownUntil: settings.ChangeShownUntil,
	}
}

// newSystemEmailSettings is the save request body. The web app words its
// limits as field errors.
type newSystemEmailSettings struct {
	Host        string               `json:"host" maxLength:"253" pattern:"\\S" patternDescription:"not blank"`
	Port        int                  `json:"port" minimum:"1" maximum:"65535"`
	Security    systememail.Security `json:"security" enum:"tls,starttls,none"`
	Username    string               `json:"username,omitempty" maxLength:"254" doc:"Omit or leave empty for a server that needs no sign-in."`
	Password    httpapi.SecretText   `json:"password,omitempty" writeOnly:"true" maxLength:"255" doc:"The mail server's password. Omit or leave empty to keep the saved one, if the host, port, and username are unchanged."`
	FromAddress string               `json:"fromAddress" format:"idn-email" minLength:"3" maxLength:"254" doc:"Letters A to Z are saved in lowercase."`
	FromName    string               `json:"fromName" maxLength:"64" pattern:"\\S" patternDescription:"not blank"`
	// The administrator's own password; Password is the mail server's.
	PasswordProof
}

func registerSaveSystemEmail(api *httpapi.API, handler systemEmailHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "saveSystemEmail",
		Method:      http.MethodPut,
		Path:        systemEmailPath,
		Summary:     "Save System Email Settings",
		Tags:        []string{tagSystemEmail},
		Description: "Checks the account's password, then replaces the saved settings. Saving clears the tested time until a test message passes. The save is recorded in the audit log, without setting values. If it replaced saved settings, amplop emails every active administrator about it, through the replaced settings. Wrong account passwords count toward the sign-in limits.",
		Responses:   saveSystemEmailResponses(api),
	}, handler.handleSaveSystemEmail)
}

func (h systemEmailHandler) handleSaveSystemEmail(ctx context.Context, in *passwordProofInput[newSystemEmailSettings]) (*httpapi.Output[systemEmail], error) {
	// The actor is the checked session's account, never a request value.
	current := currentFrom(ctx)
	// 1. Check the password before the service's own rules, so a wrong one is
	// counted also beside a setting they refuse.
	if err := verifyPasswordProof(ctx, h.sessions, in.Body.CurrentPassword.Text, in.addr); err != nil {
		return nil, err
	}
	// 2. Save. Huma's patterns accept surrounding spaces, which DNS and SASL would
	// not; a blank username means no sign-in. The service checks the From address.
	saved, err := h.service.Save(ctx, current.Identity.User.ID, current.Session.ID(), systememail.Input{
		Server: systememail.Server{
			Host:     strings.TrimSpace(in.Body.Host),
			Port:     in.Body.Port,
			Security: in.Body.Security,
			Username: strings.TrimSpace(in.Body.Username),
		},
		Password:    in.Body.Password.Text,
		FromAddress: in.Body.FromAddress,
		FromName:    in.Body.FromName,
	})
	if err != nil {
		return nil, saveSystemEmailProblem(err)
	}
	return httpapi.Data(systemEmail{Settings: systemEmailSettingsOf(saved)}), nil
}

func saveSystemEmailResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs or the account's password are invalid, or the settings do not fit together."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"cleartextUsername":       {Value: saveSystemEmailProblem(systememail.ErrCleartextUsername)},
		"passwordWithoutUsername": {Value: saveSystemEmailProblem(systememail.ErrPasswordWithoutUsername)},
		"passwordRequired":        {Value: saveSystemEmailProblem(systememail.ErrPasswordRequired)},
	}
	passwordProofResponses(responses)
	return responses
}

func saveSystemEmailProblem(err error) error {
	var input httpapi.InputError
	switch {
	case errors.Is(err, systememail.ErrSessionEnded):
		return httpapi.Unauthenticated()
	case errors.Is(err, systememail.ErrCleartextUsername):
		input = httpapi.InputError{Location: "body.security", Message: "Choose TLS or STARTTLS to sign in with a username."}
	case errors.Is(err, systememail.ErrPasswordWithoutUsername):
		input = httpapi.InputError{Location: "body.username", Message: "Enter the username for this password."}
	case errors.Is(err, systememail.ErrPasswordRequired):
		input = httpapi.InputError{Location: "body.password", Message: "Enter the password for this server and username."}
	case errors.Is(err, systememail.ErrInvalidHost):
		input = httpapi.InputError{Location: "body.host", Message: "Enter a host name without control characters."}
	case errors.Is(err, systememail.ErrInvalidUsername):
		input = httpapi.InputError{Location: "body.username", Message: "Enter a username without control characters."}
	case errors.Is(err, systememail.ErrInvalidPassword):
		input = httpapi.InputError{Location: "body.password", Message: "Enter a password of at most 255 bytes, without control characters."}
	case errors.Is(err, systememail.ErrInvalidFromName):
		input = httpapi.InputError{Location: "body.fromName", Message: "Enter a name without control characters."}
	case errors.Is(err, emailaddress.ErrInvalid):
		return httpapi.InvalidEmail("body.fromAddress")
	default:
		return err
	}
	return httpapi.InvalidInput(input)
}

const systemEmailNotConfiguredType = httpapi.ProblemPrefix + "system-email-not-configured"

type systemEmailTestMessageRecipient struct {
	Recipient string `json:"recipient" format:"idn-email" maxLength:"254" doc:"Where to send the test message. Letters A to Z are sent in lowercase."`
}

// testMessageStatus is whether the server accepted the test message.
type testMessageStatus string

const (
	testMessageAccepted testMessageStatus = "accepted"
	testMessageFailed   testMessageStatus = "failed"
)

type systemEmailTestMessageResult struct {
	Status testMessageStatus  `json:"status" enum:"accepted,failed" doc:"Accepted means the server took the message for delivery, not that it arrived."`
	Reason systememail.Reason `json:"reason,omitempty" enum:"connect,tls,auth,sender,recipient,timeout" doc:"The step that failed. Present only when status is failed."`
}

// testMessageLimitDescription states the limits on test messages, for the
// API's description.
func testMessageLimitDescription() string {
	short, long := systememail.TestMessageLimits()
	return fmt.Sprintf("At most %d test messages in %s and %d in %s, for all administrators together. One that fails counts too.",
		short.Max, duration.Words(short.Window), long.Max, duration.Words(long.Window))
}

func registerSendSystemEmailTestMessage(api *httpapi.API, handler systemEmailHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "sendSystemEmailTestMessage",
		Method:      http.MethodPost,
		Path:        systemEmailPath + "/test-message",
		Summary:     "Send Test Message",
		Tags:        []string{tagSystemEmail},
		Description: "Sends a test message with the saved settings. A server or network refusal is a failed result, not an error. A pass records the tested time; a failure clears it. Test messages are not audited. " + testMessageLimitDescription(),
		Responses:   sendSystemEmailTestMessageResponses(api),
	}, handler.handleSendSystemEmailTestMessage)
}

func (h systemEmailHandler) handleSendSystemEmailTestMessage(ctx context.Context, in *struct {
	Body systemEmailTestMessageRecipient
}) (*httpapi.Output[systemEmailTestMessageResult], error) {
	// The actor is the checked session's account, never a request value.
	current := currentFrom(ctx)
	result, err := h.service.SendTestMessage(ctx, current.Identity.User.ID, current.Session.ID(), in.Body.Recipient)
	if err != nil {
		return nil, sendSystemEmailTestMessageProblem(err)
	}
	if !result.Accepted {
		return httpapi.Data(systemEmailTestMessageResult{Status: testMessageFailed, Reason: result.Reason}), nil
	}
	return httpapi.Data(systemEmailTestMessageResult{Status: testMessageAccepted}), nil
}

func sendSystemEmailTestMessageResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No system email settings are saved."
	conflict.Content[httpapi.ProblemContentType].Example = sendSystemEmailTestMessageProblem(systememail.ErrNotConfigured)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The recipient is missing or not a single email address."

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many test messages were sent recently."
	throttled.Content[httpapi.ProblemContentType].Example = sendSystemEmailTestMessageProblem(systememail.ErrTestMessageThrottled)
	return responses
}

func sendSystemEmailTestMessageProblem(err error) error {
	if errors.Is(err, emailaddress.ErrInvalid) {
		return httpapi.InvalidEmail("body.recipient")
	}
	if errors.Is(err, systememail.ErrNotConfigured) {
		return httpapi.NewProblem(http.StatusConflict, systemEmailNotConfiguredType, "System email not configured", "Save the system email settings before sending a test message.")
	}
	if errors.Is(err, systememail.ErrSessionEnded) {
		return httpapi.Unauthenticated()
	}
	if errors.Is(err, systememail.ErrTestMessageThrottled) {
		return httpapi.RetryAfter(httpapi.NewProblem(http.StatusTooManyRequests, testMessageThrottledType, "Too many test messages", "Too many test messages were sent recently."), err)
	}
	return err
}
