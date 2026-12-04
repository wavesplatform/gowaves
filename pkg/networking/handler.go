package networking

import (
	"io"
	"net"
	"net/netip"
)

// Endpoint describes both ends of a session. It exposes the local and the remote addresses in both net.Addr and
// netip.AddrPort formats. The netip.AddrPort is invalid if the address of the underlying connection is unknown.
//
// Endpoint is a read-only view of a [Session] passed to [Protocol]. Values of the same session are equal, so
// an Endpoint can be used as a key to keep the state of a session.
type Endpoint interface {
	LocalAddr() net.Addr
	LocalAddrPort() netip.AddrPort
	RemoteAddr() net.Addr
	RemoteAddrPort() netip.AddrPort
}

// EndpointWriter is an [Endpoint] that also allows to write to the other side. It is the view of a [Session]
// passed to [Handler].
type EndpointWriter interface {
	Endpoint
	io.Writer
}

// Handler is an interface for handling new messages, handshakes and session close events.
// All handler functions are called synchronously in goroutines of internal loops.
// Synchronously calling functions of Session itself inside handlers may lead to deadlocks.
type Handler interface {
	// OnReceive is triggered when a new message is received.
	// The message, including its header, is available for reading from the provided io.Reader.
	//
	// The reader is valid only until OnReceive returns: it is backed by the internal buffer of the session, which
	// is reused for the next message. The implementation must read or deserialize the message before returning
	// and must not keep the reader or pass it to another goroutine that outlives the call. To process the message
	// asynchronously, copy the bytes first.
	OnReceive(EndpointWriter, io.Reader)

	// OnHandshake is triggered when a valid handshake is received.
	// Called after the protocol verifies that the received handshake is acceptable.
	OnHandshake(EndpointWriter, Handshake)

	// OnHandshakeFailed is triggered when an invalid or unacceptable handshake is received.
	// Called after the protocol rejects the handshake.
	OnHandshakeFailed(EndpointWriter, Handshake)

	// OnClose is triggered when the session is closed.
	// Called when the underlying network connection is detected as closed during a read operation.
	OnClose(EndpointWriter)

	// OnFailure is triggered when a session fails due to a network error.
	// Called when an unexpected error occurs while reading from the connection or sending keep-alive messages.
	OnFailure(EndpointWriter, error)
}
