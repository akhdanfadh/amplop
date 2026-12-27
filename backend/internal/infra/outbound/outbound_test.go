package outbound

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"

	"amplop/internal/infra/logging"
	"amplop/internal/util/microtime"
)

// resolveNames makes the program's name lookups ask a DNS server of the
// test's own until the test ends. It knows names alone: each name's
// addresses, by the name with its final dot.
func resolveNames(t *testing.T, names map[string][]string) {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	go func() {
		buffer := make([]byte, 1500)
		for {
			n, client, err := conn.ReadFrom(buffer)
			if err != nil {
				return
			}
			var message dnsmessage.Message
			if message.Unpack(buffer[:n]) != nil || len(message.Questions) != 1 {
				continue
			}
			question := message.Questions[0]
			addresses, known := names[question.Name.String()]
			message.Response = true
			message.Additionals = nil
			if !known {
				message.RCode = dnsmessage.RCodeNameError
			}
			for _, address := range addresses {
				var body dnsmessage.ResourceBody
				addr := netip.MustParseAddr(address)
				switch {
				case addr.Is4() && question.Type == dnsmessage.TypeA:
					body = &dnsmessage.AResource{A: addr.As4()}
				case addr.Is6() && question.Type == dnsmessage.TypeAAAA:
					body = &dnsmessage.AAAAResource{AAAA: addr.As16()}
				default:
					continue
				}
				message.Answers = append(message.Answers, dnsmessage.Resource{
					Header: dnsmessage.ResourceHeader{Name: question.Name, Type: question.Type, Class: question.Class},
					Body:   body,
				})
			}
			answer, err := message.Pack()
			if err != nil {
				continue
			}
			_, _ = conn.WriteTo(answer, client)
		}
	}()

	reachResolver(t, func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", conn.LocalAddr().String())
	})
}

// reachResolver makes the program's name lookups reach their DNS server by
// dial until the test ends. A [net.Dialer] with no resolver of its own, as
// the guard's, uses [net.DefaultResolver].
func reachResolver(t *testing.T, dial dialFunc) {
	t.Helper()
	before := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: dial}
	t.Cleanup(func() { net.DefaultResolver = before })
}

// lookupLimit is a time to end a lookup in that Go would not end it in by
// itself: its resolver gives each try 5 seconds (resolv.conf(5), "timeout").
const lookupLimit = time.Second

// inBubbleWithoutDNS runs test in a synctest bubble, whose clock is fake, so
// nothing waits, with a DNS server that never answers.
func inBubbleWithoutDNS(t *testing.T, test func(t *testing.T)) {
	t.Helper()
	// NOTE: Go's first lookup in a process makes channels that later lookups
	// share. Made inside a bubble they would belong to it, and the next
	// bubble's lookup would crash the test program, so one runs before.
	_, err := (&net.Resolver{PreferGo: true}).LookupHost(t.Context(), "localhost")
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		reachResolver(t, func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		test(t)
	})
}

// closedPort returns a local port with nothing listening.
func closedPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())
	return strconv.Itoa(port)
}

// Each address of a name that is tried is checked, not only the first, and a
// refusal is logged with the address and the request's ID, never the name.
func TestDialEachAddress(t *testing.T) {
	// Given a name whose first address, Go puts loopback first (RFC 6724),
	// has nothing listening, and whose second is a metadata service.
	var log bytes.Buffer
	dial := NewFloorDial(logging.New(&log))
	resolveNames(t, map[string][]string{"mail.example.com.": {"127.0.0.1", "169.254.169.254"}})
	port := closedPort(t)
	// Without the check, the second connection waits for an answer nobody
	// may give.
	ctx, cancel := context.WithTimeout(logging.WithRequestID(t.Context(), "a-request"), testTimeout)
	defer cancel()

	// When a connection to it is opened while serving a request.
	_, err := dial(ctx, "tcp", net.JoinHostPort("mail.example.com", port))

	// Then the first address's failure comes back, and the second was
	// refused.
	require.ErrorContains(t, err, "dial tcp 127.0.0.1:"+port)
	require.NotErrorIs(t, err, ErrRefused)
	assert.Contains(t, log.String(), `level=WARN msg="outbound connection refused" addr=169.254.169.254:`+port+" rule=floor request_id=a-request\n")
	assert.NotContains(t, log.String(), "example")
}

// A name's owner chooses how many addresses it has, so a dial that tried them
// all would log as many refusals as they like.
func TestDialRefusalsLogged(t *testing.T) {
	// Given a name with more addresses than a dial tries, all refused.
	var log bytes.Buffer
	dial := NewFloorDial(slog.New(slog.NewTextHandler(&log, nil)))
	addresses := make([]string, maxAddresses+8)
	for i := range addresses {
		addresses[i] = fmt.Sprintf("169.254.1.%d", i+1)
	}
	resolveNames(t, map[string][]string{"mail.example.com.": addresses})

	// When a connection to it is opened.
	_, err := dial(t.Context(), "tcp", "mail.example.com:25")

	// Then the refusal comes back, and the tried ones alone were logged.
	require.ErrorIs(t, err, ErrRefused)
	assert.Equal(t, maxAddresses, strings.Count(log.String(), "outbound connection refused"))
}

// Each dial counts its own tries, so a name with many addresses leaves the
// next connection its full number.
func TestDialLimitAnew(t *testing.T) {
	// Given a dial function that has tried as many addresses as one dial may.
	var log bytes.Buffer
	dial := NewFloorDial(slog.New(slog.NewTextHandler(&log, nil)))
	addresses := make([]string, maxAddresses)
	for i := range addresses {
		addresses[i] = fmt.Sprintf("169.254.1.%d", i+1)
	}
	resolveNames(t, map[string][]string{"mail.example.com.": addresses})
	_, err := dial(t.Context(), "tcp", "mail.example.com:25")
	require.ErrorIs(t, err, ErrRefused)
	log.Reset()

	// When it dials again.
	_, err = dial(t.Context(), "tcp", "mail.example.com:25")

	// Then it tries as many again.
	require.ErrorIs(t, err, ErrRefused)
	assert.Equal(t, maxAddresses, strings.Count(log.String(), "outbound connection refused"))
}

// The floor's dial has no timeout of its own: its caller's context ends it.
func TestFloorDialEndsWithCaller(t *testing.T) {
	inBubbleWithoutDNS(t, func(t *testing.T) {
		// Given a caller with less time than a lookup takes to give up.
		dial := NewFloorDial(slog.New(slog.DiscardHandler))
		ctx, cancel := context.WithTimeout(t.Context(), lookupLimit)
		defer cancel()
		start := microtime.Now()

		// When it dials a name.
		_, err := dial(ctx, "tcp", "mail.example.com:25")

		// Then the dial ended with the caller's time.
		require.Error(t, err)
		assert.Equal(t, lookupLimit, time.Since(start))
	})
}

// The addresses tried count together when Go tries IPv4 and IPv6 side by side.
// Only a run with the race detector sees a count that is not safe for that.
func TestDialSideBySide(t *testing.T) {
	// Given a name with more refused addresses of each family than a dial
	// tries, and a dialer that starts the second family at once.
	var log bytes.Buffer
	guarded := guard{rule: floorRule, logger: slog.New(slog.NewTextHandler(&log, nil)), dialer: net.Dialer{FallbackDelay: time.Nanosecond}}
	var addresses []string
	for i := range maxAddresses + 8 {
		addresses = append(addresses, fmt.Sprintf("169.254.1.%d", i+1), fmt.Sprintf("2002::%x", i+1))
	}
	resolveNames(t, map[string][]string{"mail.example.com.": addresses})

	// When a connection to it is opened.
	_, err := guarded.dial(t.Context(), "tcp", "mail.example.com:25")

	// Then no more were tried than of one family.
	require.Error(t, err)
	assert.Equal(t, maxAddresses, strings.Count(log.String(), "outbound connection refused"))
}

// Only so many of a name's addresses get a connection.
func TestDialAddressLimit(t *testing.T) {
	for _, c := range []struct {
		name   string
		closed int // the addresses before the one that answers
		want   error
	}{
		// maxAddresses says why 32.
		{"a server at the 32nd address is reached", 31, nil},
		{"a server at the 33rd address is not", 32, syscall.ECONNREFUSED},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a server on IPv4 loopback, and a name with IPv6 loopback,
			// where nothing listens, so many times before it: Go tries the
			// family it sorts first to its end (RFC 6724), and each time
			// counts. Other IPv4 loopback addresses would do on Linux, but
			// macOS has only the first.
			ipv6, err := net.Listen("tcp6", "[::1]:0")
			require.NoError(t, err, "this test needs IPv6 loopback: without it Go tries 127.0.0.1 first")
			require.NoError(t, ipv6.Close())
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			require.NoError(t, err)
			defer listener.Close()
			_, port, err := net.SplitHostPort(listener.Addr().String())
			require.NoError(t, err)
			resolveNames(t, map[string][]string{"mail.example.com.": append(slices.Repeat([]string{"::1"}, c.closed), "127.0.0.1")})

			// When a connection to the name is opened.
			conn, err := NewFloorDial(slog.New(slog.DiscardHandler))(t.Context(), "tcp", net.JoinHostPort("mail.example.com", port))

			// Then the server is reached only within the limit.
			require.ErrorIs(t, err, c.want)
			if err == nil {
				conn.Close()
			}
		})
	}
}

// An address that is no IP address fits no rule.
func TestDialNotIP(t *testing.T) {
	// Given the floor rule, which allows the most.
	dial := NewFloorDial(slog.New(slog.DiscardHandler))

	// When a Unix socket is dialed.
	_, err := dial(t.Context(), "unix", filepath.Join(t.TempDir(), "socket"))

	// Then the guard refuses it.
	assert.ErrorIs(t, err, ErrRefused)
}
