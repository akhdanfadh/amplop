package httpapi

import (
	"errors"
	"io"
	"net"

	"github.com/gin-gonic/gin"
)

// errBodyUnreadable stands for a failed read of a request's body whose own
// text can quote what was sent.
var errBodyUnreadable = errors.New("request body cannot be read")

// withRequestBody lets the handler read the request's body as a
// [requestBody].
func withRequestBody() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ctx.Request.Body = requestBody{ctx.Request.Body}
		ctx.Next()
	}
}

// requestBody is a request's body whose failed Read quotes nothing of what
// was sent: Huma answers most such failures with a 500, whose cause is
// logged.
type requestBody struct{ io.ReadCloser }

// Read reads as the body does. Its error is the body's own when that is
// [io.EOF], [io.ErrUnexpectedEOF], which nearly every body cut off gives, or a
// [net.Error], e.g. a timeout or a broken connection, and [errBodyUnreadable]
// for any other.
//
// DESIGN: any other error is replaced, not only those known to quote the
// body, since net/http does not document which errors a read returns. The
// answer stays a 500, though the client causes most of these (#46 tracks the
// answer to a body cut off midway).
func (b requestBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == nil || err == io.EOF || err == io.ErrUnexpectedEOF {
		return n, err
	}
	if _, ok := err.(net.Error); ok {
		return n, err
	}
	return n, errBodyUnreadable
}
