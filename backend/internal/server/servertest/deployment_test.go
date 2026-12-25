package servertest

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// An address in any field is found, as it is or in a URL, except in the
// two texts that hold an "@" for another reason.
func TestLinesWithAddress(t *testing.T) {
	t.Parallel()
	// Given lines that may hold an "@", and lines with a person's address.
	allowed := `level=WARN msg="system email send failed" username=amplop@example.com err="SMTP error 535"` + "\n" +
		`level=INFO msg="Connecting to system database" database_url="postgres://postgres@127.0.0.1:5432/amplop"` + "\n" +
		`level=ERROR msg="failed to create system database" error="system database postgres://postgres@127.0.0.1:5432/amplop is at schema version 0"` + "\n"
	inError := `level=WARN msg="recovery notice failed" err="send to alice@example.com: refused"` + "\n"
	inURL := `level=WARN msg="sync step failed" err="Get \"https://example.com/?q=alice%40example.com\": EOF"` + "\n"
	inUsername := `level=INFO msg="registration asked" username=alice@example.com` + "\n"

	// When the log is searched.
	got := linesWithAddress(allowed + inError + inURL + inUsername)

	// Then the person's lines are found, also under the user name's field.
	assert.Equal(t, []string{inError, inURL, inUsername}, got)
}
