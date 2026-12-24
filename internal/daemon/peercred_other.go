//go:build !linux

package daemon

import (
	"net"
	"os"
)

func extractPeerUID(_ net.Conn) int {
	return os.Geteuid()
}
