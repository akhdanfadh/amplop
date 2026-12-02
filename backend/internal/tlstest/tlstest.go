// Package tlstest gives a test program one certificate authority, trusted
// in place of the system's, and a server certificate it signs, so a client
// built as amplop builds it, trusting the system's certificates, reaches a
// stand-in over TLS.
package tlstest

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/madflojo/testcerts"
	"github.com/stretchr/testify/require"
)

// trusted is set once [TrustCA] has made the system roots the authority.
var trusted atomic.Bool

// programKeys returns the program's certificate authority and the one
// server certificate it signs, made on first use.
//
// NOTE: testcerts makes both valid for two hours from then, a span it
// does not let a caller change; a test program runs for minutes.
var programKeys = sync.OnceValues(func() (*keys, error) {
	authority := testcerts.NewCA()
	// NewCA returns no error: one that failed has no certificate.
	if authority.PublicKey() == nil {
		return nil, errors.New("tlstest: testcerts made no certificate authority")
	}
	pair, err := authority.NewKeyPairFromConfig(testcerts.KeyPairConfig{
		Domains:     []string{"localhost"},
		IPAddresses: []string{"127.0.0.1", "::1"},
	})
	if err != nil {
		return nil, err
	}
	server, err := tls.X509KeyPair(pair.PublicKey(), pair.PrivateKey())
	if err != nil {
		return nil, err
	}
	return &keys{authority: authority.PublicKey(), server: server}, nil
})

// keys holds the program's authority and its server certificate.
type keys struct {
	authority []byte // its certificate, PEM-encoded
	server    tls.Certificate
}

// TrustCA makes the program's authority the only one the system's trusted
// certificates hold: it writes the authority's certificate to a new
// directory and points SSL_CERT_FILE and SSL_CERT_DIR at it. A package's
// TestMain calls it before anything in the program uses TLS:
//
//	func TestMain(m *testing.M) {
//		remove, err := tlstest.TrustCA()
//		if err != nil {
//			log.Fatal(err)
//		}
//		defer remove()
//		m.Run()
//	}
//
// It returns a function that removes the directory, or an error if the
// file cannot be written or the program loaded the system's certificates
// before the call.
//
// DESIGN: this replaces the system's trusted certificates for the whole
// test program, so no test in it reaches a server a real authority
// vouches for. Go reads both variables when it first loads the system's
// certificates, once per process, and since Go 1.27 on macOS and Windows
// too, in place of the platform's verifier ([x509.SystemCertPool]).
// Without SSL_CERT_DIR, Go on Linux would still add the certificates in
// /etc/ssl/certs.
func TrustCA() (remove func(), err error) {
	k, err := programKeys()
	if err != nil {
		return nil, err
	}

	// 1. Write the authority's certificate to a directory of its own.
	dir, err := os.MkdirTemp("", "amplop-test-ca-")
	if err != nil {
		return nil, err
	}
	remove = func() { os.RemoveAll(dir) } //nolint:errcheck // A directory left in the system's temporary folder harms nothing.
	file := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(file, k.authority, 0o600); err != nil {
		remove()
		return nil, err
	}

	// 2. Point Go's system certificates at it, before anything loads them.
	if err := errors.Join(os.Setenv("SSL_CERT_FILE", file), os.Setenv("SSL_CERT_DIR", dir)); err != nil {
		remove()
		return nil, err
	}

	// 3. Verify the server certificate with no Roots, against the system's
	// certificates, as amplop's clients do. It fails if they were loaded
	// before step 2.
	if _, err := k.server.Leaf.Verify(x509.VerifyOptions{DNSName: "localhost"}); err != nil {
		remove()
		return nil, fmt.Errorf("tlstest: the system's certificates leave out the test authority; were they loaded before TrustCA? %w", err)
	}
	trusted.Store(true)
	return remove, nil
}

// Certificate returns a server certificate for 127.0.0.1, ::1, and
// localhost, signed by the program's authority. It fails the test if
// [TrustCA] has not run in this program, since no client would trust the
// certificate.
func Certificate(t testing.TB) tls.Certificate {
	t.Helper()

	certificate, err := ServerCertificate()
	require.NoError(t, err)
	return certificate
}

// ServerCertificate is [Certificate] for code that runs outside a test,
// e.g. a test program's shared setup. It returns an error instead.
func ServerCertificate() (tls.Certificate, error) {
	if !trusted.Load() {
		return tls.Certificate{}, errors.New("tlstest: call tlstest.TrustCA from the package's TestMain")
	}
	k, err := programKeys()
	if err != nil {
		return tls.Certificate{}, err
	}
	return k.server, nil
}
