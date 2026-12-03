package networking

import "syscall"

// connectionClosedErrnos returns the system errors that mean the connection was closed or reset by the other side.
// On Windows the portable error numbers of package syscall are never returned by the network stack, so Winsock
// ones are used.
func connectionClosedErrnos() [2]syscall.Errno {
	return [...]syscall.Errno{
		syscall.WSAECONNRESET,   // An existing connection was forcibly closed by the remote host.
		syscall.WSAECONNABORTED, // An established connection was aborted by the software in your host machine.
	}
}
