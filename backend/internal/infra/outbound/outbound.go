// Package outbound opens the server's connections to chosen addresses: those
// that reach amplop through the app or through a message, not from its code
// or the operator's settings. It checks the IP address each connection is
// about to use, by the rule that fits who chose it:
//
//   - An administrator, for a mail server: [NewFloorDial]. It refuses what no
//     mail server uses, e.g. a cloud's metadata service, and allows the
//     operator's own network, where a mail relay may run.
//   - A member's client, or a stranger through a message: [NewPublicClient].
//     It reaches public addresses alone, over HTTPS.
//
// DESIGN: the check runs as a connection is opened, on the resolved address.
// A check on the name would miss one that resolves to a public address when
// checked and to a private one when dialed (DNS rebinding). The name lookup
// itself is not checked: in Docker the resolver is at 127.0.0.11.
//
// The rule is fixed when a dial function or a [Client] is made, never read
// from a request, and a Client opens a connection for each request, so none
// goes out on a connection another rule allowed. A later rule for HTTP gets a
// client of its own.
//
// The floor comes before the rest, so that a list of addresses an operator
// allows, once a feature needs one, cannot open it (#252 tracks the list).
//
// The tables are amplop's own (addresses.go), since the standard library has
// no complete one. A test holds them to the registries IANA publishes, saved
// in testdata. To refresh those, download both files again and give each new
// block a row in the test:
//
//	https://www.iana.org/assignments/iana-ipv4-special-registry/iana-ipv4-special-registry-1.csv
//	https://www.iana.org/assignments/iana-ipv6-special-registry/iana-ipv6-special-registry-1.csv
package outbound

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
)

// ErrRefused means a rule refused the address a connection was about to use,
// so none was opened to it.
var ErrRefused = errors.New("address refused")

// errTooManyAddresses stops the tries past [maxAddresses]. [net.Dialer]
// returns the first address's error, so no caller sees this one.
var errTooManyAddresses = errors.New("too many addresses")

// maxAddresses is how many of a name's addresses one dial tries. Whoever owns
// a name chooses how many it has, up to thousands, and each one refused is a
// line in the log, each one allowed a connection. amplop's own choice: twice
// the 16 of web.push.apple.com, the most of 20 mail and push services looked
// up in December 2026.
const maxAddresses = 32

// NewFloorDial returns a function that opens a connection as
// [net.Dialer.DialContext] does, for an address an administrator chose. It
// refuses an address of the floor with [ErrRefused] and logs that to logger;
// loopback and private addresses, and any port, are allowed. When a name has
// several addresses it tries the others, maxAddresses in all, and returns the
// first one's error if none connects.
func NewFloorDial(logger *slog.Logger) func(ctx context.Context, network, address string) (net.Conn, error) {
	return guard{rule: floorRule, logger: logger}.dial
}

// guard opens connections to the addresses its rule allows.
type guard struct {
	rule   rule
	logger *slog.Logger
	dialer net.Dialer // dial adds the check to a copy
}

// dial opens a connection to address, checking each IP address it resolves to
// right before connecting to it, and trying [maxAddresses] of them at most.
func (g guard) dial(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := g.dialer
	var tried atomic.Int64 // IPv4 and IPv6 addresses are tried side by side
	dialer.ControlContext = func(ctx context.Context, network, address string, conn syscall.RawConn) error {
		if tried.Add(1) > maxAddresses {
			return errTooManyAddresses
		}
		return g.control(ctx, network, address, conn)
	}
	return dialer.DialContext(ctx, network, address)
}

// control returns an error wrapping [ErrRefused] unless the guard's rule
// allows address, the IP address and port about to be dialed.
func (g guard) control(ctx context.Context, _, address string, _ syscall.RawConn) error {
	// An address with no IP, e.g. a Unix socket's path, fits no rule.
	target, err := netip.ParseAddrPort(address)
	if err == nil && g.rule.allows(target.Addr()) {
		return nil
	}
	// The name is not logged: a member's client or a stranger may have
	// written it. The caller logs what it was connecting for, in its own
	// terms, e.g. system email's settings.
	g.logger.WarnContext(ctx, "outbound connection refused", "addr", address, "rule", g.rule)
	return fmt.Errorf("%w by the %s rule", ErrRefused, g.rule)
}
