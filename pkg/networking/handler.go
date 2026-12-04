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
// All handler functions are called synchronously in goroutines of internal loops, so a slow handler delays
// the processing of the following messages.
//
// The [EndpointWriter] passed to every function is everything a handler needs to implement the behavior of a peer:
// it identifies the session and allows to reply to the other side. A handler is not supposed to keep the [Session]
// itself or to call its functions: [Session.Close] waits for the internal loops to finish, so calling it inside
// a handler is a deadlock.
//
// A handler that decides to drop the session, e.g. on an invalid message, should signal the owner of the session,
// by a channel or other means, and return. The owner closes the session from its own goroutine.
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
