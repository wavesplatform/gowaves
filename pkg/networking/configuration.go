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
)

// Config allows to set some parameters of the [Conn] or it's underlying connection.
type Config struct {
	slogHandler            slog.Handler
	protocol               Protocol
	handler                Handler
	keepAlive              bool
	keepAliveInterval      time.Duration
	connectionWriteTimeout time.Duration
	sendQueueSize          int
	handshakeTimeout       time.Duration
	attributes             []any
}

// NewConfig creates a new Config and sets default keepAliveInterval, connectionWriteTimeout, sendQueueSize
// and handshakeTimeout.
// KeepAlive is enabled by default.
// Protocol and Handler should be set explicitly.
func NewConfig() *Config {
	return &Config{
		keepAlive:              true,
		keepAliveInterval:      defaultKeepAliveInterval,
		connectionWriteTimeout: defaultConnectionWriteTimeout,
		sendQueueSize:          defaultSendQueueSize,
		handshakeTimeout:       defaultHandshakeTimeout,
		attributes:             nil,
	}
}

// WithProtocol sets the protocol.
func (c *Config) WithProtocol(p Protocol) *Config {
	c.protocol = p
	return c
}

// WithHandler sets the handler.
func (c *Config) WithHandler(h Handler) *Config {
	c.handler = h
	return c
}

// WithSlogHandler sets the slog handler.
func (c *Config) WithSlogHandler(handler slog.Handler) *Config {
	c.slogHandler = handler
	return c
}

// WithWriteTimeout sets connection write timeout attribute to the Config.
// The timeout limits the time [Session.Write] waits for the message to be sent. If the underlying connection
// supports write deadlines (like [net.Conn]), the timeout also limits every write to the connection. The message
// could be written partially on such timeout, so the session is closed with [ErrConnectionWriteTimeout].
func (c *Config) WithWriteTimeout(timeout time.Duration) *Config {
	c.connectionWriteTimeout = timeout
	return c
}

// WithHandshakeTimeout sets the time given to the other side to send its handshake, counted from the creation of
// the session. If the handshake is not received in time, the session is closed and [Handler.OnFailure] is called
// with [ErrHandshakeTimeout]. Zero disables the timeout, negative values are invalid. The default is 30 seconds.
func (c *Config) WithHandshakeTimeout(timeout time.Duration) *Config {
	c.handshakeTimeout = timeout
	return c
}

// WithSendQueueSize sets the number of messages that can wait for sending without blocking the next sender.
// Zero makes the queue unbuffered, negative values are invalid. The default size is 1.
//
// Note that [Session.Write] returns only after its message is written to the connection, so the bigger queue does
// not make a single writer faster. It lets the keep-alive loop and concurrent writers to enqueue messages while
// another message is being written.
func (c *Config) WithSendQueueSize(size int) *Config {
	c.sendQueueSize = size
	return c
}

// WithSlogAttribute adds an attribute to the slice of attributes.
func (c *Config) WithSlogAttribute(attr slog.Attr) *Config {
	c.attributes = append(c.attributes, attr)
	return c
}

// WithSlogAttributes adds given attributes to the slice of attributes.
func (c *Config) WithSlogAttributes(attrs ...slog.Attr) *Config {
	for _, attr := range attrs {
		c.attributes = append(c.attributes, attr)
	}
	return c
}

func (c *Config) WithKeepAliveDisabled() *Config {
	c.keepAlive = false
	return c
}

func (c *Config) WithKeepAliveInterval(interval time.Duration) *Config {
	c.keepAliveInterval = interval
	return c
}
