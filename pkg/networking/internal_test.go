package networking

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stringAddr string

func (stringAddr) Network() string  { return "test" }
func (a stringAddr) String() string { return string(a) }

func TestAddressPortFromAddr(t *testing.T) {
	for _, test := range []struct {
		name     string
		addr     net.Addr
		expected netip.AddrPort
	}{
		{"nil", nil, netip.AddrPort{}},
		{"TCP v4", &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 6868}, netip.MustParseAddrPort("10.0.0.1:6868")},
		{"TCP v4 in 4 bytes", &net.TCPAddr{IP: net.IP{10, 0, 0, 1}, Port: 6868},
			netip.MustParseAddrPort("10.0.0.1:6868")},
		{"TCP v4 mapped to v6", &net.TCPAddr{IP: net.ParseIP("::ffff:10.0.0.1"), Port: 6868},
			netip.MustParseAddrPort("10.0.0.1:6868")},
		{"TCP v6 loopback", &net.TCPAddr{IP: net.IPv6loopback, Port: 6868}, netip.MustParseAddrPort("[::1]:6868")},
		{"TCP zero port", &net.TCPAddr{IP: net.IP{10, 0, 0, 1}}, netip.MustParseAddrPort("10.0.0.1:0")},
		{"TCP nil pointer", (*net.TCPAddr)(nil), netip.AddrPort{}},
		{"TCP without IP", &net.TCPAddr{Port: 6868}, netip.AddrPort{}},
		{"TCP with broken IP", &net.TCPAddr{IP: net.IP{1, 2, 3}, Port: 6868}, netip.AddrPort{}},
		{"TCP v6", &net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 6868},
			netip.MustParseAddrPort("[2001:db8::1]:6868")},
		{"TCP v6 with zone", &net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 1, Zone: "eth0"},
			netip.MustParseAddrPort("[fe80::1%eth0]:1")},
		{"string address", stringAddr("127.0.0.1:80"), netip.MustParseAddrPort("127.0.0.1:80")},
		{"no port", stringAddr("127.0.0.1"), netip.AddrPort{}},
		{"host name", stringAddr("localhost:80"), netip.AddrPort{}},
		{"pipe", stringAddr("pipe"), netip.AddrPort{}},
		{"empty", stringAddr(""), netip.AddrPort{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			actual := addressPortFromAddr(test.addr)
			assert.Equal(t, test.expected, actual)
			if test.addr != nil {
				// The result is always the same as of parsing the string representation of the address.
				parsed, err := netip.ParseAddrPort(test.addr.String())
				if err != nil {
					parsed = netip.AddrPort{}
				}
				assert.Equal(t, parsed, actual)
			}
		})
	}
}

func TestConfigIsValue(t *testing.T) {
	base := NewConfig().WithSlogAttribute(slog.String("base", "attr"))

	t.Run("With methods do not modify the receiver", func(t *testing.T) {
		original := base
		derived := base.
			WithProtocol(NewMockProtocol(t)).
			WithHandler(NewMockHandler(t)).
			WithSlogHandler(slog.DiscardHandler).
			WithWriteTimeout(time.Hour).
			WithHandshakeTimeout(time.Hour).
			WithKeepAliveInterval(time.Hour).
			WithKeepAliveDisabled().
			WithSendQueueSize(42).
			WithReceiveBufferLimit(42).
			WithMaxMessageSize(42).
			WithSlogAttributes(slog.String("derived", "attr"))
		assert.Equal(t, original, base)
		assert.NotEqual(t, base, derived)
		assert.NoError(t, derived.validate())
		assert.ErrorIs(t, base.validate(), ErrInvalidConfigurationNoProtocol)
	})

	t.Run("derived configs do not share attributes", func(t *testing.T) {
		// Derive the intermediate config with spare capacity of attributes to provoke sharing of the backing array.
		common := base.WithSlogAttributes(slog.String("common", "attr"))
		common.attributes = append(make([]any, 0, 16), common.attributes...)
		first := common.WithSlogAttribute(slog.String("session", "first"))
		second := common.WithSlogAttribute(slog.String("session", "second"))

		assert.Len(t, base.attributes, 1)
		assert.Len(t, common.attributes, 2)
		assert.Equal(t, []any{slog.String("base", "attr"), slog.String("common", "attr"),
			slog.String("session", "first")}, first.attributes)
		assert.Equal(t, []any{slog.String("base", "attr"), slog.String("common", "attr"),
			slog.String("session", "second")}, second.attributes)
	})
}

func TestNewSessionWithoutTimerPool(t *testing.T) {
	local, remote := net.Pipe()
	defer func() { _ = local.Close(); _ = remote.Close() }()
	conf := NewConfig().WithProtocol(NewMockProtocol(t)).WithHandler(NewMockHandler(t))
	s, err := newSession(t.Context(), conf, local, nil)
	require.ErrorIs(t, err, ErrEmptyTimerPool)
	assert.Nil(t, s)
}

func TestTimerPoolReturnsCleanTimers(t *testing.T) {
	tp := newTimerPool()

	// Fresh timer is stopped and never fires on its own.
	timer := tp.Get()
	select {
	case <-timer.C:
		require.Fail(t, "fresh timer fired")
	case <-time.After(10 * time.Millisecond):
	}

	// Timer fired but not drained before Put must not deliver the stale tick to the next user.
	timer.Reset(time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	tp.Put(timer)

	for range 10 { // sync.Pool gives no guarantees on which item is returned, so check several of them.
		reused := tp.Get()
		reused.Reset(time.Hour)
		select {
		case <-reused.C:
			require.Fail(t, "stale tick received from pooled timer")
		default:
		}
		defer tp.Put(reused)
	}
}

func TestErrorCategories(t *testing.T) {
	categories := []*Error{ErrInvalidConfiguration, ErrTimeout, ErrClosed, ErrProtocol}
	for _, test := range []struct {
		err      *Error
		category *Error
		msg      string
	}{
		{ErrInvalidConfigurationNoProtocol, ErrInvalidConfiguration, "invalid configuration: empty protocol"},
		{ErrInvalidConfigurationNoHandler, ErrInvalidConfiguration, "invalid configuration: empty handler"},
		{ErrInvalidConfigurationNoKeepAliveInterval, ErrInvalidConfiguration,
			"invalid configuration: invalid keep-alive interval value"},
		{ErrInvalidConfigurationNoWriteTimeout, ErrInvalidConfiguration,
			"invalid configuration: invalid write timeout value"},
		{ErrInvalidConfigurationSendQueueSize, ErrInvalidConfiguration,
			"invalid configuration: invalid send queue size value"},
		{ErrInvalidConfigurationHandshakeTimeout, ErrInvalidConfiguration,
			"invalid configuration: invalid handshake timeout value"},
		{ErrInvalidConfigurationReceiveBufferLimit, ErrInvalidConfiguration,
			"invalid configuration: invalid receive buffer limit value"},
		{ErrInvalidConfigurationMaxMessageSize, ErrInvalidConfiguration,
			"invalid configuration: invalid maximum message size value"},
		{ErrNilConnection, ErrInvalidConfiguration, "nil connection"},
		{ErrEmptyTimerPool, ErrInvalidConfiguration, "empty timer pool"},
		{ErrUnacceptableHandshake, ErrProtocol, "handshake is not accepted"},
		{ErrMessageTooLarge, ErrProtocol, "message is too large"},
		{ErrKeepAliveProtocolFailure, ErrProtocol, "protocol failed to provide a keep-alive message"},
		{ErrSessionShutdown, ErrClosed, "session shutdown"},
		{ErrConnectionClosedOnRead, ErrClosed, "connection closed on read"},
		{ErrConnectionWriteTimeout, ErrTimeout, "connection write timeout"},
		{ErrHandshakeTimeout, ErrTimeout, "handshake timeout"},
		{ErrKeepAliveNoResponse, ErrTimeout, "no response to keep-alive message"},
		{ErrKeepAliveTimeout, ErrTimeout, "keep-alive loop timeout"},
	} {
		t.Run(test.msg, func(t *testing.T) {
			assert.Equal(t, test.msg, test.err.Error())
			assert.Same(t, test.category, test.err.Category())
			for _, c := range categories {
				assert.Equal(t, c == test.category, errors.Is(test.err, c), "category %q", c)
			}
			// Both the error and its category are found in joined and wrapped errors.
			wrapped := fmt.Errorf("wrapped: %w", errors.Join(io.ErrClosedPipe, test.err))
			require.ErrorIs(t, wrapped, test.err)
			require.ErrorIs(t, wrapped, test.category)
			require.ErrorIs(t, wrapped, io.ErrClosedPipe)
			var nErr *Error
			require.ErrorAs(t, wrapped, &nErr)
			assert.Same(t, test.err, nErr)
		})
	}

	t.Run("categories", func(t *testing.T) {
		for i, c := range categories {
			assert.Same(t, c, c.Category())
			assert.NoError(t, c.Unwrap())
			for j, other := range categories {
				assert.Equal(t, i == j, errors.Is(c, other))
			}
		}
		// Errors of the underlying connection do not belong to any category.
		for _, c := range categories {
			assert.NotErrorIs(t, io.ErrClosedPipe, c)
		}
	})
}

func TestIsConnectionClosed(t *testing.T) {
	opError := func(err error) error {
		return &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", err)}
	}
	for _, test := range []struct {
		name     string
		err      error
		expected bool
	}{
		{"EOF", io.EOF, true},
		{"closed network connection", net.ErrClosed, true},
		{"closed network connection in OpError", &net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}, true},
		{"closed pipe", io.ErrClosedPipe, true},
		{"wrapped closed pipe", fmt.Errorf("failed to read header: %w", io.ErrClosedPipe), true},
		{"joined closed pipe", errors.Join(errors.New("other"), io.ErrClosedPipe), true},
		{"unexpected EOF", io.ErrUnexpectedEOF, false},
		{"deadline", os.ErrDeadlineExceeded, false},
		{"canceled", context.Canceled, false},
		// The following errors were recognized by their messages before.
		{"message with closed", errors.New("channel closed"), false},
		{"message with reset by peer", errors.New("connection reset by peer"), false},
		{"message with broken pipe", errors.New("broken pipe"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, isConnectionClosed(test.err))
		})
	}
	for _, errno := range connectionClosedErrnos() {
		t.Run(errno.Error(), func(t *testing.T) {
			assert.True(t, isConnectionClosed(errno))
			assert.True(t, isConnectionClosed(opError(errno)))
		})
	}
	t.Run("other errno", func(t *testing.T) {
		assert.False(t, isConnectionClosed(opError(syscall.EINVAL)))
	})
}

// countingConn counts the writes to the connection.
type countingConn struct {
	net.Conn
	writes int
}

func (c *countingConn) Write(b []byte) (int, error) {
	c.writes++
	return len(b), nil
}

func TestWriteIsNotReportedAsDoneOnClosingSession(t *testing.T) {
	t.Run("closing", func(t *testing.T) {
		conn := &countingConn{}
		s := &Session{ctx: t.Context(), conn: conn, writeTimeout: time.Second}
		require.NoError(t, s.writeConnIfNotClosed([]byte("data")))
		assert.Equal(t, 1, conn.writes)

		s.closing.Store(true)
		require.ErrorIs(t, s.writeConnIfNotClosed([]byte("data")), ErrSessionShutdown)
		assert.Equal(t, 1, conn.writes) // Nothing was written.
	})

	t.Run("context is done", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		conn := &countingConn{}
		s := &Session{ctx: ctx, conn: conn, writeTimeout: time.Second}
		cancel()
		require.ErrorIs(t, s.writeConnIfNotClosed([]byte("data")), ErrSessionShutdown)
		assert.Zero(t, conn.writes)
	})
}

func TestSendPacket(t *testing.T) {
	t.Run("taken packet cannot be withdrawn", func(t *testing.T) {
		p := newSendPacket([]byte("data"), nil)
		var buf bytes.Buffer
		taken, err := p.takeInto(&buf)
		require.NoError(t, err)
		assert.True(t, taken)
		assert.Equal(t, "data", buf.String())
		assert.False(t, p.withdraw())
	})

	t.Run("withdrawn packet cannot be taken", func(t *testing.T) {
		p := newSendPacket([]byte("data"), nil)
		assert.True(t, p.withdraw())
		assert.True(t, p.withdraw()) // Withdrawing twice is fine.
		var buf bytes.Buffer
		taken, err := p.takeInto(&buf)
		require.NoError(t, err)
		assert.False(t, taken)
		assert.Zero(t, buf.Len())
	})
}

func TestSuppressContextCancellationError(t *testing.T) {
	assert.NoError(t, suppressContextCancellationError(nil))
	assert.NoError(t, suppressContextCancellationError(context.Canceled))
	assert.NoError(t, suppressContextCancellationError(fmt.Errorf("wrapped: %w", context.Canceled)))
	assert.ErrorIs(t, suppressContextCancellationError(context.DeadlineExceeded), context.DeadlineExceeded)
	assert.ErrorIs(t, suppressContextCancellationError(net.ErrClosed), net.ErrClosed)
}
