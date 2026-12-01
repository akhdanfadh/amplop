package tlstest

import (
	"crypto/tls"
	"crypto/x509"
	"log"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	remove, err := TrustCA()
	if err != nil {
		log.Fatal(err)
	}
	defer remove()
	m.Run()
}

// A client with no roots of its own, as amplop's are, trusts a server with
// [Certificate].
func TestCertificateTrusted(t *testing.T) {
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{Certificate(t)}})
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.(*tls.Conn).Handshake()
	}()

	conn, err := tls.Dial("tcp", listener.Addr().String(), &tls.Config{})
	require.NoError(t, err)

	require.NoError(t, conn.Close())
}

// After [TrustCA] the system's trusted certificates hold the test
// authority alone, so no real authority vouches for a server in a test.
func TestTrustCAOnly(t *testing.T) {
	k, err := programKeys()
	require.NoError(t, err)
	want := x509.NewCertPool()
	require.True(t, want.AppendCertsFromPEM(k.authority))

	system, err := x509.SystemCertPool()

	require.NoError(t, err)
	require.True(t, system.Equal(want), "the system's certificates hold more than the test authority")
}
