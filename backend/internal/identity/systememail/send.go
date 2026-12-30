package systememail

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"amplop/internal/util/emailaddress"
	"amplop/internal/util/sensitive"
)

// maxLoggedReply is how much of a failed send's error is logged.
const maxLoggedReply = 512

var (
	// ErrNotConfigured means no settings are saved, so nothing can be sent.
	ErrNotConfigured = errors.New("system email is not configured")
	// ErrNotTested means the saved settings have not passed a test message,
	// and the message asked for tested settings with [Outgoing.RequireTested].
	ErrNotTested = errors.New("system email has not passed a test")
	// ErrPasswordUnreadable means the saved password cannot be decrypted, e.g.
	// its key is lost.
	ErrPasswordUnreadable = errors.New("the saved system email password cannot be decrypted")

	// errReplyWithheld stands in a private message's [SendError] for the
	// server's reply, which [Service.Send] does not return.
	errReplyWithheld = errors.New("the server's reply to a private message is withheld")
)

// Outgoing is one plain-text message. Its From address and name come from the
// settings it is sent with.
type Outgoing struct {
	Purpose string // names the message in logs, e.g. "test message"
	To      string
	Subject string
	Body    sensitive.Text

	// Private keeps the server's reply out of a failed send's log, since a
	// reply can quote the message. Set it exactly when [Outgoing.Body] holds
	// a secret, something that grants access if read, e.g. a link's token; a
	// reply that quotes only the recipient's address is no reason to.
	Private bool

	// RequireTested sends only with settings that passed a test message,
	// judged on the settings the send would use. Set it for mail nobody
	// asked for, e.g. the recovery notice to other administrators, so amplop
	// does not push it, and retry it, through settings no one has seen
	// work. Mail someone asked for or caused, e.g. a link or the notice of
	// their own reset, goes out whenever settings are configured, so a
	// saved but untested change does not stop it. The change notice does not
	// set it: [Service.SendChangeNotice] says why.
	RequireTested bool
}

// Send sends outgoing with the saved settings, logs a failed send, without the
// server's reply when outgoing is [Outgoing.Private], and returns the
// settings' revision. It returns [emailaddress.ErrInvalid] for an invalid
// [Outgoing.To] before reading the settings, [ErrNotConfigured] when nothing
// is saved, [ErrNotTested] when [Outgoing.RequireTested] is set and the
// settings have not passed a test, [ErrPasswordUnreadable] after clearing
// the tested time when the password cannot be decrypted, a [*SendError]
// when the server or network fails, without the server's reply when
// outgoing is private, and the [Sender]'s other errors unchanged. Every
// error after the settings are read comes with their revision. The features
// that email a link or a notice call it, each with a text of its own, and so
// does [Service.SendTestMessage].
func (s *Service) Send(ctx context.Context, outgoing Outgoing) (int64, error) {
	// 1. Refuse an invalid recipient before reading the settings.
	to, err := emailaddress.Parse(outgoing.To)
	if err != nil {
		return 0, err
	}

	// 2. Read the settings, and refuse missing or untested ones before
	// decrypting anything.
	saved, err := s.storage.ReadSystemEmail(ctx)
	if err != nil {
		return 0, err
	}
	if revision, err := CheckSettings(saved, outgoing.RequireTested); err != nil {
		return revision, err
	}

	// 3. Send with them.
	outgoing.To = to
	err = s.sendWith(ctx, *saved, outgoing)
	if errors.Is(err, ErrPasswordUnreadable) {
		// Settings that cannot be decrypted cannot send, so they have not
		// passed. Settings saved since the read keep their own tested time, as
		// the query says. Clearing the tested time pauses registration until a
		// test message passes.
		err = errors.Join(err, s.storage.UpdateSystemEmailTestedAt(ctx, saved.Revision, nil))
	}
	return saved.Revision, err
}

// sendWith sends outgoing, whose recipient is a parsed address, with settings,
// and logs a failed send as [Service.Send] says. It returns
// [ErrPasswordUnreadable] when the password cannot be decrypted, and otherwise
// what [Service.Send] returns for a failed send. It saves nothing. It does not
// look at [Outgoing.RequireTested]; the caller checks.
func (s *Service) sendWith(ctx context.Context, settings Record, outgoing Outgoing) error {
	// Decrypt the password.
	var password sensitive.Text
	if !settings.Password.IsZero() {
		plaintext, err := s.keys.Open(settings.Password, passwordOwner(settings.Server))
		if err != nil {
			return fmt.Errorf("%w: %w", ErrPasswordUnreadable, err)
		}
		password = plaintext
	}

	message := Message{
		FromAddress: settings.FromAddress,
		FromName:    settings.FromName,
		To:          outgoing.To,
		Subject:     outgoing.Subject,
		Body:        outgoing.Body,
	}
	// The reply can quote the message, in any encoding or cut anywhere, so
	// no part of a private one's leaves here, in the log or in the error.
	err := withheld(s.sender.Send(ctx, settings.Server, password, message), outgoing.Private)
	if failed, ok := errors.AsType[*SendError](err); ok {
		attrs := []slog.Attr{slog.String("purpose", outgoing.Purpose), slog.Any("reason", failed.Reason),
			slog.String("host", settings.Host), slog.Int("port", settings.Port), slog.Any("security", settings.Security), slog.String("username", settings.Username)}
		if failed.Unconfirmed {
			attrs = append(attrs, slog.Bool("unconfirmed", true))
		}
		if failed.Code != "" {
			attrs = append(attrs, slog.String("code", failed.Code))
		}
		// The sender hides the credentials and the recipient's address in a
		// reply that is kept, which can still name the username, and can be
		// long, so only its start is kept.
		attrs = append(attrs, slog.String("err", truncate(failed.Err.Error(), maxLoggedReply)))
		s.logger.LogAttrs(ctx, slog.LevelWarn, "system email send failed", attrs...)
	}
	return err
}

// withheld returns err with a [SendError]'s Err replaced when private is
// set: by the context's error for a caller's cancellation, and by
// [errReplyWithheld] otherwise. It returns err as it is when private is not
// set.
func withheld(err error, private bool) error {
	failed, ok := errors.AsType[*SendError](err)
	if !private || !ok {
		return err
	}
	copied := *failed
	switch {
	// A cancellation stays findable with errors.Is, as for any other
	// message, but only as the context's own error, which holds no reply.
	case errors.Is(failed.Err, context.Canceled):
		copied.Err = context.Canceled
	case errors.Is(failed.Err, context.DeadlineExceeded):
		copied.Err = context.DeadlineExceeded
	// The reply can quote the message, and a caller that logs or returns
	// the error would carry it on, so only the step, the code and the flags
	// leave Send.
	default:
		copied.Err = errReplyWithheld
	}
	return &copied
}

// CheckSettings returns [ErrNotConfigured] when saved is nil, and
// [ErrNotTested] when requireTested is set and saved has not passed a test.
// It returns the revision of saved, 0 when nil, with either error.
func CheckSettings(saved *Record, requireTested bool) (int64, error) {
	if saved == nil {
		return 0, ErrNotConfigured
	}
	if requireTested && saved.TestedAt == nil {
		return saved.Revision, ErrNotTested
	}
	return saved.Revision, nil
}

// truncate returns s cut to at most n bytes, keeping valid UTF-8, followed by
// "…" when it was cut.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
