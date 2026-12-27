package outbound

import (
	"log"
	"os"
	"testing"

	"amplop/internal/testkit/tlstest"
)

// proxyAddress is where the environment's proxy variables point, a port
// nothing listens on.
const proxyAddress = "127.0.0.1:1"

// TestMain makes the program's test authority the only one the system's
// trusted certificates hold, so a [Client] as [NewPublicClient] builds it
// trusts a test's server. It also names a proxy in the environment, which
// net/http reads once per process, for TestClientProxyIgnored.
func TestMain(m *testing.M) {
	if err := os.Setenv("HTTPS_PROXY", "http://"+proxyAddress); err != nil {
		log.Fatal(err)
	}
	remove, err := tlstest.TrustCA()
	if err != nil {
		log.Fatal(err)
	}
	defer remove()
	m.Run()
}
