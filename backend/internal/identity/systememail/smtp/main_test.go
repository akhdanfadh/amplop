package smtp

import (
	"log"
	"testing"

	"amplop/internal/testkit/tlstest"
)

// TestMain makes the program's test authority the only one the system's
// trusted certificates hold. Servers from smtptest present certificates it
// signed, so a [Sender] with no roots of its own, as [NewSender] builds it,
// trusts them.
func TestMain(m *testing.M) {
	remove, err := tlstest.TrustCA()
	if err != nil {
		log.Fatal(err)
	}
	defer remove()
	m.Run()
}
