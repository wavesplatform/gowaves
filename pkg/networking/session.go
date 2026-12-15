package networking

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wavesplatform/gowaves/pkg/execution"
	"github.com/wavesplatform/gowaves/pkg/logging"
)

// writeDeadliner is implemented by connections that support write deadlines, e.g. [net.Conn].
type writeDeadliner interface {
	SetWriteDeadline(t time.Time) error
}

// States of the incoming handshake. The state leaves handshakePending only once, so the handshake accepted for
// processing, the expired timeout and the closing of the session exclude each other.
const (
	handshakePending  int32 = iota // Handshake is not received yet.
	handshakeReceived              // Handshake was read from the connection in time.
	handshakeTimedOut              // Handshake timeout expired before the handshake was received.
	handshakeAborted               // Session was closed before the handshake was received.
)

// Session is passed to Protocol as Endpoint and to Handler as EndpointWriter.
var (
	_ Endpoint       = (*Session)(nil)
	_ EndpointWriter = (*Session)(nil)
)

// Session is used to wrap a reliable ordered connection.
type Session struct {
	g      *execution.TaskGroup
	ctx    context.Context
	cancel context.CancelFunc

	// Parameters of the session taken from the Config on creation.
	protocol          Protocol
	handler           Handler
	writeTimeout      time.Duration // Timeout of writing a message to the connection.
	keepAliveInterval time.Duration // Interval between keep-alive messages, used only if keep-alive is enabled.
	handshakeTimeout  time.Duration // Time given to the other side to send its handshake, zero if disabled.
	maxMessageSize    int           // Maximum size of an incoming message, header and payload, zero if not limited.
	// Maximum size of the message which receiving buffer is kept for the next messages, zero if not limited.
	receiveBufferLimit int

	logger *slog.Logger
	tp     *timerPool

	conn    io.ReadWriteCloser // conn is the underlying connection.
	connErr error              // Stores the error encountered while closing the underlying connection, if any.
	bufRead *bufio.Reader      // buffered reader wrapped around the connection.

	localAddrPort  netip.AddrPort // Connection local address.
	remoteAddrPort netip.AddrPort // Connection remote address.

	// receiveBuffer is used to store the incoming message. It is accessed only by receiveLoop and by OnReceive
	// handler invoked from it, so no locking is required.
	receiveBuffer bytes.Buffer

	// sendCh is the queue of packets to be written to the connection by sendLoop. Senders are not serialized by
	// a lock: every sender waits for the place in the queue with its own timeout.
	sendCh chan *sendPacket

	handshakeState atomic.Int32 // State of the incoming handshake, see handshakePending and others.
	handshakeTimer *time.Timer  // Closes the session if the handshake is not received in time, nil if disabled.

	deadliner writeDeadliner // The connection as writeDeadliner, nil if it does not support write deadlines.

	created time.Time // The moment of creation of the session, the origin of its monotonic clock.
	// The moment since which receiveLoop is waiting for data from the connection, zero if it is not waiting.
	readWaitingSince atomic.Int64

	receiving   atomic.Bool // Indicates that receiveLoop already running.
	established atomic.Bool // Indicates that incoming Handshake was successfully accepted.
	draining    atomic.Bool // Indicates that the session is draining, i.e. close is initiated.
	closing     atomic.Bool // Indicates that the session is closing.
	// drainOnce makes drain run once and makes every other caller of drain wait until it is complete:
	// the connection is closed, connErr is set and the context is canceled.
	drainOnce sync.Once

	// The outcome of the session. The session is terminated by the first event that makes it close: a failure, the
	// closing of the connection by the other side, Close or the cancellation of the context. Only the failure that
	// terminated the session is its cause, errors that happen later are consequences of the closing.
	causeLock  sync.Mutex // Guards the terminated and cause fields.
	terminated bool       // Indicates that the session is terminated, so the cause cannot change anymore.
	cause      error      // The failure that terminated the session, nil if it was closed without a failure.

	errLock sync.Mutex // Guards the err field.
	err     error      // Stores the error encountered during session operation, if any.
}

// NewSession is used to construct a new session.
func newSession(ctx context.Context, config Config, conn io.ReadWriteCloser, tp *timerPool) (*Session, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrNilConnection
	}
	if tp == nil {
		return nil, ErrEmptyTimerPool
	}

	sCtx, cancel := context.WithCancel(ctx)
	s := &Session{
		g:                  execution.NewTaskGroup(suppressContextCancellationError),
		ctx:                sCtx,
		cancel:             cancel,
		protocol:           config.protocol,
		handler:            config.handler,
		writeTimeout:       config.connectionWriteTimeout,
		keepAliveInterval:  config.keepAliveInterval,
		handshakeTimeout:   config.handshakeTimeout,
		receiveBufferLimit: config.receiveBufferLimit,
		maxMessageSize:     config.maxMessageSize,
		tp:                 tp,
		conn:               conn,
		localAddrPort:      localAddressFromConnOrZero(conn),
		remoteAddrPort:     remoteAddressFromConnOrZero(conn),
		sendCh:             make(chan *sendPacket, config.sendQueueSize),
		created:            time.Now(),
	}
	if wd, ok := conn.(writeDeadliner); ok {
		s.deadliner = wd
	}

	slogHandler := config.slogHandler
	if slogHandler == nil {
		slogHandler = slog.DiscardHandler
	}

	sa := [...]any{
		slog.String(logging.NamespaceKey, Namespace),
		slog.String("remote", s.RemoteAddr().String()),
	}
	attrs := append(sa[:], config.attributes...)
	s.logger = slog.New(slogHandler).With(attrs...)
	s.bufRead = bufio.NewReader(activityReader{s: s, r: conn})

	if config.handshakeTimeout > 0 {
		s.handshakeTimer = time.AfterFunc(config.handshakeTimeout, s.onHandshakeTimeout)
	}

	s.g.Run(s.receiveLoop)
	s.g.Run(s.sendLoop)
	if config.keepAlive {
		s.g.Run(s.keepaliveLoop)
	}

	return s, nil
}

func (s *Session) String() string {
	return fmt.Sprintf("Session{local=%s,remote=%s}", s.LocalAddr(), s.RemoteAddr())
}

// LocalAddr returns the local network address.
func (s *Session) LocalAddr() net.Addr {
	if s.localAddrPort.IsValid() {
		return net.TCPAddrFromAddrPort(s.localAddrPort)
	}
	return &sessionAddress{addr: "local"}
}

func (s *Session) LocalAddrPort() netip.AddrPort {
	return s.localAddrPort
}

// RemoteAddr returns the remote network address.
func (s *Session) RemoteAddr() net.Addr {
	if s.remoteAddrPort.IsValid() {
		return net.TCPAddrFromAddrPort(s.remoteAddrPort)
	}
	return &sessionAddress{addr: "remote"}
}

func (s *Session) RemoteAddrPort() netip.AddrPort {
	return s.remoteAddrPort
}

// drain is used to close underlying connection and stop the session loops. It is done once, by the first caller.
// The other callers wait until it is complete, so after drain returns the connection is closed, connErr is set
// and the context is canceled, no matter which goroutine did it.
func (s *Session) drain() {
	s.drainOnce.Do(func() {
		s.draining.Store(true)
		// Session is closing, the handshake timeout is not relevant anymore.
		s.handshakeState.CompareAndSwap(handshakePending, handshakeAborted)
		if s.handshakeTimer != nil {
			s.handshakeTimer.Stop()
		}
		s.logger.Debug("Closing underlying connection")
		// The connection is closed without waiting for the write in progress, otherwise the write blocked by
		// the peer that stopped reading would block the closing forever. Closing interrupts such write.
		clErr := s.conn.Close() // Close the underlying connection.
		s.connErr = clErr       // Store the connection close error to the session error.
		if clErr != nil {
			s.logger.Warn("Failed to close underlying connection", logging.Error(clErr))
		} else {
			s.logger.Debug("Underlying connection successfully closed")
		}
		s.logger.Debug("Stopping session loops")
		s.cancel() // Cancel the underlying context to interrupt the loops.
	})
}

// fail terminates the session because of the given failure. The failure becomes the cause of the session's end,
// unless the session is already terminated: in this case the failure is a consequence of the closing and is not
// reported. The cause is reported to the handler by receiveLoop, see Handler.OnFailure.
func (s *Session) fail(err error) {
	s.causeLock.Lock()
	if !s.terminated {
		s.terminated = true
		s.cause = err
	}
	s.causeLock.Unlock()
	s.drain()
}

// terminate terminates the session without a failure: the connection was closed by the other side, the session
// is closed by Close or its context is canceled. It does nothing if the session is already terminated.
func (s *Session) terminate() {
	s.causeLock.Lock()
	s.terminated = true
	s.causeLock.Unlock()
	s.drain()
}

// failure returns the failure that terminated the session, nil if there is no such failure.
func (s *Session) failure() error {
	s.causeLock.Lock()
	defer s.causeLock.Unlock()
	return s.cause
}

// onHandshakeTimeout is called by the handshake timer. It closes the connection to interrupt the blocked read of
// the handshake, so it works with connections that do not support deadlines.
func (s *Session) onHandshakeTimeout() {
	if s.handshakeState.CompareAndSwap(handshakePending, handshakeTimedOut) {
		s.logger.Debug("Handshake timeout expired", slog.Duration("timeout", s.handshakeTimeout))
		s.fail(ErrHandshakeTimeout)
	}
}

// Close is used to close the session. It is safe to call Close multiple times from different goroutines,
// subsequent calls do nothing.
//
// Close returns the failure that terminated the session, the same that was passed to [Handler.OnFailure], if any.
// Otherwise, it returns the first error of the internal loops, if any: such error is a consequence of the closing,
// e.g. the error of the interrupted write. In both cases the error of closing the underlying connection is joined.
func (s *Session) Close() error {
	s.errLock.Lock()
	defer s.errLock.Unlock()
	if s.closing.CompareAndSwap(false, true) {
		s.logger.Debug("Closing session")
		// Close the underlying connection and stop the session loops. If another goroutine, e.g. the handshake
		// timer, is draining the session already, the call waits for it, so the error of closing the connection
		// is available below.
		s.terminate()
		s.logger.Debug("Waiting for loops to finish")
		err := s.g.Wait() // Wait for loops to finish.
		if cause := s.failure(); cause != nil {
			err = cause // The failure that terminated the session is more informative than its consequences.
		}
		s.err = errors.Join(err, s.connErr) // Combine it with connection close error.
		if s.err != nil {
			s.logger.Warn("Session closed with errors", logging.Error(s.err))
		} else {
			s.logger.Debug("Session closed successfully")
		}
	}
	return s.err
}

// Write is used to write a message to the session. It is safe to call Write and/or Close concurrently.
//
// Write returns after the message is written to the connection or it is known that it will not be:
//   - nil error means that the whole message was passed to the connection.
//   - [ErrConnectionWriteTimeout] means that the message was not sent in time. If the message was still waiting
//     for its turn, it is withdrawn and will never be sent. If the writing was already in progress and failed,
//     the session is closed, because the message could be written partially.
//   - [ErrSessionShutdown] means that the session was closed before the message was written.
//   - Any other error is the error of the connection, the session is closed in this case.
//
// Concurrent calls do not wait for each other: every message takes its place in the send queue, and the messages
// are written to the connection one by one in the order of the queue.
//
// The timeout is counted from the call, including the time spent waiting behind other writers. If the writing
// to the connection has started just before the timeout, Write waits for its result, so the call can take up to
// twice the write timeout. The exception is a connection that does not support write deadlines: the writing to
// such connection cannot be limited in time, so Write returns [ErrConnectionWriteTimeout] on timeout, while
// the message can still be delivered later.
//
// The session does not retain msg: after Write returns, with any result, msg is never accessed, so the caller
// is free to reuse it. The caller must not modify msg while Write is in progress.
func (s *Session) Write(msg []byte) (int, error) {
	// TODO: Add WriteAsync that returns right after the message is put into the send queue and reports the result
	//  of sending later. The session has to own the data after such call returns, so either copy the message or
	//  accept the message as io.Reader/io.WriterTo, e.g. a network message that serializes itself, instead of
	//  the slice of bytes. The same reader-based form can be added for the synchronous Write.
	if err := s.waitForSend(msg); err != nil {
		return 0, err
	}

	return len(msg), nil
}

// waitForSend waits to send a data, checking for a potential context cancellation.
// See Write for the description of results.
func (s *Session) waitForSend(data []byte) error {
	select {
	case <-s.ctx.Done():
		return ErrSessionShutdown // Do not even try to send on closed session.
	default:
	}
	// Channel to receive an error from sendLoop goroutine.
	// This channel is created per send. It will be closed later by sendLoop in case of successful send.
	// If we fail to send, the errCh is not closed and will be GCed when the Session is closed.
	errCh := make(chan error, 1)
	packet := newSendPacket(data, errCh)

	timer := s.tp.Get()
	timer.Reset(s.writeTimeout)
	defer s.tp.Put(timer)

	if s.logger.Enabled(s.ctx, slog.LevelDebug) {
		s.logger.Debug("Sending data", logging.Data(data))
	}
	select {
	case s.sendCh <- packet:
		s.logger.Debug("Data written into send channel")
	case <-s.ctx.Done():
		s.logger.Debug("Session shutdown while sending data")
		return ErrSessionShutdown
	case <-timer.C:
		s.logger.Debug("Connection write timeout while sending data")
		return ErrConnectionWriteTimeout
	}

	select {
	case err, ok := <-errCh:
		return s.sendResult(err, ok)
	case <-s.ctx.Done():
		return s.abandonSend(packet, errCh, ErrSessionShutdown)
	case <-timer.C:
		if packet.withdraw() {
			s.logger.Debug("Connection write timeout while waiting in send queue")
			return ErrConnectionWriteTimeout // The packet will never be sent.
		}
		if s.deadliner == nil {
			// The writing is in progress and nothing limits it, so its result can be unavailable forever.
			// TODO: The session stays half-alive here: sendLoop is blocked in the write until the other side
			//  reads or the session is closed, every following Write times out behind it, and the message can
			//  still be delivered later. Consider making the timeout fatal for such connections too: fail
			//  the session with ErrConnectionWriteTimeout, closing of the connection interrupts the write.
			s.logger.Debug("Connection write timeout while writing to connection without deadlines")
			return ErrConnectionWriteTimeout
		}
		// The writing is in progress and it is limited by the deadline of the connection, wait for its actual
		// result instead of reporting the timeout for the message that is possibly delivered.
		select {
		case err, ok := <-errCh:
			return s.sendResult(err, ok)
		case <-s.ctx.Done():
			return s.abandonSend(packet, errCh, ErrSessionShutdown)
		}
	}
}

// abandonSend is called when the sender stops waiting for the result of sending because of the given reason.
// The result could become available at the same moment, in this case it is preferred to the reason: e.g.
// the session is shut down by sendLoop right after reporting the failed write, and the error of the write is
// more informative than the shutdown.
func (s *Session) abandonSend(packet *sendPacket, errCh <-chan error, reason error) error {
	// Withdraw the packet if it is still in the queue. Otherwise, it waits until sendLoop finishes copying
	// the data, so the data of the sender is not accessed after that.
	packet.withdraw()
	select {
	case err, ok := <-errCh:
		return s.sendResult(err, ok)
	default:
	}
	s.logger.Debug("Stop waiting for result of sending", logging.Error(reason))
	return reason
}

// sendResult converts the value received from the error channel of the packet into the result of sending.
func (s *Session) sendResult(err error, ok bool) error {
	if !ok { // Channel was closed by sendLoop (successful send).
		s.logger.Debug("Data sent successfully")
		return nil // No error, data was sent successfully.
	}
	s.logger.Debug("Error sending data", logging.Error(err))
	return err
}

// sendLoop is a long-running goroutine that sends data to the connection.
func (s *Session) sendLoop() error {
	var dataBuf bytes.Buffer
	defer s.terminate()
	for {
		select {
		case <-s.ctx.Done():
			s.logger.Debug("Exiting connection send loop")
			return s.ctx.Err()

		case packet := <-s.sendCh:
			dataBuf.Reset()
			err := s.writePacket(packet, &dataBuf)
			if errors.Is(err, errPacketWithdrawn) {
				continue // The sender gave up waiting, skip the packet.
			}
			if err != nil {
				s.asyncSendErr(packet.err, err) // Report to the sender first, then close the session.
				if errors.Is(err, ErrSessionShutdown) {
					return nil // The session is closing already, nothing was written.
				}
				if isConnectionClosed(err) {
					s.terminate() // The connection was closed, it is not a failure.
				} else {
					s.fail(err)
				}
				return err
			}
			// No error, close the channel.
			close(packet.err)
		}
	}
}

// writePacket copies the data of the packet into the given empty buffer and writes it to the connection.
// The buffer is provided by sendLoop to be reused for all packets.
// It returns errPacketWithdrawn if the sender has withdrawn the packet and ErrSessionShutdown if the packet was not
// written because the session is closing.
func (s *Session) writePacket(packet *sendPacket, dataBuf *bytes.Buffer) error {
	taken, rErr := packet.takeInto(dataBuf)
	if !taken {
		return errPacketWithdrawn
	}
	if rErr != nil {
		s.logger.Error("Failed to copy data into buffer", logging.Error(rErr))
		return rErr
	}
	if dataBuf.Len() == 0 {
		return nil // Nothing to write.
	}

	data := dataBuf.Bytes()
	if s.logger.Enabled(s.ctx, slog.LevelDebug) {
		s.logger.Debug("Sending data to connection", slog.Int("len", len(data)), logging.Data(data))
	}
	if err := s.writeConnIfNotClosed(data); err != nil {
		if !errors.Is(err, ErrSessionShutdown) {
			s.logger.Error("Failed to write data into connection", logging.Error(err))
		}
		return err
	}
	s.logger.Debug("Data written into connection")
	return nil
}

// writeConnIfNotClosed writes to the connection. It returns ErrSessionShutdown without writing if the session
// is closing or its context is done, so the sender is not told that the data was sent.
func (s *Session) writeConnIfNotClosed(b []byte) error {
	// Check if the session is closing or the context is done before writing to the connection
	// (in case of parent context cancellation).
	if s.shuttingDown() {
		return ErrSessionShutdown
	}

	// Only sendLoop writes to the connection, so no locking is required here.
	// If the connection supports deadlines, the write is limited by the connection write timeout. Otherwise,
	// the blocked write is interrupted only by closing the connection.
	if s.deadliner != nil {
		if err := s.deadliner.SetWriteDeadline(time.Now().Add(s.writeTimeout)); err != nil {
			if s.draining.Load() {
				return ErrSessionShutdown // The connection was closed by the session, nothing was written.
			}
			return fmt.Errorf("failed to set write deadline: %w", err)
		}
	}
	_, err := s.conn.Write(b)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		// The message could be written partially, so the stream is broken and the session has to be closed.
		return errors.Join(ErrConnectionWriteTimeout, err)
	}
	return err
}

// shuttingDown reports whether the session is closing. The draining flag is checked because drain closes
// the connection before it cancels the context, so the context alone does not cover the closing in progress.
func (s *Session) shuttingDown() bool {
	if s.closing.Load() || s.draining.Load() {
		return true
	}
	select {
	case <-s.ctx.Done():
		return true
	default:
		return false
	}
}

// receiveLoop continues to receive data until a fatal error is encountered or underlying connection is closed.
// Receive loop works after handshake and accepts only length-prepended messages.
func (s *Session) receiveLoop() error {
	if !s.receiving.CompareAndSwap(false, true) {
		return nil // Prevent running multiple receive loops.
	}
	defer s.terminate()
	for {
		err := s.receive()
		if err == nil {
			continue
		}
		closed := errors.Is(err, ErrConnectionClosedOnRead)
		if closed {
			s.terminate() // The connection was closed, it is not a failure.
		} else {
			s.fail(err)
		}
		// The receiving loop ends here, and it is the only place where the end of the session is reported to
		// the handler: once and in the same goroutine as all other calls of the handler. The failure could be
		// detected by another loop earlier, then the error of reading is only its consequence.
		if cause := s.failure(); cause != nil {
			s.handler.OnFailure(s, cause)
		} else {
			s.handler.OnClose(s)
		}
		if closed {
			return nil // Exit normally on connection close.
		}
		return err
	}
}

func (s *Session) receive() error {
	if s.established.Load() {
		hdr := s.protocol.EmptyHeader()
		return s.readMessage(hdr)
	}
	return s.readHandshake()
}

func (s *Session) readHandshake() error {
	s.logger.Debug("Reading handshake")

	hs := s.protocol.EmptyHandshake()
	_, err := hs.ReadFrom(s.bufRead)
	if err != nil {
		if s.handshakeState.Load() == handshakeTimedOut {
			// The read was interrupted by the handshake timer, the read error is only a consequence.
			s.logger.Error("Handshake was not received in time")
			return ErrHandshakeTimeout
		}
		if errors.Is(err, io.EOF) {
			return ErrConnectionClosedOnRead
		}
		if isConnectionClosed(err) {
			return errors.Join(ErrConnectionClosedOnRead, err) // Wrap the error with ErrConnectionClosedOnRead.
		}
		s.logger.Error("Failed to read handshake from connection", logging.Error(err))
		return err
	}
	if !s.handshakeState.CompareAndSwap(handshakePending, handshakeReceived) {
		// The handshake arrived at the same moment the timeout expired or the session was closed.
		if s.handshakeState.Load() == handshakeTimedOut {
			s.logger.Error("Handshake was not received in time")
			return ErrHandshakeTimeout
		}
		return ErrConnectionClosedOnRead
	}
	if s.handshakeTimer != nil {
		s.handshakeTimer.Stop()
	}
	s.logger.Debug("Handshake successfully read")

	if !s.protocol.IsAcceptableHandshake(s, hs) {
		s.logger.Error("Handshake is not acceptable")
		s.handler.OnHandshakeFailed(s, hs)
		return ErrUnacceptableHandshake
	}
	// Handshake is acceptable, we can switch the session into established state.
	s.established.Store(true)
	s.handler.OnHandshake(s, hs)
	return nil
}

func (s *Session) readMessage(hdr Header) error {
	// Read the header
	if _, err := hdr.ReadFrom(s.bufRead); err != nil {
		if errors.Is(err, io.EOF) {
			return ErrConnectionClosedOnRead
		}
		if isConnectionClosed(err) {
			return errors.Join(ErrConnectionClosedOnRead, err) // Wrap the error with ErrConnectionClosedOnRead.
		}
		s.logger.Error("Failed to read header", logging.Error(err))
		return err
	}
	if err := s.checkMessageSize(hdr); err != nil {
		s.logger.Error("Unacceptable size of message", logging.Error(err))
		return err
	}
	if !s.protocol.IsAcceptableMessage(s, hdr) {
		// We have to discard the remaining part of the message.
		if _, err := io.CopyN(io.Discard, s.bufRead, int64(hdr.PayloadLength())); err != nil {
			s.logger.Error("Failed to discard message", logging.Error(err))
			return err
		}
		return nil // The message is skipped, continue with the next one.
	}
	// Read the new data
	if err := s.readMessagePayload(hdr, s.bufRead); err != nil {
		s.logger.Error("Failed to read message", logging.Error(err))
		return err
	}
	return nil
}

// checkMessageSize checks the size of the message declared by its header before anything is allocated or read
// for the message.
func (s *Session) checkMessageSize(hdr Header) error {
	size := uint64(hdr.HeaderLength()) + uint64(hdr.PayloadLength())
	limit := uint64(math.MaxInt) // The size is converted to int later, on 32-bit platforms it matters.
	if s.maxMessageSize > 0 {
		limit = uint64(s.maxMessageSize)
	}
	if size > limit {
		return fmt.Errorf("%w: declared size %d bytes exceeds the limit of %d bytes", ErrMessageTooLarge, size, limit)
	}
	return nil
}

func (s *Session) readMessagePayload(hdr Header, conn io.Reader) error {
	payloadLen := int(hdr.PayloadLength())
	s.logger.Debug("Reading message payload", "len", payloadLen)

	// Make room for the full message. The buffer is empty here, so it is reused if its capacity is sufficient,
	// otherwise bytes.Buffer allocates a bigger one.
	size := int(hdr.HeaderLength()) + payloadLen
	s.receiveBuffer.Grow(size)
	// The size of the message is used to decide on releasing the buffer, because the handler may read it out.
	defer s.releaseReceiveBuffer(size)
	_, err := hdr.WriteTo(&s.receiveBuffer)
	if err != nil {
		s.logger.Error("Failed to write header to receiving buffer", logging.Error(err))
		return err
	}
	// Read the payload directly into the spare capacity of the buffer. Reading with io.Copy is not used, because
	// it always requires additional free space in the buffer, so the buffer of the exact size would be reallocated.
	s.receiveBuffer.Grow(payloadLen) // Does nothing, unless the header has written more than its declared length.
	payload := s.receiveBuffer.AvailableBuffer()[:payloadLen]
	n, err := io.ReadFull(conn, payload)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			// The connection was closed by the other side in the middle of the message.
			s.logger.Error("Incomplete message payload", "expected", payloadLen, "actual", n)
			return io.ErrUnexpectedEOF
		}
		s.logger.Error("Failed to read payload to receiving buffer", logging.Error(err))
		return err
	}
	_, _ = s.receiveBuffer.Write(payload) // Appends the bytes that are already in place, never fails.
	s.logger.Debug("Message payload successfully read", "len", n)

	// The buffer is not modified during the invocation of OnReceive handler, the next message is read after it.
	// The slice of bytes passed into the handler is only valid for the duration of the handler invocation.
	// So inside the handler better deserialize message or make a copy of the bytes.
	if s.logger.Enabled(s.ctx, slog.LevelDebug) {
		s.logger.Debug("Invoking OnReceive handler", logging.Data(s.receiveBuffer.Bytes()))
	}
	s.handler.OnReceive(s, &s.receiveBuffer) // Invoke OnReceive handler.
	return nil
}

// releaseReceiveBuffer prepares the receiving buffer for the next message after the message of the given size
// was handled.
// The buffer is reused, unless the message was bigger than the limit: in this case the buffer is dropped, so the
// memory taken by an unusually big message is not held for the rest of the session's life.
//
// The decision is made by the size of the message, not by the capacity of the buffer, because bytes.Buffer grows
// by doubling and its capacity can exceed the limit for a message that fits it. So the capacity of the kept
// buffer can be up to about twice the limit.
func (s *Session) releaseReceiveBuffer(messageSize int) {
	if s.receiveBufferLimit > 0 && messageSize > s.receiveBufferLimit {
		s.receiveBuffer = bytes.Buffer{}
		return
	}
	s.receiveBuffer.Reset()
}

// keepaliveLoop is a long-running goroutine that periodically sends a Ping message to keep the connection alive
// and checks that the other side responds to it.
func (s *Session) keepaliveLoop() error {
	defer s.terminate()
	var pingSentAt int64 // The moment of sending the previous ping, zero if no ping was sent yet.
	for {
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-time.After(s.keepAliveInterval):
			if !s.established.Load() {
				continue // No pings before the handshake, the handshake timeout works there.
			}
			if pingSentAt != 0 && s.receivedNothingSince(pingSentAt) {
				s.logger.Error("No response to ping message", slog.Duration("interval", s.keepAliveInterval))
				s.fail(ErrKeepAliveNoResponse)
				return ErrKeepAliveNoResponse
			}
			// The moment is taken before sending, so the fastest response is always after it.
			pingSentAt = s.now()
			if err := s.sendPing(); err != nil {
				s.fail(err)
				return err
			}
		}
	}
}

// sendPing sends the Ping message provided by the Protocol. It returns nil if the session is shut down.
func (s *Session) sendPing() error {
	// Get actual Ping message from Protocol.
	p, pErr := s.protocol.Ping()
	if pErr != nil {
		s.logger.Error("Failed to get ping message", logging.Error(pErr))
		return errors.Join(ErrKeepAliveProtocolFailure, pErr)
	}
	if sndErr := s.waitForSend(p); sndErr != nil {
		if errors.Is(sndErr, ErrSessionShutdown) {
			return nil // Exit normally on session termination.
		}
		s.logger.Error("Failed to send ping message", logging.Error(sndErr))
		return errors.Join(ErrKeepAliveTimeout, sndErr)
	}
	return nil
}

// now returns the current moment on the monotonic clock of the session. It is never zero.
func (s *Session) now() int64 {
	return int64(time.Since(s.created)) + 1
}

// receivedNothingSince reports whether the receiving loop is waiting for data from the connection since the given
// moment or earlier, so not a single byte was received after it.
//
// If the loop is not waiting for data at the moment, e.g. it is busy with a slow handler, it reports false:
// the other side cannot be blamed for the data the session did not try to read.
func (s *Session) receivedNothingSince(moment int64) bool {
	waitingSince := s.readWaitingSince.Load()
	return waitingSince != 0 && waitingSince <= moment
}

// activityReader wraps the connection to track the moment since which the receiving loop is waiting for data.
// Every read that returns starts the tracking anew on the next read, so any received data counts as activity.
type activityReader struct {
	s *Session
	r io.Reader
}

func (a activityReader) Read(p []byte) (int, error) {
	a.s.readWaitingSince.Store(a.s.now())
	defer a.s.readWaitingSince.Store(0)
	return a.r.Read(p)
}

// errPacketWithdrawn is returned by writePacket for the packet withdrawn by its sender.
var errPacketWithdrawn = errors.New("packet withdrawn")

// sendPacket is used to pass the data from a sender to sendLoop.
//
// The packet refers to the data of the sender, it does not own a copy. The data is copied by sendLoop when
// it takes the packet from the queue. If the sender stops waiting earlier, it withdraws the packet. Both are
// done under the lock, so exactly one of them happens, and the data of the sender is never accessed after
// the sender has returned.
type sendPacket struct {
	mu        sync.Mutex // Guards the fields below and the reading from r.
	r         io.Reader
	taken     bool // The data was copied by sendLoop, the packet is being sent or already sent.
	withdrawn bool // The sender gave up waiting before the packet was taken, it must not be sent.
	err       chan<- error
}

func newSendPacket(data []byte, ch chan<- error) *sendPacket {
	return &sendPacket{r: bytes.NewReader(data), err: ch}
}

// takeInto copies the data of the packet into the buffer, unless the packet was withdrawn by the sender.
// It reports whether the packet was taken.
func (p *sendPacket) takeInto(buf *bytes.Buffer) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.withdrawn {
		return false, nil
	}
	p.taken = true
	_, err := buf.ReadFrom(p.r)
	return true, err
}

// withdraw is called by the sender that stops waiting for the packet to be sent. It reports whether the packet
// was withdrawn, so it will never be sent. Otherwise, the packet is already taken by sendLoop. In both cases
// the data of the sender is not accessed after the return.
func (p *sendPacket) withdraw() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.taken {
		return false
	}
	p.withdrawn = true
	return true
}

// asyncSendErr is used to try an async send of an error.
func (s *Session) asyncSendErr(ch chan<- error, err error) {
	if ch == nil {
		return
	}
	select {
	case ch <- err:
		s.logger.Debug("Error sent to channel", logging.Error(err))
	default:
	}
}

// isConnectionClosed reports whether the read error means that the connection was closed, either locally or by
// the other side. The error is examined by its identity, not by its message, so errors of a custom connection
// have to wrap one of the standard errors to be recognized.
func isConnectionClosed(err error) bool {
	if errors.Is(err, io.EOF) || // Closed by the other side.
		errors.Is(err, net.ErrClosed) || // Network connection closed locally.
		errors.Is(err, io.ErrClosedPipe) { // Pipe closed by any side.
		return true
	}
	for _, errno := range connectionClosedErrnos() {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}

func suppressContextCancellationError(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func localAddressFromConnOrZero(conn io.ReadWriteCloser) netip.AddrPort {
	if a, ok := conn.(addressable); ok {
		return addressPortFromAddr(a.LocalAddr())
	}
	return netip.AddrPort{} // Return zero AddrPort if connection address is not recognized.
}

func remoteAddressFromConnOrZero(conn io.ReadWriteCloser) netip.AddrPort {
	if a, ok := conn.(addressable); ok {
		return addressPortFromAddr(a.RemoteAddr())
	}
	return netip.AddrPort{} // Return zero AddrPort if connection address is not recognized.
}

func addressPortFromAddr(addr net.Addr) netip.AddrPort {
	if addr == nil {
		return netip.AddrPort{} // Return zero AddrPort if address is nil.
	}
	if tcpAddr, ok := addr.(*net.TCPAddr); ok {
		// The usual case, no need to format the address and parse it back.
		ap := tcpAddr.AddrPort()
		if !ap.IsValid() {
			return netip.AddrPort{} // Return zero AddrPort for nil or incomplete TCP address.
		}
		// IPv4 address can be stored in IPv6 form, e.g. for connections accepted by a dual-stack listener.
		// Convert it to plain IPv4, the same way as it is printed by the address itself.
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	}
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.AddrPort{} // Return zero AddrPort if parsing fails.
	}
	return ap
}
