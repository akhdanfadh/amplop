package smtp

import (
	"errors"
	"io"
	"net"
	"strconv"
	"strings"

	gosmtp "github.com/emersion/go-smtp"

	"amplop/internal/identity/systememail"
)

// failed returns err as a [*systememail.SendError] with reason, the numbers of
// a refusal err holds, and permanent when that is a 5xx reply.
func failed(reason systememail.Reason, err error) *systememail.SendError {
	// Checked here, where every SendError is made, so no step and no
	// rewrap, e.g. a timeout's, loses it. go-smtp documents a 4xx or 5xx
	// reply as an *SMTPError.
	smtpErr, ok := errors.AsType[*gosmtp.SMTPError](err)
	code := ""
	if ok {
		code = strings.TrimSpace(strconv.Itoa(smtpErr.Code) + " " + enhancedCode(smtpErr.EnhancedCode))
	}
	return &systememail.SendError{Reason: reason, Code: code, Err: err, Permanent: ok && smtpErr.Code >= 500}
}

// refused returns err as a [*systememail.SendError] with reason, or with
// connect when the server dropped the connection or passed the reply limit.
func refused(reason systememail.Reason, err error) *systememail.SendError {
	// A connection amplop closed itself, when time ran out or the caller
	// gave up, keeps the step that was waiting, which [Sender.Send] names.
	if errors.Is(err, net.ErrClosed) {
		return failed(reason, err)
	}
	// Otherwise the step's reason applies only when the server answered it.
	var opErr *net.OpError
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, errTooLong) || errors.As(err, &opErr) {
		return failed(systememail.ReasonConnect, err)
	}
	return failed(reason, err)
}
