//go:build !windows

package networking

import "syscall"

// connectionClosedErrnos returns the system errors that mean the connection was closed or reset by the other side.
func connectionClosedErrnos() [3]syscall.Errno {
	return [...]syscall.Errno{
		syscall.ECONNRESET,   // Connection reset by peer.
		syscall.ECONNABORTED, // Software caused connection abort.
		syscall.EPIPE,        // Broken pipe, e.g. in Docker network built on top of pipe.
	}
}
