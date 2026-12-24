//go:build !linux

package mihomo

import (
	"os"
	"os/exec"
)

func configureProcessCredential(_ *exec.Cmd, _ string) (int, error) {
	return os.Geteuid(), nil
}

// LookupUserUID returns 0 on non-Linux development platforms.
func LookupUserUID(_ string) int {
	return 0
}
