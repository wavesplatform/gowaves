package networking

import "syscall"

// ConnectionClosedErrnos exposes the platform-specific list of system errors to the external tests.
func ConnectionClosedErrnos() []syscall.Errno {
	errnos := connectionClosedErrnos()
	return errnos[:]
}
