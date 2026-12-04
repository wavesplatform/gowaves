package networking

// Error is the type of all errors produced by the [networking] package itself. Errors of the underlying
// connection are returned as is, possibly joined with an Error.
//
// Every specific error belongs to one of the categories: [ErrInvalidConfiguration], [ErrTimeout], [ErrClosed] or
// [ErrProtocol]. Both specific errors and categories can be checked with [errors.Is]:
//
//	if errors.Is(err, networking.ErrTimeout) { ... }                // Any timeout.
//	if errors.Is(err, networking.ErrConnectionWriteTimeout) { ... } // The specific one.
//
// To get the Error itself from an error chain use [errors.As].
type Error struct {
	category *Error
	msg      string
}

func newError(category *Error, msg string) *Error {
	return &Error{category: category, msg: msg}
}

// Error returns the description of the error.
func (e *Error) Error() string {
	return e.msg
}

// Unwrap returns the category of the error or nil if the error is a category itself.
func (e *Error) Unwrap() error {
	if e.category == nil {
		return nil // Return untyped nil to stop unwrapping.
	}
	return e.category
}

// Category returns the category the error belongs to. For a category it returns the category itself.
func (e *Error) Category() *Error {
	if e.category == nil {
		return e
	}
	return e.category
}

// Categories of errors.
var (
	// ErrInvalidConfiguration is the category of errors caused by invalid parameters of a new session.
	ErrInvalidConfiguration = newError(nil, "invalid configuration")

	// ErrTimeout is the category of errors caused by expired timeouts.
	ErrTimeout = newError(nil, "timeout")

	// ErrClosed is the category of errors caused by a closed session or connection.
	ErrClosed = newError(nil, "closed")

	// ErrProtocol is the category of errors caused by the [Protocol] implementation or by the data that violates it.
	ErrProtocol = newError(nil, "protocol failure")
)

var (
	// ErrInvalidConfigurationNoProtocol is used when the configuration has no protocol.
	ErrInvalidConfigurationNoProtocol = newError(ErrInvalidConfiguration, "invalid configuration: empty protocol")

	// ErrInvalidConfigurationNoHandler is used when the configuration has no handler.
	ErrInvalidConfigurationNoHandler = newError(ErrInvalidConfiguration, "invalid configuration: empty handler")

	// ErrInvalidConfigurationNoKeepAliveInterval is used when the configuration has an invalid keep-alive interval.
	ErrInvalidConfigurationNoKeepAliveInterval = newError(ErrInvalidConfiguration,
		"invalid configuration: invalid keep-alive interval value")

	// ErrInvalidConfigurationNoWriteTimeout is used when the configuration has an invalid write timeout.
	ErrInvalidConfigurationNoWriteTimeout = newError(ErrInvalidConfiguration,
		"invalid configuration: invalid write timeout value")

	// ErrInvalidConfigurationSendQueueSize is used when the configuration has a negative size of the send queue.
	ErrInvalidConfigurationSendQueueSize = newError(ErrInvalidConfiguration,
		"invalid configuration: invalid send queue size value")

	// ErrInvalidConfigurationHandshakeTimeout is used when the configuration has a negative handshake timeout.
	ErrInvalidConfigurationHandshakeTimeout = newError(ErrInvalidConfiguration,
		"invalid configuration: invalid handshake timeout value")

	// ErrInvalidConfigurationReceiveBufferLimit is used when the configuration has a negative limit of
	// the receiving buffer.
	ErrInvalidConfigurationReceiveBufferLimit = newError(ErrInvalidConfiguration,
		"invalid configuration: invalid receive buffer limit value")

	// ErrInvalidConfigurationMaxMessageSize is used when the configuration has a negative maximum message size.
	ErrInvalidConfigurationMaxMessageSize = newError(ErrInvalidConfiguration,
		"invalid configuration: invalid maximum message size value")

	// ErrNilConnection is raised on creation of Session with a nil connection.
	ErrNilConnection = newError(ErrInvalidConfiguration, "nil connection")

	// ErrEmptyTimerPool is raised on creation of Session with a nil pool.
	ErrEmptyTimerPool = newError(ErrInvalidConfiguration, "empty timer pool")

	// ErrUnacceptableHandshake is used when the handshake is not accepted.
	ErrUnacceptableHandshake = newError(ErrProtocol, "handshake is not accepted")

	// ErrMessageTooLarge is used when the header of an incoming message declares the size bigger than the maximum
	// message size. The session is closed on this error, because the rest of the stream cannot be trusted.
	ErrMessageTooLarge = newError(ErrProtocol, "message is too large")

	// ErrKeepAliveProtocolFailure is used when the protocol failed to provide a keep-alive message.
	ErrKeepAliveProtocolFailure = newError(ErrProtocol, "protocol failed to provide a keep-alive message")

	// ErrSessionShutdown is used if there is a shutdown during an operation.
	ErrSessionShutdown = newError(ErrClosed, "session shutdown")

	// ErrConnectionClosedOnRead indicates that the connection was closed while reading.
	ErrConnectionClosedOnRead = newError(ErrClosed, "connection closed on read")

	// ErrConnectionWriteTimeout indicates that we hit the timeout writing to the underlying stream connection.
	ErrConnectionWriteTimeout = newError(ErrTimeout, "connection write timeout")

	// ErrHandshakeTimeout indicates that the handshake was not received from the other side in time.
	ErrHandshakeTimeout = newError(ErrTimeout, "handshake timeout")

	// ErrKeepAliveNoResponse indicates that nothing was received from the other side during the keep-alive interval
	// after sending a keep-alive message.
	ErrKeepAliveNoResponse = newError(ErrTimeout, "no response to keep-alive message")

	// ErrKeepAliveTimeout indicates that we failed to send keep-alive message and abandon a keep-alive loop.
	ErrKeepAliveTimeout = newError(ErrTimeout, "keep-alive loop timeout")
)
