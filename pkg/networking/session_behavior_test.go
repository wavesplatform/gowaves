package networking_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/wavesplatform/gowaves/pkg/networking"
)

const (
	eventTimeout = 2 * time.Second

	evReceive         = "receive"
	evHandshake       = "handshake"
	evHandshakeFailed = "handshake-failed"
	evClose           = "close"
	evFailure         = "failure"
)

func TestNewSessionConfigValidation(t *testing.T) {
	defer goleak.VerifyNone(t)

	p := &stubProtocol{}
	h := newRecordingHandler()
	for _, test := range []struct {
		name string
		conf networking.Config
		err  error
	}{
		{"no protocol", networking.NewConfig().WithHandler(h),
			networking.ErrInvalidConfigurationNoProtocol},
		{"no handler", networking.NewConfig().WithProtocol(p),
			networking.ErrInvalidConfigurationNoHandler},
		{"zero keep-alive interval", networking.NewConfig().WithProtocol(p).WithHandler(h).WithKeepAliveInterval(0),
			networking.ErrInvalidConfigurationNoKeepAliveInterval},
		{"negative keep-alive interval",
			networking.NewConfig().WithProtocol(p).WithHandler(h).WithKeepAliveInterval(-time.Second),
			networking.ErrInvalidConfigurationNoKeepAliveInterval},
		{"zero write timeout", networking.NewConfig().WithProtocol(p).WithHandler(h).WithWriteTimeout(0),
			networking.ErrInvalidConfigurationNoWriteTimeout},
		{"negative write timeout", networking.NewConfig().WithProtocol(p).WithHandler(h).WithWriteTimeout(-1),
			networking.ErrInvalidConfigurationNoWriteTimeout},
		{"negative handshake timeout",
			networking.NewConfig().WithProtocol(p).WithHandler(h).WithHandshakeTimeout(-time.Second),
			networking.ErrInvalidConfigurationHandshakeTimeout},
		{"negative receive buffer limit",
			networking.NewConfig().WithProtocol(p).WithHandler(h).WithReceiveBufferLimit(-1),
			networking.ErrInvalidConfigurationReceiveBufferLimit},
		{"negative maximum message size",
			networking.NewConfig().WithProtocol(p).WithHandler(h).WithMaxMessageSize(-1),
			networking.ErrInvalidConfigurationMaxMessageSize},
		{"negative send queue size", networking.NewConfig().WithProtocol(p).WithHandler(h).WithSendQueueSize(-1),
			networking.ErrInvalidConfigurationSendQueueSize},
	} {
		t.Run(test.name, func(t *testing.T) {
			local, remote := net.Pipe()
			defer func() { _ = local.Close(); _ = remote.Close() }()
			s, err := networking.NewNetwork().NewSession(t.Context(), local, test.conf)
			require.ErrorIs(t, err, test.err)
			require.ErrorIs(t, err, networking.ErrInvalidConfiguration)
			assert.Nil(t, s)
		})
	}

	t.Run("nil connection", func(t *testing.T) {
		conf := networking.NewConfig().WithProtocol(p).WithHandler(h)
		s, err := networking.NewNetwork().NewSession(t.Context(), nil, conf)
		require.ErrorIs(t, err, networking.ErrNilConnection)
		require.ErrorIs(t, err, networking.ErrInvalidConfiguration)
		assert.Nil(t, s)
	})

	t.Run("invalid keep-alive interval is ignored if keep-alive disabled", func(t *testing.T) {
		local, remote := net.Pipe()
		conf := networking.NewConfig().WithProtocol(p).WithHandler(h).WithKeepAliveInterval(0).WithKeepAliveDisabled()
		s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
		require.NoError(t, err)
		require.NoError(t, remote.Close())
		require.NoError(t, s.Close())
	})
}

// TestConfigChangesDoNotAffectSession checks that the session is not affected by the changes made to the config
// after the creation of the session.
func TestConfigChangesDoNotAffectSession(t *testing.T) {
	defer goleak.VerifyNone(t)

	h := newRecordingHandler()
	other := newRecordingHandler()
	local, peer := net.Pipe()
	conf := stubConfig(t, &stubProtocol{}, h)
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)
	defer closeBoth(t, s, peer)

	// Results of With methods are assigned back to emulate the reuse of the same variable for the next session.
	conf = conf.WithHandler(other).
		WithProtocol(&stubProtocol{acceptHandshake: func(networking.Handshake) bool { return false }}).
		WithWriteTimeout(time.Nanosecond)

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)
	writeAll(t, peer, encodeMessage("message"))
	ev := h.expect(t, evReceive)
	assert.Equal(t, encodeMessage("message"), ev.data)

	written := make(chan struct{})
	go func() {
		defer close(written)
		_, wErr := s.Write(encodeMessage("reply"))
		assert.NoError(t, wErr) // The original write timeout is in effect.
	}()
	assert.Equal(t, []byte("reply"), readFrame(t, peer))
	<-written
	other.expectNoMore(t)

	// The modified config is still usable for another session.
	local2, peer2 := net.Pipe()
	s2, err := networking.NewNetwork().NewSession(t.Context(), local2, conf)
	require.NoError(t, err)
	writeAll(t, peer2, []byte("hello"))
	other.expect(t, evHandshakeFailed)
	other.expect(t, evFailure)
	_ = peer2.Close()
	require.ErrorIs(t, s2.Close(), networking.ErrUnacceptableHandshake)
}

func TestSessionAddresses(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("not addressable connection", func(t *testing.T) {
		c1, c2 := testConnPipe()
		defer func() { _ = c2.Close() }()
		s, err := networking.NewNetwork().NewSession(t.Context(), c1,
			stubConfig(t, &stubProtocol{}, newRecordingHandler()))
		require.NoError(t, err)
		defer func() { _ = s.Close() }()

		assert.False(t, s.LocalAddrPort().IsValid())
		assert.False(t, s.RemoteAddrPort().IsValid())
		assert.Equal(t, "session", s.LocalAddr().Network())
		assert.Equal(t, "session:local", s.LocalAddr().String())
		assert.Equal(t, "session:remote", s.RemoteAddr().String())
		assert.Equal(t, "Session{local=session:local,remote=session:remote}", s.String())
	})

	t.Run("addressable connection with unparsable address", func(t *testing.T) {
		s, peer, _ := newPipeSession(t, &stubProtocol{}) // net.Pipe reports "pipe" as an address.
		defer closeBoth(t, s, peer)

		assert.False(t, s.LocalAddrPort().IsValid())
		assert.False(t, s.RemoteAddrPort().IsValid())
		assert.Equal(t, "session:local", s.LocalAddr().String())
		assert.Equal(t, "session:remote", s.RemoteAddr().String())
	})

	t.Run("TCP connection", func(t *testing.T) {
		var lc net.ListenConfig
		l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer func() { _ = l.Close() }()

		accepted := make(chan net.Conn, 1)
		go func() {
			c, aErr := l.Accept()
			if aErr != nil {
				close(accepted)
				return
			}
			accepted <- c
		}()
		var d net.Dialer
		conn, err := d.DialContext(t.Context(), "tcp", l.Addr().String())
		require.NoError(t, err)
		peer, ok := <-accepted
		require.True(t, ok)

		s, err := networking.NewNetwork().NewSession(t.Context(), conn,
			stubConfig(t, &stubProtocol{}, newRecordingHandler()))
		require.NoError(t, err)
		defer closeBoth(t, s, peer)

		assert.Equal(t, conn.LocalAddr().String(), s.LocalAddr().String())
		assert.Equal(t, conn.RemoteAddr().String(), s.RemoteAddr().String())
		assert.Equal(t, conn.LocalAddr().String(), s.LocalAddrPort().String())
		assert.Equal(t, peer.LocalAddr().String(), s.RemoteAddrPort().String())
		assert.Equal(t, "tcp", s.RemoteAddr().Network())
	})
}

// TestProtocolEndpoint checks that Protocol receives the session as Endpoint with the addresses of the session,
// and that the endpoints of the same session are equal, so they can be used as a key of per-session state.
func TestProtocolEndpoint(t *testing.T) {
	defer goleak.VerifyNone(t)

	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, aErr := l.Accept()
		if aErr != nil {
			close(accepted)
			return
		}
		accepted <- c
	}()
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp", l.Addr().String())
	require.NoError(t, err)
	peer, ok := <-accepted
	require.True(t, ok)

	endpoints := make(chan networking.Endpoint, 8)
	p := &stubProtocol{onEndpoint: func(e networking.Endpoint) { endpoints <- e }}
	h := newRecordingHandler()
	s, err := networking.NewNetwork().NewSession(t.Context(), conn, stubConfig(t, p, h))
	require.NoError(t, err)
	defer closeBoth(t, s, peer)

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)
	writeAll(t, peer, encodeMessage("message"))
	h.expect(t, evReceive)

	onHandshake, onMessage := <-endpoints, <-endpoints
	for _, e := range []networking.Endpoint{onHandshake, onMessage} {
		assert.Equal(t, conn.LocalAddr().String(), e.LocalAddr().String())
		assert.Equal(t, conn.LocalAddr().String(), e.LocalAddrPort().String())
		assert.Equal(t, conn.RemoteAddr().String(), e.RemoteAddr().String())
		assert.Equal(t, peer.LocalAddr().String(), e.RemoteAddrPort().String())
	}

	// The same session is always represented by the same endpoint.
	assert.True(t, onHandshake == onMessage)
	state := map[networking.Endpoint]int{onHandshake: 1}
	state[onMessage]++
	assert.Equal(t, map[networking.Endpoint]int{networking.Endpoint(s): 2}, state)
}

func TestUnacceptableHandshake(t *testing.T) {
	defer goleak.VerifyNone(t)

	p := &stubProtocol{acceptHandshake: func(networking.Handshake) bool { return false }}
	s, peer, h := newPipeSession(t, p)
	defer func() { _ = peer.Close() }()

	writeAll(t, peer, []byte("wrong"))

	ev := h.expect(t, evHandshakeFailed)
	assert.Equal(t, &textHandshake{v: "wrong"}, ev.handshake)
	ev = h.expect(t, evFailure)
	require.ErrorIs(t, ev.err, networking.ErrUnacceptableHandshake)

	// Session closes the connection by itself after the failed handshake.
	expectEOF(t, peer)

	require.ErrorIs(t, s.Close(), networking.ErrUnacceptableHandshake)
	h.expectNoMore(t)
}

func TestHandshakeTimeout(t *testing.T) {
	defer goleak.VerifyNone(t)

	const timeout = 50 * time.Millisecond

	for _, test := range []struct {
		name string
		sent string // Part of the handshake sent by the peer before it goes silent.
	}{
		{"silent peer", ""},
		{"incomplete handshake", "hel"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newRecordingHandler()
			local, peer := net.Pipe()
			start := time.Now() // The timeout is counted from the creation of the session.
			s, err := networking.NewNetwork().NewSession(t.Context(), local,
				stubConfig(t, &stubProtocol{}, h).WithHandshakeTimeout(timeout))
			require.NoError(t, err)
			defer func() { _ = peer.Close() }()

			if test.sent != "" {
				writeAll(t, peer, []byte(test.sent))
			}
			ev := h.expect(t, evFailure)
			assert.GreaterOrEqual(t, time.Since(start), timeout)
			require.ErrorIs(t, ev.err, networking.ErrHandshakeTimeout)
			require.ErrorIs(t, ev.err, networking.ErrTimeout)

			expectEOF(t, peer) // Session closes the connection by itself.
			_, err = s.Write(encodeMessage("late"))
			require.ErrorIs(t, err, networking.ErrSessionShutdown)
			require.ErrorIs(t, s.Close(), networking.ErrHandshakeTimeout)
			h.expectNoMore(t)
		})
	}

	t.Run("connection without deadlines", func(t *testing.T) {
		h := newRecordingHandler()
		local, peer := testConnPipe()
		s, err := networking.NewNetwork().NewSession(t.Context(), local,
			stubConfig(t, &stubProtocol{}, h).WithHandshakeTimeout(timeout))
		require.NoError(t, err)
		defer func() { _ = peer.Close() }()

		ev := h.expect(t, evFailure)
		require.ErrorIs(t, ev.err, networking.ErrHandshakeTimeout)
		require.ErrorIs(t, s.Close(), networking.ErrHandshakeTimeout)
		h.expectNoMore(t)
	})

	t.Run("handshake in time", func(t *testing.T) {
		h := newRecordingHandler()
		local, peer := net.Pipe()
		s, err := networking.NewNetwork().NewSession(t.Context(), local,
			stubConfig(t, &stubProtocol{}, h).WithHandshakeTimeout(timeout))
		require.NoError(t, err)
		defer closeBoth(t, s, peer)

		writeAll(t, peer, []byte("hello"))
		h.expect(t, evHandshake)

		// The timeout does not limit the session after the handshake.
		time.Sleep(3 * timeout)
		writeAll(t, peer, encodeMessage("alive"))
		ev := h.expect(t, evReceive)
		assert.Equal(t, encodeMessage("alive"), ev.data)
	})

	t.Run("unacceptable handshake in time", func(t *testing.T) {
		p := &stubProtocol{acceptHandshake: func(networking.Handshake) bool { return false }}
		h := newRecordingHandler()
		local, peer := net.Pipe()
		s, err := networking.NewNetwork().NewSession(t.Context(), local,
			stubConfig(t, p, h).WithHandshakeTimeout(timeout))
		require.NoError(t, err)
		defer func() { _ = peer.Close() }()

		writeAll(t, peer, []byte("wrong"))
		h.expect(t, evHandshakeFailed)
		ev := h.expect(t, evFailure)
		require.ErrorIs(t, ev.err, networking.ErrUnacceptableHandshake)

		time.Sleep(3 * timeout) // The timeout is not reported for already failed session.
		require.ErrorIs(t, s.Close(), networking.ErrUnacceptableHandshake)
		h.expectNoMore(t)
	})

	t.Run("disabled", func(t *testing.T) {
		h := newRecordingHandler()
		local, peer := net.Pipe()
		s, err := networking.NewNetwork().NewSession(t.Context(), local,
			stubConfig(t, &stubProtocol{}, h).WithHandshakeTimeout(0))
		require.NoError(t, err)
		defer closeBoth(t, s, peer)

		time.Sleep(3 * timeout)
		writeAll(t, peer, []byte("hello"))
		h.expect(t, evHandshake)
	})

	t.Run("closed before timeout", func(t *testing.T) {
		h := newRecordingHandler()
		local, peer := net.Pipe()
		s, err := networking.NewNetwork().NewSession(t.Context(), local,
			stubConfig(t, &stubProtocol{}, h).WithHandshakeTimeout(timeout))
		require.NoError(t, err)
		defer func() { _ = peer.Close() }()

		require.NoError(t, s.Close())
		h.expect(t, evClose)
		time.Sleep(3 * timeout) // The timer is stopped and reports nothing.
		require.NoError(t, s.Close())
		h.expectNoMore(t)
	})

	t.Run("closed by peer before timeout", func(t *testing.T) {
		h := newRecordingHandler()
		local, peer := net.Pipe()
		s, err := networking.NewNetwork().NewSession(t.Context(), local,
			stubConfig(t, &stubProtocol{}, h).WithHandshakeTimeout(timeout))
		require.NoError(t, err)

		require.NoError(t, peer.Close())
		h.expect(t, evClose)
		time.Sleep(3 * timeout)
		require.NoError(t, s.Close())
		h.expectNoMore(t)
	})
}

// TestWriteWhileSessionIsClosingConnection checks the window between the closing of the connection by the session
// and the cancellation of the session's context: Write must report the shutdown, not the error of the closed
// connection.
func TestWriteWhileSessionIsClosingConnection(t *testing.T) {
	defer goleak.VerifyNone(t)

	for _, test := range []struct {
		name string
		wrap func(c *slowCloseConn) io.ReadWriteCloser
	}{
		{"connection with deadlines", func(c *slowCloseConn) io.ReadWriteCloser { return c }},
		{"connection without deadlines", func(c *slowCloseConn) io.ReadWriteCloser {
			return struct{ io.ReadWriteCloser }{c} // Hide deadlines support.
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newRecordingHandler()
			pipe, peer := net.Pipe()
			defer func() { _ = peer.Close() }()
			local := &slowCloseConn{Conn: pipe, closed: make(chan struct{}), release: make(chan struct{})}
			s, err := networking.NewNetwork().NewSession(t.Context(), test.wrap(local),
				stubConfig(t, &stubProtocol{}, h).WithHandshakeTimeout(50*time.Millisecond))
			require.NoError(t, err)

			select {
			case <-local.closed: // The connection is closed, but the session is still inside drain.
			case <-time.After(eventTimeout):
				require.Fail(t, "Session did not close the connection after the handshake timeout")
			}
			_, err = s.Write(encodeMessage("late"))
			close(local.release)
			require.ErrorIs(t, err, networking.ErrSessionShutdown)

			ev := h.expect(t, evFailure)
			require.ErrorIs(t, ev.err, networking.ErrHandshakeTimeout)
			require.ErrorIs(t, s.Close(), networking.ErrHandshakeTimeout)
			h.expectNoMore(t)
		})
	}
}

// slowCloseConn closes the underlying connection and then blocks in Close until it is released.
type slowCloseConn struct {
	net.Conn
	once    sync.Once
	closed  chan struct{} // Closed when the underlying connection is closed.
	release chan struct{} // Close it to let Close return.
}

func (c *slowCloseConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.Conn.Close()
		close(c.closed)
		<-c.release
	})
	return err
}

func TestRemoteClose(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("before handshake", func(t *testing.T) {
		s, peer, h := newPipeSession(t, &stubProtocol{})
		require.NoError(t, peer.Close())
		h.expect(t, evClose)
		require.NoError(t, s.Close())
		h.expectNoMore(t)
	})

	t.Run("in the middle of handshake", func(t *testing.T) {
		s, peer, h := newPipeSession(t, &stubProtocol{})
		writeAll(t, peer, []byte("hel"))
		require.NoError(t, peer.Close())
		// io.ErrUnexpectedEOF is not recognized as closed connection.
		ev := h.expect(t, evFailure)
		require.ErrorIs(t, ev.err, io.ErrUnexpectedEOF)
		require.ErrorIs(t, s.Close(), io.ErrUnexpectedEOF)
		h.expectNoMore(t)
	})

	t.Run("after handshake", func(t *testing.T) {
		s, peer, h := newPipeSession(t, &stubProtocol{})
		writeAll(t, peer, []byte("hello"))
		h.expect(t, evHandshake)
		require.NoError(t, peer.Close())
		h.expect(t, evClose)
		require.NoError(t, s.Close())
		h.expectNoMore(t)
	})

	t.Run("after message", func(t *testing.T) {
		s, peer, h := newPipeSession(t, &stubProtocol{})
		writeAll(t, peer, []byte("hello"))
		writeAll(t, peer, encodeMessage("message"))
		require.NoError(t, peer.Close())
		h.expect(t, evHandshake)
		ev := h.expect(t, evReceive)
		assert.Equal(t, encodeMessage("message"), ev.data)
		h.expect(t, evClose)
		require.NoError(t, s.Close())
		h.expectNoMore(t)
	})
}

func TestLocalCloseReportsOnClose(t *testing.T) {
	defer goleak.VerifyNone(t)

	s, peer, h := newPipeSession(t, &stubProtocol{})
	defer func() { _ = peer.Close() }()
	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)

	require.NoError(t, s.Close())
	h.expect(t, evClose)
	expectEOF(t, peer)
	h.expectNoMore(t)
}

func TestReadFailure(t *testing.T) {
	defer goleak.VerifyNone(t)

	for _, readErr := range []error{
		errors.New("boom"),
		// Errors are not classified by their messages.
		errors.New("handshake field is not closed"),
		errors.New("reset by peer"),
		errors.New("broken pipe"),
	} {
		t.Run(readErr.Error(), func(t *testing.T) {
			h := newRecordingHandler()
			conn := &failingConn{readErr: readErr, closed: make(chan struct{})}
			s, err := networking.NewNetwork().NewSession(t.Context(), conn, stubConfig(t, &stubProtocol{}, h))
			require.NoError(t, err)

			ev := h.expect(t, evFailure)
			require.ErrorIs(t, ev.err, readErr)
			select {
			case <-conn.closed: // Session closes the connection on failure without explicit Close call.
			case <-time.After(eventTimeout):
				require.Fail(t, "connection was not closed after read failure")
			}
			require.ErrorIs(t, s.Close(), readErr)
			h.expectNoMore(t)
		})
	}
}

// TestReadClosedConnection checks that errors of closed connection are reported as OnClose both before and after
// the handshake.
func TestReadClosedConnection(t *testing.T) {
	defer goleak.VerifyNone(t)

	readErrors := []error{
		io.EOF,
		io.ErrClosedPipe,
		&net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed},
	}
	for _, errno := range networking.ConnectionClosedErrnos() { // Reset by peer, broken pipe, etc.
		readErrors = append(readErrors, &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", errno)})
	}
	for _, readErr := range readErrors {
		for _, prefix := range []string{"", "hello"} {
			t.Run(fmt.Sprintf("%v after %q", readErr, prefix), func(t *testing.T) {
				h := newRecordingHandler()
				conn := &failingConn{data: []byte(prefix), readErr: readErr, closed: make(chan struct{})}
				s, err := networking.NewNetwork().NewSession(t.Context(), conn, stubConfig(t, &stubProtocol{}, h))
				require.NoError(t, err)

				if prefix != "" {
					h.expect(t, evHandshake)
				}
				h.expect(t, evClose)
				require.NoError(t, s.Close())
				h.expectNoMore(t)
			})
		}
	}
}

func TestMessagesFraming(t *testing.T) {
	defer goleak.VerifyNone(t)

	s, peer, h := newPipeSession(t, &stubProtocol{})
	defer closeBoth(t, s, peer)

	// Handshake and two messages are coalesced into single write.
	var coalesced bytes.Buffer
	coalesced.WriteString("hello")
	coalesced.Write(encodeMessage("first"))
	coalesced.Write(encodeMessage("second"))
	writeAll(t, peer, coalesced.Bytes())

	// The third message is delivered byte by byte.
	for _, b := range encodeMessage("third") {
		writeAll(t, peer, []byte{b})
	}
	// Message with empty payload.
	writeAll(t, peer, encodeMessage(""))

	ev := h.expect(t, evHandshake)
	assert.Equal(t, &textHandshake{v: "hello"}, ev.handshake)
	for _, expected := range []string{"first", "second", "third", ""} {
		ev = h.expect(t, evReceive)
		assert.Equal(t, encodeMessage(expected), ev.data)
	}
}

func TestLargeMessageBetweenSmallOnes(t *testing.T) {
	defer goleak.VerifyNone(t)

	const largeSize = 1 << 20
	h := newRecordingHandler()
	local, peer := net.Pipe()
	conf := stubConfig(t, &stubProtocol{}, h).WithSlogHandler(slog.DiscardHandler) // Do not log megabytes.
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)
	defer closeBoth(t, s, peer)

	large := string(bytes.Repeat([]byte{0xAB}, largeSize))
	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)
	// The first message defines the initial size of the receiving buffer, the next one has to grow it.
	for _, msg := range []string{"small", large, "tiny", large} {
		writeAll(t, peer, encodeMessage(msg))
		ev := h.expect(t, evReceive)
		require.Len(t, ev.data, 4+len(msg))
		assert.True(t, bytes.Equal(encodeMessage(msg), ev.data))
	}
}

func TestMaxMessageSize(t *testing.T) {
	defer goleak.VerifyNone(t)

	const (
		headerSize = 4
		limit      = 64
	)
	// header returns only the header of the message that declares the payload of the given size.
	header := func(payloadSize uint32) []byte {
		return binary.BigEndian.AppendUint32(nil, payloadSize)
	}

	t.Run("message of the maximum size is accepted", func(t *testing.T) {
		h := newRecordingHandler()
		s, peer := newPipeSessionWithConfig(t, stubConfig(t, &stubProtocol{}, h).WithMaxMessageSize(limit))
		defer closeBoth(t, s, peer)

		writeAll(t, peer, []byte("hello"))
		h.expect(t, evHandshake)
		msg := encodeMessage(string(bytes.Repeat([]byte{'x'}, limit-headerSize)))
		require.Len(t, msg, limit)
		writeAll(t, peer, msg)
		ev := h.expect(t, evReceive)
		assert.Equal(t, msg, ev.data)
	})

	for _, test := range []struct {
		name        string
		conf        func(networking.Config) networking.Config
		payloadSize uint32
	}{
		{"one byte over the limit",
			func(c networking.Config) networking.Config { return c.WithMaxMessageSize(limit) }, limit - headerSize + 1},
		{"maximum declared size",
			func(c networking.Config) networking.Config { return c.WithMaxMessageSize(limit) }, math.MaxUint32},
		{"default limit",
			func(c networking.Config) networking.Config { return c }, 100<<20 - headerSize + 1},
		{"default limit and maximum declared size",
			func(c networking.Config) networking.Config { return c }, math.MaxUint32},
	} {
		t.Run(test.name, func(t *testing.T) {
			var consulted atomic.Int32
			p := &stubProtocol{acceptMessage: func(networking.Header) bool { consulted.Add(1); return true }}
			h := newRecordingHandler()
			s, peer := newPipeSessionWithConfig(t, test.conf(stubConfig(t, p, h)))
			defer func() { _ = peer.Close() }()

			writeAll(t, peer, []byte("hello"))
			h.expect(t, evHandshake)
			// Only the header is sent: the session must fail without waiting for the payload.
			writeAll(t, peer, header(test.payloadSize))

			ev := h.expect(t, evFailure)
			require.ErrorIs(t, ev.err, networking.ErrMessageTooLarge)
			require.ErrorIs(t, ev.err, networking.ErrProtocol)
			expectEOF(t, peer) // Session closes the connection by itself.
			require.ErrorIs(t, s.Close(), networking.ErrMessageTooLarge)
			assert.Zero(t, consulted.Load(), "protocol must not be asked about too large message")
			h.expectNoMore(t)
		})
	}

	t.Run("message over the default limit is accepted if the limit is disabled", func(t *testing.T) {
		const payloadSize = 100 << 20 // Header makes it bigger than the default limit.
		h := newRecordingHandler()
		conf := stubConfig(t, &stubProtocol{}, h).WithMaxMessageSize(0).WithSlogHandler(slog.DiscardHandler)
		s, peer := newPipeSessionWithConfig(t, conf)
		defer closeBoth(t, s, peer)

		writeAll(t, peer, []byte("hello"))
		h.expect(t, evHandshake)
		writeAll(t, peer, header(payloadSize))
		// Remove the write deadline set by writeAll: writing of the payload may take longer than eventTimeout,
		// the time of the transfer is limited only by the timeout below.
		require.NoError(t, peer.SetWriteDeadline(time.Time{}))
		go func() {
			chunk := make([]byte, 1<<20)
			for range payloadSize / len(chunk) {
				if _, err := peer.Write(chunk); err != nil {
					return
				}
			}
		}()
		select {
		case ev := <-h.events:
			require.Equal(t, evReceive, ev.kind, "unexpected event %+v", ev)
			assert.Len(t, ev.data, headerSize+payloadSize)
		case <-time.After(30 * time.Second):
			require.Fail(t, "big message was not received")
		}
	})
}

func TestReceiveBufferLimit(t *testing.T) {
	defer goleak.VerifyNone(t)

	const (
		limit  = 1024
		small  = 16
		medium = 512
		big    = 8 * limit
	)
	// receive sends the message with the payload of the given size and returns the capacity of the receiving
	// buffer of the session observed by the handler.
	receive := func(t *testing.T, peer net.Conn, h *bufferCapHandler, size int) int {
		t.Helper()
		msg := encodeMessage(string(bytes.Repeat([]byte{'x'}, size)))
		writeAll(t, peer, msg)
		ev := h.expect(t, evReceive)
		require.True(t, bytes.Equal(msg, ev.data))
		bufCap := <-h.caps // The capacity is recorded before the event, so it is already here.
		require.GreaterOrEqual(t, bufCap, len(msg))
		return bufCap
	}
	start := func(t *testing.T, conf networking.Config, h *bufferCapHandler) (*networking.Session, net.Conn) {
		t.Helper()
		local, peer := net.Pipe()
		s, err := networking.NewNetwork().NewSession(t.Context(), local, conf.WithSlogHandler(slog.DiscardHandler))
		require.NoError(t, err)
		writeAll(t, peer, []byte("hello"))
		h.expect(t, evHandshake)
		return s, peer
	}

	t.Run("buffer is released after big message", func(t *testing.T) {
		h := newBufferCapHandler()
		s, peer := start(t, stubConfig(t, &stubProtocol{}, h).WithReceiveBufferLimit(limit), h)
		defer closeBoth(t, s, peer)

		const headerSize = 4
		initial := receive(t, peer, h, small)
		grown := receive(t, peer, h, big) // Big message is received in full.
		require.Greater(t, grown, initial)
		// The big buffer is not kept, a new one is allocated for the next message.
		assert.Equal(t, initial, receive(t, peer, h, small))
		// And once again.
		receive(t, peer, h, big)
		assert.Less(t, receive(t, peer, h, medium), grown)

		// The buffer of the message of exactly the limit size is kept.
		kept := receive(t, peer, h, limit-headerSize)
		assert.Equal(t, kept, receive(t, peer, h, small))
		// One byte more and it is not.
		receive(t, peer, h, limit-headerSize+1)
		assert.Equal(t, initial, receive(t, peer, h, small))
	})

	t.Run("buffer is reused within the limit", func(t *testing.T) {
		h := newBufferCapHandler()
		s, peer := start(t, stubConfig(t, &stubProtocol{}, h).WithReceiveBufferLimit(limit), h)
		defer closeBoth(t, s, peer)

		receive(t, peer, h, small)
		grown := receive(t, peer, h, medium) // The buffer grows to fit the message.
		for range 3 {
			assert.Equal(t, grown, receive(t, peer, h, small)) // And stays the same for smaller ones.
		}
	})

	t.Run("growing messages within the limit do not release the buffer", func(t *testing.T) {
		h := newBufferCapHandler()
		s, peer := start(t, stubConfig(t, &stubProtocol{}, h).WithReceiveBufferLimit(limit), h)
		defer closeBoth(t, s, peer)

		// The buffer grows by doubling, so its capacity exceeds the limit while all messages fit the limit.
		// The buffer must be kept anyway, otherwise it would be reallocated for every message.
		previous := 0
		for size := limit/2 + 1; size < limit; size += 50 {
			current := receive(t, peer, h, size)
			assert.GreaterOrEqual(t, current, previous, "buffer was released after message of size %d", size)
			previous = current
		}
		assert.Greater(t, previous, limit)
		assert.Equal(t, previous, receive(t, peer, h, small))
	})

	t.Run("buffer never shrinks without the limit", func(t *testing.T) {
		h := newBufferCapHandler()
		s, peer := start(t, stubConfig(t, &stubProtocol{}, h).WithReceiveBufferLimit(0), h)
		defer closeBoth(t, s, peer)

		receive(t, peer, h, small)
		grown := receive(t, peer, h, big)
		for range 3 {
			assert.Equal(t, grown, receive(t, peer, h, small))
		}
	})

	t.Run("default limit keeps megabyte messages", func(t *testing.T) {
		h := newBufferCapHandler()
		s, peer := start(t, stubConfig(t, &stubProtocol{}, h), h)
		defer closeBoth(t, s, peer)

		receive(t, peer, h, small)
		grown := receive(t, peer, h, 1<<20+512) // About the size of the message with a full block.
		assert.Equal(t, grown, receive(t, peer, h, small))
		assert.Greater(t, receive(t, peer, h, 3<<20), 2<<20)
		assert.Less(t, receive(t, peer, h, small), 1<<20)
	})
}

// bufferCapHandler is the recordingHandler that also records the capacity of the receiving buffer of the session
// at the moment of every OnReceive call. It is used only to observe the effect of the receive buffer limit, which
// is not visible from outside of the session otherwise.
type bufferCapHandler struct {
	*recordingHandler
	caps chan int
}

func newBufferCapHandler() *bufferCapHandler {
	return &bufferCapHandler{recordingHandler: newRecordingHandler(), caps: make(chan int, 16)}
}

func (h *bufferCapHandler) OnReceive(e networking.EndpointWriter, r io.Reader) {
	bufCap := -1 // Fails the test if the reader is not the receiving buffer of the session anymore.
	if buf, ok := r.(*bytes.Buffer); ok {
		bufCap = buf.Cap()
	}
	h.caps <- bufCap
	h.recordingHandler.OnReceive(e, r)
}

func TestWriteBeforeHandshake(t *testing.T) {
	defer goleak.VerifyNone(t)

	s, peer, _ := newPipeSession(t, &stubProtocol{})
	defer closeBoth(t, s, peer)

	// Session does not gate writes on the incoming handshake, it's up to the caller what to send first.
	written := make(chan struct{})
	go func() {
		defer close(written)
		n, err := s.Write([]byte("hello"))
		assert.NoError(t, err)
		assert.Equal(t, 5, n)
	}()
	buf := make([]byte, 5)
	readFull(t, peer, buf)
	assert.Equal(t, "hello", string(buf))
	<-written // Wait for Write to return before closing the session.
}

func TestEmptyWrite(t *testing.T) {
	defer goleak.VerifyNone(t)

	s, peer, _ := newPipeSession(t, &stubProtocol{})
	defer closeBoth(t, s, peer)

	n, err := s.Write(nil)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
	n, err = s.Write([]byte{})
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestWriteAfterClose(t *testing.T) {
	defer goleak.VerifyNone(t)

	s, peer, h := newPipeSession(t, &stubProtocol{})
	defer func() { _ = peer.Close() }()
	require.NoError(t, s.Close())
	h.expect(t, evClose)

	n, err := s.Write(encodeMessage("late"))
	require.ErrorIs(t, err, networking.ErrSessionShutdown)
	assert.Equal(t, 0, n)
}

func TestConcurrentWrites(t *testing.T) {
	defer goleak.VerifyNone(t)

	const (
		writers  = 16
		messages = 50
	)
	h := newRecordingHandler()
	local, peer := net.Pipe()
	conf := stubConfig(t, &stubProtocol{}, h).WithWriteTimeout(10 * time.Second).
		WithSlogHandler(slog.DiscardHandler)
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)
	defer closeBoth(t, s, peer)

	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for m := range messages {
				// Every writer sends messages of different lengths filled with its own ID.
				msg := encodeMessage(string(bytes.Repeat([]byte{byte(w)}, 1+m*7)))
				n, wErr := s.Write(msg)
				if !assert.NoError(t, wErr) || !assert.Equal(t, len(msg), n) {
					return
				}
			}
		})
	}

	counts := make([]int, writers)
	for range writers * messages {
		payload := readFrame(t, peer)
		require.NotEmpty(t, payload)
		id := payload[0]
		require.Less(t, int(id), writers)
		// Messages of different writers must not interleave.
		require.Equal(t, bytes.Repeat([]byte{id}, len(payload)), payload)
		// Messages of the single writer must keep their order.
		require.Len(t, payload, 1+counts[id]*7)
		counts[id]++
	}
	wg.Wait()
	for w, c := range counts {
		assert.Equal(t, messages, c, "writer %d", w)
	}
}

func TestSendQueueSize(t *testing.T) {
	defer goleak.VerifyNone(t)

	const (
		writers  = 8
		messages = 20
	)
	for _, size := range []int{0, 1, 4, 64} {
		t.Run(fmt.Sprintf("size %d", size), func(t *testing.T) {
			h := newRecordingHandler()
			local, peer := net.Pipe()
			conf := stubConfig(t, &stubProtocol{}, h).WithSendQueueSize(size).
				WithWriteTimeout(10 * time.Second).WithSlogHandler(slog.DiscardHandler)
			s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
			require.NoError(t, err)
			defer closeBoth(t, s, peer)

			var wg sync.WaitGroup
			for w := range writers {
				wg.Go(func() {
					for m := range messages {
						_, wErr := s.Write(encodeMessage(fmt.Sprintf("%d:%d", w, m)))
						if !assert.NoError(t, wErr) {
							return
						}
					}
				})
			}
			next := make([]int, writers) // Next expected message of every writer.
			for range writers * messages {
				var w, m int
				_, sErr := fmt.Sscanf(string(readFrame(t, peer)), "%d:%d", &w, &m)
				require.NoError(t, sErr)
				require.Less(t, w, writers)
				require.Equal(t, next[w], m, "writer %d", w)
				next[w]++
			}
			wg.Wait()
		})
	}
}

// TestConcurrentWritersDoNotWaitForEachOther checks that the write timeout of every writer is counted from its
// own call: the writers blocked by the stuck connection time out together, not one after another.
func TestConcurrentWritersDoNotWaitForEachOther(t *testing.T) {
	defer goleak.VerifyNone(t)

	const (
		writers = 10
		timeout = 100 * time.Millisecond
	)
	for _, size := range []int{0, 1, writers} {
		t.Run(fmt.Sprintf("queue size %d", size), func(t *testing.T) {
			h := newRecordingHandler()
			pipe, peer := net.Pipe()
			local := struct{ io.ReadWriteCloser }{pipe} // Hide deadlines support to keep the session alive on timeout.
			conf := stubConfig(t, &stubProtocol{}, h).WithSendQueueSize(size).WithWriteTimeout(timeout).
				WithSlogHandler(slog.DiscardHandler)
			s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
			require.NoError(t, err)
			defer func() { _ = peer.Close(); _ = s.Close() }()

			// Peer does not read: one message is stuck in the connection, the others wait for their turn.
			start := time.Now()
			var wg sync.WaitGroup
			for w := range writers {
				wg.Go(func() {
					_, wErr := s.Write(encodeMessage(fmt.Sprintf("writer-%d", w)))
					assert.ErrorIs(t, wErr, networking.ErrConnectionWriteTimeout)
				})
			}
			wg.Wait()
			elapsed := time.Since(start)
			assert.GreaterOrEqual(t, elapsed, timeout)
			// Writers waiting for each other would take the timeout multiplied by their number.
			assert.Less(t, elapsed, writers*timeout/2)

			// Only the message that was being written is delivered, all waiting ones are withdrawn.
			assert.Contains(t, string(readFrame(t, peer)), "writer-")
			written := make(chan struct{})
			go func() {
				defer close(written)
				_, wErr := s.Write(encodeMessage("next"))
				assert.NoError(t, wErr)
			}()
			assert.Equal(t, []byte("next"), readFrame(t, peer))
			<-written
		})
	}
}

// TestTimedOutWriteIsWithdrawn checks that the message which Write timed out while waiting in the send queue is
// never sent, and that the data of the caller is not used after Write returns.
func TestTimedOutWriteIsWithdrawn(t *testing.T) {
	defer goleak.VerifyNone(t)

	h := newRecordingHandler()
	pipe, peer := net.Pipe()
	local := struct{ io.ReadWriteCloser }{pipe} // Hide deadlines support to keep the session alive on timeout.
	conf := stubConfig(t, &stubProtocol{}, h).WithSendQueueSize(8).WithWriteTimeout(50 * time.Millisecond)
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)
	defer func() { _ = peer.Close(); _ = s.Close() }()

	// Peer does not read: the first message is stuck in the connection, the others are waiting in the queue.
	// All messages are sent from the same buffer that is overwritten right after every Write.
	buf := make([]byte, 0, 16)
	for _, msg := range []string{"first", "second", "third"} {
		buf = append(buf[:0], encodeMessage(msg)...)
		n, wErr := s.Write(buf)
		require.ErrorIs(t, wErr, networking.ErrConnectionWriteTimeout)
		require.ErrorIs(t, wErr, networking.ErrTimeout)
		assert.Equal(t, 0, n)
		for i := range buf {
			buf[i] = 0xFF // The caller is free to reuse the buffer after Write returns.
		}
	}

	// Peer starts reading. The first message was already being written, the connection gives no way to stop it,
	// so it is delivered, and delivered intact. The messages withdrawn from the queue are not.
	assert.Equal(t, []byte("first"), readFrame(t, peer))
	written := make(chan struct{})
	go func() {
		defer close(written)
		_, wErr := s.Write(encodeMessage("fourth"))
		assert.NoError(t, wErr)
	}()
	assert.Equal(t, []byte("fourth"), readFrame(t, peer))
	<-written
}

// TestWriteWaitsForResultOfWriting checks that Write does not report the timeout for the message that is being
// written to the connection with deadlines support, but waits for the actual result of the writing.
func TestWriteWaitsForResultOfWriting(t *testing.T) {
	defer goleak.VerifyNone(t)

	const timeout = 50 * time.Millisecond

	t.Run("delivered after timeout of Write", func(t *testing.T) {
		h := newRecordingHandler()
		conn := newSlowWriteConn(nil)
		s, err := networking.NewNetwork().NewSession(t.Context(), conn,
			stubConfig(t, &stubProtocol{}, h).WithWriteTimeout(timeout))
		require.NoError(t, err)

		msg := encodeMessage("slow")
		start := time.Now()
		go func() {
			<-conn.writing
			time.Sleep(3 * timeout) // The writing completes long after the timeout of Write.
			close(conn.release)
		}()
		n, err := s.Write(msg)
		require.NoError(t, err) // The message is delivered, so it is not a timeout.
		assert.Equal(t, len(msg), n)
		assert.GreaterOrEqual(t, time.Since(start), 3*timeout)
		assert.Equal(t, msg, conn.written())

		require.NoError(t, s.Close())
		h.expect(t, evClose)
		h.expectNoMore(t)
	})

	t.Run("failed after timeout of Write", func(t *testing.T) {
		errBoom := errors.New("boom")
		h := newRecordingHandler()
		conn := newSlowWriteConn(errBoom)
		s, err := networking.NewNetwork().NewSession(t.Context(), conn,
			stubConfig(t, &stubProtocol{}, h).WithWriteTimeout(timeout))
		require.NoError(t, err)

		go func() {
			<-conn.writing
			time.Sleep(3 * timeout)
			close(conn.release)
		}()
		_, err = s.Write(encodeMessage("slow"))
		require.ErrorIs(t, err, errBoom) // The actual error of the writing, not the timeout.
		assert.NotErrorIs(t, err, networking.ErrConnectionWriteTimeout)

		ev := h.expect(t, evFailure)
		require.ErrorIs(t, ev.err, errBoom)
		require.ErrorIs(t, s.Close(), errBoom)
		h.expectNoMore(t)
	})
}

// TestSuccessfulWritesAreDelivered checks that every Write that reported success has actually delivered its
// message, even if the session is closed concurrently.
func TestSuccessfulWritesAreDelivered(t *testing.T) {
	defer goleak.VerifyNone(t)

	const writers = 8
	for range 20 {
		h := newRecordingHandler()
		local, peer := net.Pipe()
		conf := stubConfig(t, &stubProtocol{}, h).WithSendQueueSize(4).WithSlogHandler(slog.DiscardHandler)
		s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
		require.NoError(t, err)

		// Peer counts the messages received in full.
		received := make(chan int, 1)
		go func() { received <- countFrames(peer) }()

		var succeeded atomic.Int64
		var wg sync.WaitGroup
		for range writers {
			wg.Go(func() {
				for {
					if _, wErr := s.Write(encodeMessage("message")); wErr != nil {
						return
					}
					succeeded.Add(1)
				}
			})
		}
		time.Sleep(2 * time.Millisecond) // Let the writers work for a while.
		_ = s.Close()
		wg.Wait()
		_ = peer.Close()

		assert.LessOrEqual(t, succeeded.Load(), int64(<-received), "successful writes were not delivered")
	}
}

// countFrames reads length-prepended messages until the connection is closed and returns the number of
// messages received in full.
func countFrames(conn io.Reader) int {
	count := 0
	hdr := make([]byte, 4)
	for {
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return count
		}
		payload := make([]byte, binary.BigEndian.Uint32(hdr))
		if _, err := io.ReadFull(conn, payload); err != nil {
			return count
		}
		count++
	}
}

// slowWriteConn is the connection with deadlines support which Write blocks until released and then returns
// the given error. Its reads block until the connection is closed.
type slowWriteConn struct {
	writeErr error
	writing  chan struct{} // Closed when the first Write is called.
	release  chan struct{} // Close it to let the writes complete.
	closed   chan struct{}

	mu   sync.Mutex
	once sync.Once
	data []byte
}

func newSlowWriteConn(writeErr error) *slowWriteConn {
	return &slowWriteConn{writeErr: writeErr, writing: make(chan struct{}), release: make(chan struct{}),
		closed: make(chan struct{})}
}

func (c *slowWriteConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, net.ErrClosed
}

func (c *slowWriteConn) Write(b []byte) (int, error) {
	c.once.Do(func() { close(c.writing) })
	select {
	case <-c.release:
	case <-c.closed:
		return 0, net.ErrClosed
	}
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = append(c.data, b...)
	return len(b), nil
}

func (c *slowWriteConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

// SetWriteDeadline makes the session treat the connection as the one that limits the writing in time.
func (c *slowWriteConn) SetWriteDeadline(time.Time) error { return nil }

func (c *slowWriteConn) written() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.data)
}

func TestKeepAlive(t *testing.T) {
	defer goleak.VerifyNone(t)

	const interval = 20 * time.Millisecond
	ping := encodeMessage("ping")
	p := &stubProtocol{ping: func() ([]byte, error) { return ping, nil }}
	h := newRecordingHandler()
	local, peer := net.Pipe()
	conf := keepAliveConfig(t, p, h, interval)
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)

	// No pings are expected before the handshake.
	require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*interval)))
	_, err = peer.Read(make([]byte, 1))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	require.NoError(t, peer.SetReadDeadline(time.Time{}))

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)

	start := time.Now()
	for range 5 {
		assert.Equal(t, []byte("ping"), readFrame(t, peer))
		// The other side has to respond to every ping, otherwise the session is closed.
		writeAll(t, peer, encodeMessage("pong"))
		ev := h.expect(t, evReceive)
		assert.Equal(t, encodeMessage("pong"), ev.data)
	}
	assert.GreaterOrEqual(t, time.Since(start), 4*interval)

	// Keep reading pings to let the session close gracefully.
	drained := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, peer)
		close(drained)
	}()
	require.NoError(t, s.Close())
	<-drained
	require.NoError(t, peer.Close())
	h.expect(t, evClose)
	h.expectNoMore(t)
}

// TestKeepAliveNoResponse checks that the session is closed if the other side reads keep-alive messages, but
// sends nothing in response during the keep-alive interval.
func TestKeepAliveNoResponse(t *testing.T) {
	defer goleak.VerifyNone(t)

	const interval = 30 * time.Millisecond
	p := &stubProtocol{ping: func() ([]byte, error) { return encodeMessage("ping"), nil }}
	h := newRecordingHandler()
	local, peer := net.Pipe()
	s, err := networking.NewNetwork().NewSession(t.Context(), local, keepAliveConfig(t, p, h, interval))
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)
	start := time.Now()

	// The first ping is received, but not answered.
	assert.Equal(t, []byte("ping"), readFrame(t, peer))

	ev := h.expect(t, evFailure)
	require.ErrorIs(t, ev.err, networking.ErrKeepAliveNoResponse)
	require.ErrorIs(t, ev.err, networking.ErrTimeout)
	// One interval before the ping and one more to wait for the response.
	assert.GreaterOrEqual(t, time.Since(start), 2*interval)

	expectEOF(t, peer) // No second ping, the session closes the connection by itself.
	require.ErrorIs(t, s.Close(), networking.ErrKeepAliveNoResponse)
	h.expectNoMore(t)
}

// TestKeepAliveAnyDataIsResponse checks that any data received from the other side keeps the session alive,
// including the messages rejected by the protocol.
func TestKeepAliveAnyDataIsResponse(t *testing.T) {
	defer goleak.VerifyNone(t)

	const (
		interval = 30 * time.Millisecond
		pings    = 5
	)
	for _, test := range []struct {
		name     string
		response string
		accepted bool
	}{
		{"unrelated message", "score", true},
		{"rejected message", "bad", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := &stubProtocol{
				ping:          func() ([]byte, error) { return encodeMessage("ping"), nil },
				acceptMessage: func(hdr networking.Header) bool { return hdr.PayloadLength() != 3 },
			}
			h := newRecordingHandler()
			local, peer := net.Pipe()
			s, err := networking.NewNetwork().NewSession(t.Context(), local, keepAliveConfig(t, p, h, interval))
			require.NoError(t, err)

			writeAll(t, peer, []byte("hello"))
			h.expect(t, evHandshake)
			for range pings {
				assert.Equal(t, []byte("ping"), readFrame(t, peer))
				writeAll(t, peer, encodeMessage(test.response))
				if test.accepted {
					h.expect(t, evReceive)
				}
			}

			drained := make(chan struct{})
			go func() {
				_, _ = io.Copy(io.Discard, peer)
				close(drained)
			}()
			require.NoError(t, s.Close())
			<-drained
			require.NoError(t, peer.Close())
			h.expect(t, evClose)
			h.expectNoMore(t)
		})
	}
}

// TestKeepAliveSlowHandler checks that the other side is not blamed for silence while the session itself does not
// read from the connection, because it is busy with a slow handler.
func TestKeepAliveSlowHandler(t *testing.T) {
	defer goleak.VerifyNone(t)

	const interval = 30 * time.Millisecond
	p := &stubProtocol{ping: func() ([]byte, error) { return encodeMessage("ping"), nil }}
	h := &blockingHandler{recordingHandler: newRecordingHandler(), entered: make(chan struct{}),
		release: make(chan struct{})}
	local, peer := net.Pipe()
	s, err := networking.NewNetwork().NewSession(t.Context(), local, keepAliveConfig(t, p, h, interval))
	require.NoError(t, err)

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)
	writeAll(t, peer, encodeMessage("slow"))
	<-h.entered // The handler is processing the message now.

	// Several pings come while the handler is busy. The other side cannot answer them: the session does not read.
	for range 4 {
		assert.Equal(t, []byte("ping"), readFrame(t, peer))
	}
	close(h.release)
	h.expect(t, evReceive)

	// The session is alive and continues the usual exchange.
	for range 3 {
		assert.Equal(t, []byte("ping"), readFrame(t, peer))
		writeAll(t, peer, encodeMessage("pong"))
		h.expect(t, evReceive)
	}

	drained := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, peer)
		close(drained)
	}()
	require.NoError(t, s.Close())
	<-drained
	require.NoError(t, peer.Close())
	h.expect(t, evClose)
	h.expectNoMore(t)
}

// blockingHandler is the recordingHandler that blocks in the first OnReceive call until released.
type blockingHandler struct {
	*recordingHandler
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (h *blockingHandler) OnReceive(e networking.EndpointWriter, r io.Reader) {
	h.once.Do(func() {
		close(h.entered)
		<-h.release
	})
	h.recordingHandler.OnReceive(e, r)
}

// TestFailureIsReportedByReceivingLoop checks that the failure detected by another loop is reported to the handler
// in the goroutine of the receiving loop: not concurrently with the handler that is in progress, but after it.
func TestFailureIsReportedByReceivingLoop(t *testing.T) {
	defer goleak.VerifyNone(t)

	const interval = 20 * time.Millisecond
	errPing := errors.New("no ping")
	p := &stubProtocol{ping: func() ([]byte, error) { return nil, errPing }}
	h := &blockingHandler{recordingHandler: newRecordingHandler(), entered: make(chan struct{}),
		release: make(chan struct{})}
	local, peer := net.Pipe()
	s, err := networking.NewNetwork().NewSession(t.Context(), local, keepAliveConfig(t, p, h, interval))
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)
	writeAll(t, peer, encodeMessage("slow"))
	<-h.entered // The handler is processing the message now.

	// The keep-alive loop fails and closes the connection while the handler is busy.
	expectEOF(t, peer)
	time.Sleep(3 * interval)
	h.expectNoMore(t) // Nothing is reported concurrently with the handler in progress.

	close(h.release)
	h.expect(t, evReceive) // The message is handled first.
	ev := h.expect(t, evFailure)
	require.ErrorIs(t, ev.err, networking.ErrKeepAliveProtocolFailure)
	require.ErrorIs(t, s.Close(), networking.ErrKeepAliveProtocolFailure)
	h.expectNoMore(t)
}

// TestWriteFailure checks how the errors of writing to the connection are reported.
func TestWriteFailure(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("failure", func(t *testing.T) {
		errBoom := errors.New("boom")
		h := newRecordingHandler()
		conn := newWriteFailingConn(errBoom)
		s, err := networking.NewNetwork().NewSession(t.Context(), conn, stubConfig(t, &stubProtocol{}, h))
		require.NoError(t, err)

		_, err = s.Write(encodeMessage("message"))
		require.ErrorIs(t, err, errBoom)
		ev := h.expect(t, evFailure) // The session is terminated and the failure is reported.
		require.ErrorIs(t, ev.err, errBoom)
		require.ErrorIs(t, s.Close(), errBoom)
		h.expectNoMore(t)
	})

	t.Run("closed connection is not a failure", func(t *testing.T) {
		// The closing of the connection by the other side can be noticed by the write before the read.
		h := newRecordingHandler()
		conn := newWriteFailingConn(&net.OpError{Op: "write", Net: "tcp", Err: net.ErrClosed})
		s, err := networking.NewNetwork().NewSession(t.Context(), conn, stubConfig(t, &stubProtocol{}, h))
		require.NoError(t, err)

		_, err = s.Write(encodeMessage("message"))
		require.ErrorIs(t, err, net.ErrClosed)
		h.expect(t, evClose)
		// The error of the write is returned by Close as the consequence of closing, as before.
		require.ErrorIs(t, s.Close(), net.ErrClosed)
		h.expectNoMore(t)
	})
}

// writeFailingConn fails every write with the given error. Its reads block until the connection is closed.
type writeFailingConn struct {
	writeErr error
	once     sync.Once
	closed   chan struct{}
}

func newWriteFailingConn(writeErr error) *writeFailingConn {
	return &writeFailingConn{writeErr: writeErr, closed: make(chan struct{})}
}

func (c *writeFailingConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, net.ErrClosed
}

func (c *writeFailingConn) Write([]byte) (int, error) { return 0, c.writeErr }

func (c *writeFailingConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func TestKeepAliveProtocolFailure(t *testing.T) {
	defer goleak.VerifyNone(t)

	errPing := errors.New("no ping")
	p := &stubProtocol{ping: func() ([]byte, error) { return nil, errPing }}
	h := newRecordingHandler()
	local, peer := net.Pipe()
	conf := keepAliveConfig(t, p, h, 10*time.Millisecond)
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)

	// The failure of the keep-alive loop is reported to the handler.
	ev := h.expect(t, evFailure)
	require.ErrorIs(t, ev.err, networking.ErrKeepAliveProtocolFailure)
	require.ErrorIs(t, ev.err, errPing)
	// Session closes the connection by itself.
	expectEOF(t, peer)

	err = s.Close()
	require.ErrorIs(t, err, networking.ErrKeepAliveProtocolFailure)
	require.ErrorIs(t, err, errPing)
	h.expectNoMore(t)
}

func TestKeepAliveSendTimeout(t *testing.T) {
	defer goleak.VerifyNone(t)

	p := &stubProtocol{ping: func() ([]byte, error) { return encodeMessage("ping"), nil }}
	h := newRecordingHandler()
	local, peer := net.Pipe()
	conf := keepAliveConfig(t, p, h, 10*time.Millisecond).WithWriteTimeout(50 * time.Millisecond)
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)

	// Peer does not read, so the ping is stuck in the connection. The failure is detected either by the keep-alive
	// loop, which gives up waiting, or by the sending loop, which write deadline expires. Whichever is first,
	// it is the write timeout and it is reported once.
	ev := h.expect(t, evFailure)
	require.ErrorIs(t, ev.err, networking.ErrConnectionWriteTimeout)

	// Session is closed while the peer is still silent, and Close returns the same failure.
	err = s.Close()
	require.ErrorIs(t, err, networking.ErrConnectionWriteTimeout)
	assert.Equal(t, errors.Is(ev.err, networking.ErrKeepAliveTimeout), errors.Is(err, networking.ErrKeepAliveTimeout))
	require.NoError(t, peer.Close())
	h.expectNoMore(t)
}

func TestParentContextCancelClosesConnection(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := newRecordingHandler()
	local, peer := net.Pipe()
	s, err := networking.NewNetwork().NewSession(ctx, local, stubConfig(t, &stubProtocol{}, h))
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)

	cancel()
	expectEOF(t, peer) // Connection is closed without explicit Close call.
	h.expect(t, evClose)

	_, err = s.Write(encodeMessage("late"))
	require.ErrorIs(t, err, networking.ErrSessionShutdown)
	require.NoError(t, s.Close())
}

// TestRejectedMessageIsDiscarded checks that the message rejected by Protocol.IsAcceptableMessage is skipped
// and the following messages are delivered intact.
func TestRejectedMessageIsDiscarded(t *testing.T) {
	defer goleak.VerifyNone(t)

	p := &stubProtocol{acceptMessage: func(hdr networking.Header) bool { return hdr.PayloadLength() != 3 }}
	s, peer, h := newPipeSession(t, p)
	defer func() { _ = peer.Close(); _ = s.Close() }() // Release the session even if it went out of sync.

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)
	go func() {
		// Write in background because out of sync session may stop reading.
		for _, msg := range []string{"good1", "bad", "good2", "bad", "bad", "good3"} {
			if _, err := peer.Write(encodeMessage(msg)); err != nil {
				return
			}
		}
	}()
	for _, expected := range []string{"good1", "good2", "good3"} {
		ev := h.expect(t, evReceive)
		assert.Equal(t, encodeMessage(expected), ev.data)
	}
}

// TestTruncatedMessageIsNotDelivered checks that the message is not passed to the handler if the connection
// was closed by the other side in the middle of the payload.
func TestTruncatedMessageIsNotDelivered(t *testing.T) {
	defer goleak.VerifyNone(t)

	s, peer, h := newPipeSession(t, &stubProtocol{})

	writeAll(t, peer, []byte("hello"))
	h.expect(t, evHandshake)
	truncated := encodeMessage("0123456789")[:4+3] // Header declares 10 bytes of payload, only 3 are sent.
	writeAll(t, peer, truncated)
	require.NoError(t, peer.Close())

	ev := h.expect(t, evFailure)
	require.ErrorIs(t, ev.err, io.ErrUnexpectedEOF)
	require.ErrorIs(t, s.Close(), io.ErrUnexpectedEOF)
	h.expectNoMore(t)
}

// TestWriteDeadline checks that the session over the connection with deadlines support closes itself
// if the other side stopped reading.
func TestWriteDeadline(t *testing.T) {
	defer goleak.VerifyNone(t)

	h := newRecordingHandler()
	local, peer := net.Pipe()
	conf := stubConfig(t, &stubProtocol{}, h).WithWriteTimeout(50 * time.Millisecond)
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()

	// Peer does not read, the write is stuck in the connection until the deadline.
	n, err := s.Write(encodeMessage("stuck"))
	require.ErrorIs(t, err, networking.ErrConnectionWriteTimeout)
	assert.Equal(t, 0, n)

	// The message could be written partially, so the session is closed without explicit Close call.
	// Peer starts reading only after that, otherwise the read could let the stuck write complete in the gap
	// between the timeout of Write and the deadline of the connection.
	ev := h.expect(t, evFailure) // The failure of writing is reported to the handler.
	require.ErrorIs(t, ev.err, networking.ErrConnectionWriteTimeout)
	require.ErrorIs(t, ev.err, os.ErrDeadlineExceeded)
	expectEOF(t, peer)
	_, err = s.Write(encodeMessage("late"))
	require.ErrorIs(t, err, networking.ErrSessionShutdown)

	err = s.Close()
	require.ErrorIs(t, err, networking.ErrConnectionWriteTimeout)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	h.expectNoMore(t)
}

// TestWriteDeadlineIsRefreshed checks that the deadline is set for every write, not once per session.
func TestWriteDeadlineIsRefreshed(t *testing.T) {
	defer goleak.VerifyNone(t)

	const timeout = 100 * time.Millisecond
	h := newRecordingHandler()
	local, peer := net.Pipe()
	s, err := networking.NewNetwork().NewSession(t.Context(), local,
		stubConfig(t, &stubProtocol{}, h).WithWriteTimeout(timeout))
	require.NoError(t, err)
	defer closeBoth(t, s, peer)

	// Writes are spread over the period longer than the timeout.
	for range 5 {
		written := make(chan struct{})
		go func() {
			defer close(written)
			_, wErr := s.Write(encodeMessage("tick"))
			assert.NoError(t, wErr)
		}()
		assert.Equal(t, []byte("tick"), readFrame(t, peer))
		<-written
		time.Sleep(timeout / 2)
	}
}

// TestCloseWithStuckWrite checks that Close does not hang if the other side stopped reading and
// the connection does not support deadlines.
func TestCloseWithStuckWrite(t *testing.T) {
	defer goleak.VerifyNone(t)

	h := newRecordingHandler()
	pipe, peer := net.Pipe()
	local := struct{ io.ReadWriteCloser }{pipe} // Hide deadlines support.
	conf := stubConfig(t, &stubProtocol{}, h).WithWriteTimeout(50 * time.Millisecond)
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)

	// Peer does not read, the write is stuck in the connection.
	_, err = s.Write(encodeMessage("stuck"))
	require.ErrorIs(t, err, networking.ErrConnectionWriteTimeout)

	closed := make(chan struct{})
	go func() {
		_ = s.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(eventTimeout):
		assert.Fail(t, "Close hangs while write is blocked by the silent peer")
	}
	_ = peer.Close() // Release the stuck write in any case.
	<-closed
	// Timed out Write must not be reported as successful afterwards.
	_, err = s.Write(encodeMessage("late"))
	require.ErrorIs(t, err, networking.ErrSessionShutdown)
}

func stubConfig(t testing.TB, p networking.Protocol, h networking.Handler) networking.Config {
	return networking.NewConfig().
		WithProtocol(p).
		WithHandler(h).
		WithSlogHandler(slogt.New(t).Handler()).
		WithWriteTimeout(normalTestsTimeout).
		WithKeepAliveDisabled()
}

func keepAliveConfig(
	t testing.TB, p networking.Protocol, h networking.Handler, interval time.Duration,
) networking.Config {
	return networking.NewConfig().
		WithProtocol(p).
		WithHandler(h).
		WithSlogHandler(slogt.New(t).Handler()).
		WithWriteTimeout(normalTestsTimeout).
		WithKeepAliveInterval(interval)
}

// newPipeSession creates a session on one side of net.Pipe and returns the other side as raw connection.
func newPipeSession(t *testing.T, p networking.Protocol) (*networking.Session, net.Conn, *recordingHandler) {
	t.Helper()
	h := newRecordingHandler()
	s, peer := newPipeSessionWithConfig(t, stubConfig(t, p, h))
	return s, peer, h
}

// newPipeSessionWithConfig creates a session with the given config on one side of net.Pipe and returns the other
// side as raw connection.
func newPipeSessionWithConfig(t *testing.T, conf networking.Config) (*networking.Session, net.Conn) {
	t.Helper()
	local, peer := net.Pipe()
	s, err := networking.NewNetwork().NewSession(t.Context(), local, conf)
	require.NoError(t, err)
	return s, peer
}

// closeBoth closes the raw peer side first to release possible blocked writes of the session.
func closeBoth(t *testing.T, s *networking.Session, peer io.Closer) {
	t.Helper()
	assert.NoError(t, peer.Close())
	if err := s.Close(); err != nil {
		// Write interrupted by the close of the other side is the only acceptable error here.
		assert.ErrorIs(t, err, io.ErrClosedPipe)
	}
}

func writeAll(t *testing.T, conn net.Conn, data []byte) {
	t.Helper()
	require.NoError(t, conn.SetWriteDeadline(time.Now().Add(eventTimeout)))
	n, err := conn.Write(data)
	require.NoError(t, err)
	require.Equal(t, len(data), n)
}

func readFull(t *testing.T, conn net.Conn, buf []byte) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(eventTimeout)))
	_, err := io.ReadFull(conn, buf)
	require.NoError(t, err)
}

// readFrame reads one length-prepended message and returns its payload.
func readFrame(t *testing.T, conn net.Conn) []byte {
	t.Helper()
	hdr := make([]byte, 4)
	readFull(t, conn, hdr)
	payload := make([]byte, binary.BigEndian.Uint32(hdr))
	readFull(t, conn, payload)
	return payload
}

func expectEOF(t *testing.T, conn net.Conn) {
	t.Helper()
	// Setting deadline on net.Pipe fails if the other side is already closed, in this case Read does not block.
	_ = conn.SetReadDeadline(time.Now().Add(eventTimeout))
	_, err := conn.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

// stubProtocol is the text protocol with 5 bytes handshake and length-prepended messages.
// By default, it accepts everything.
type stubProtocol struct {
	onEndpoint      func(networking.Endpoint) // Called with the endpoint passed to every validation method.
	acceptHandshake func(networking.Handshake) bool
	acceptMessage   func(networking.Header) bool
	ping            func() ([]byte, error)
}

func (p *stubProtocol) EmptyHandshake() networking.Handshake { return &textHandshake{} }

func (p *stubProtocol) EmptyHeader() networking.Header { return &textHeader{} }

func (p *stubProtocol) Ping() ([]byte, error) {
	if p.ping == nil {
		return nil, errors.New("unexpected ping request")
	}
	return p.ping()
}

func (p *stubProtocol) IsAcceptableHandshake(e networking.Endpoint, h networking.Handshake) bool {
	if p.onEndpoint != nil {
		p.onEndpoint(e)
	}
	return p.acceptHandshake == nil || p.acceptHandshake(h)
}

func (p *stubProtocol) IsAcceptableMessage(e networking.Endpoint, h networking.Header) bool {
	if p.onEndpoint != nil {
		p.onEndpoint(e)
	}
	return p.acceptMessage == nil || p.acceptMessage(h)
}

type handlerEvent struct {
	kind      string
	data      []byte
	handshake networking.Handshake
	err       error
}

// recordingHandler records all handler invocations in order.
type recordingHandler struct {
	events chan handlerEvent
}

func newRecordingHandler() *recordingHandler {
	return &recordingHandler{events: make(chan handlerEvent, 4096)}
}

func (h *recordingHandler) OnReceive(_ networking.EndpointWriter, r io.Reader) {
	data, err := io.ReadAll(r) // The reader is valid only during the call, so make a copy.
	h.events <- handlerEvent{kind: evReceive, data: data, err: err}
}

func (h *recordingHandler) OnHandshake(_ networking.EndpointWriter, hs networking.Handshake) {
	h.events <- handlerEvent{kind: evHandshake, handshake: hs}
}

func (h *recordingHandler) OnHandshakeFailed(_ networking.EndpointWriter, hs networking.Handshake) {
	h.events <- handlerEvent{kind: evHandshakeFailed, handshake: hs}
}

func (h *recordingHandler) OnClose(networking.EndpointWriter) {
	h.events <- handlerEvent{kind: evClose}
}

func (h *recordingHandler) OnFailure(_ networking.EndpointWriter, err error) {
	h.events <- handlerEvent{kind: evFailure, err: err}
}

// expect waits for the next event and checks that it is of one of the given kinds.
func (h *recordingHandler) expect(t *testing.T, kinds ...string) handlerEvent {
	t.Helper()
	select {
	case ev := <-h.events:
		require.Contains(t, kinds, ev.kind, "unexpected event %+v", ev)
		return ev
	case <-time.After(eventTimeout):
		require.Failf(t, "timeout", "no %q event received", kinds)
		return handlerEvent{}
	}
}

// expectNoMore checks that no unhandled events left. Call it after Session.Close only.
func (h *recordingHandler) expectNoMore(t *testing.T) {
	t.Helper()
	select {
	case ev := <-h.events:
		assert.Failf(t, "unexpected event", "%+v", ev)
	default:
	}
}

// failingConn returns the data, if any, and then fails every read with the given error.
type failingConn struct {
	data    []byte
	readErr error
	once    sync.Once
	closed  chan struct{}
}

func (c *failingConn) Read(b []byte) (int, error) {
	if len(c.data) > 0 {
		n := copy(b, c.data)
		c.data = c.data[n:]
		return n, nil
	}
	return 0, c.readErr
}

func (c *failingConn) Write(b []byte) (int, error) { return len(b), nil }

func (c *failingConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}
