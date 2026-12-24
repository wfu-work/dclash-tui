//go:build linux

package daemon

import (
	"net"

	"golang.org/x/sys/unix"
)

// extractPeerUID reads the connecting process UID from a Unix socket via SO_PEERCRED.
// Returns -1 if credentials cannot be verified (never fails open to root).
func extractPeerUID(conn net.Conn) int {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return -1
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return -1
	}
	uid := -1
	_ = raw.Control(func(fd uintptr) {
		cred, cerr := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if cerr == nil && cred != nil {
			uid = int(cred.Uid)
		}
	})
	return uid
}
