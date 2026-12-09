package networking

import (
	"log/slog"
	"time"
)

const (
	defaultKeepAliveInterval      = 1 * time.Minute
	defaultConnectionWriteTimeout = 15 * time.Second
	defaultSendQueueSize          = 1
	defaultHandshakeTimeout       = 30 * time.Second
	defaultReceiveBufferLimit     = 2 << 20   // 2 MiB, enough to keep the buffer for messages with full blocks.
	defaultMaxMessageSize         = 100 << 20 // 100 MiB, the same as the limit of package p2p/conn.
)

// Config holds the parameters of a new [Session].
//
// Config is a value: every With method returns a modified copy and leaves the original intact, so one Config can be
// used as a base for many others. The session takes what it needs from the Config on creation, later changes of
// the Config do not affect the session.
type Config struct {
	slogHandler            slog.Handler
	protocol               Protocol
	handler                Handler
	keepAlive              bool
	keepAliveInterval      time.Duration
	connectionWriteTimeout time.Duration
	sendQueueSize          int
	handshakeTimeout       time.Duration
	receiveBufferLimit     int
	maxMessageSize         int
	attributes             []any
}

// NewConfig creates a new Config and sets default keepAliveInterval, connectionWriteTimeout, sendQueueSize,
// handshakeTimeout, receiveBufferLimit and maxMessageSize.
// KeepAlive is enabled by default.
// Protocol and Handler should be set explicitly.
func NewConfig() Config {
	return Config{
		keepAlive:              true,
		keepAliveInterval:      defaultKeepAliveInterval,
		connectionWriteTimeout: defaultConnectionWriteTimeout,
		sendQueueSize:          defaultSendQueueSize,
		handshakeTimeout:       defaultHandshakeTimeout,
		receiveBufferLimit:     defaultReceiveBufferLimit,
		maxMessageSize:         defaultMaxMessageSize,
		attributes:             nil,
	}
}

// WithProtocol sets the protocol.
func (c Config) WithProtocol(p Protocol) Config {
	c.protocol = p
	return c
}

// WithHandler sets the handler.
func (c Config) WithHandler(h Handler) Config {
	c.handler = h
	return c
}

// WithSlogHandler sets the slog handler.
func (c Config) WithSlogHandler(handler slog.Handler) Config {
	c.slogHandler = handler
	return c
}

// WithWriteTimeout sets connection write timeout attribute to the Config.
// The timeout limits the time [Session.Write] waits for the message to be sent. If the underlying connection
// supports write deadlines (like [net.Conn]), the timeout also limits every write to the connection. The message
// could be written partially on such timeout, so the session is closed with [ErrConnectionWriteTimeout].
// See [Session.Write] for the details.
func (c Config) WithWriteTimeout(timeout time.Duration) Config {
	c.connectionWriteTimeout = timeout
	return c
}

// WithHandshakeTimeout sets the time given to the other side to send its handshake, counted from the creation of
// the session. If the handshake is not received in time, the session is closed and [Handler.OnFailure] is called
// with [ErrHandshakeTimeout]. Zero disables the timeout, negative values are invalid. The default is 30 seconds.
func (c Config) WithHandshakeTimeout(timeout time.Duration) Config {
	c.handshakeTimeout = timeout
	return c
}

// WithMaxMessageSize sets the maximum size in bytes of an incoming message, the header and the payload together,
// as they are declared by the header of the message. If the header declares a bigger message, nothing is
// allocated or read for it: the session is closed and [Handler.OnFailure] is called with [ErrMessageTooLarge].
// The check is made before [Protocol.IsAcceptableMessage], which can apply stricter limits per message type.
//
// It protects from the other side that makes the session allocate or discard gigabytes by a single header.
// Zero disables the limit, negative values are invalid. The default is 100 MiB.
func (c Config) WithMaxMessageSize(size int) Config {
	c.maxMessageSize = size
	return c
}

// WithReceiveBufferLimit sets the maximum size in bytes of the message which receiving buffer is kept by the session
// for the next messages. The buffer grows to fit the biggest received message and is reused for the next ones.
// After handling the message bigger than the limit, the buffer is released and a new one is allocated for the next
// message.
//
// The buffer grows by doubling its capacity, so the session can keep up to about twice the limit of memory.
//
// The limit does not restrict the size of messages, use [Protocol.IsAcceptableMessage] for that. It should be
// bigger than the usual big message of the protocol, otherwise the buffer is reallocated for every such message.
// Zero disables the limit, so the buffer never shrinks, negative values are invalid. The default is 2 MiB.
func (c Config) WithReceiveBufferLimit(limit int) Config {
	c.receiveBufferLimit = limit
	return c
}

// WithSendQueueSize sets the number of messages that can wait for sending without blocking the next sender.
// Zero makes the queue unbuffered, negative values are invalid. The default size is 1.
//
// Note that [Session.Write] returns only after its message is written to the connection, so the bigger queue does
// not make a single writer faster. It lets the keep-alive loop and concurrent writers to enqueue messages while
// another message is being written.
func (c Config) WithSendQueueSize(size int) Config {
	c.sendQueueSize = size
	return c
}

// WithSlogAttribute adds an attribute to the slice of attributes.
func (c Config) WithSlogAttribute(attr slog.Attr) Config {
	return c.WithSlogAttributes(attr)
}

// WithSlogAttributes adds given attributes to the slice of attributes.
func (c Config) WithSlogAttributes(attrs ...slog.Attr) Config {
	// Always copy the attributes into a new slice, otherwise the configs derived from the same base could share
	// the backing array and overwrite attributes of each other.
	attributes := make([]any, 0, len(c.attributes)+len(attrs))
	attributes = append(attributes, c.attributes...)
	for _, attr := range attrs {
		attributes = append(attributes, attr)
	}
	c.attributes = attributes
	return c
}

// WithKeepAliveDisabled disables sending of keep-alive messages and, as a consequence, the detection of
// the silent other side.
func (c Config) WithKeepAliveDisabled() Config {
	c.keepAlive = false
	return c
}

// WithKeepAliveInterval sets the interval between keep-alive messages. The interval must be positive if
// keep-alive is enabled.
//
// The interval is also the time given to the other side to respond: if nothing is received during the interval
// after a keep-alive message was sent, the session is closed and [Handler.OnFailure] is called with
// [ErrKeepAliveNoResponse]. Any received data counts, not only the reply to the keep-alive message itself.
func (c Config) WithKeepAliveInterval(interval time.Duration) Config {
	c.keepAliveInterval = interval
	return c
}

// validate checks that the Config can be used to create a session.
func (c Config) validate() error {
	if c.protocol == nil {
		return ErrInvalidConfigurationNoProtocol
	}
	if c.handler == nil {
		return ErrInvalidConfigurationNoHandler
	}
	if c.keepAlive && c.keepAliveInterval <= 0 {
		return ErrInvalidConfigurationNoKeepAliveInterval
	}
	if c.connectionWriteTimeout <= 0 {
		return ErrInvalidConfigurationNoWriteTimeout
	}
	if c.sendQueueSize < 0 {
		return ErrInvalidConfigurationSendQueueSize
	}
	if c.handshakeTimeout < 0 {
		return ErrInvalidConfigurationHandshakeTimeout
	}
	if c.receiveBufferLimit < 0 {
		return ErrInvalidConfigurationReceiveBufferLimit
	}
	if c.maxMessageSize < 0 {
		return ErrInvalidConfigurationMaxMessageSize
	}
	return nil
}
