//go:build linux

package mihomo

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// configureProcessCredential runs mihomo under the dedicated unprivileged system user
// (typically "dclash") when daemon itself is running as root. Fails closed rather than
// running Mihomo as root if user lookup fails.
func configureProcessCredential(cmd *exec.Cmd, runAsUser string) (int, error) {
	if runAsUser == "" || os.Geteuid() != 0 {
		return os.Geteuid(), nil
	}
	u, err := user.Lookup(runAsUser)
	if err != nil {
		return 0, fmt.Errorf("refusing to start mihomo as root: user %q not found (%w)", runAsUser, err)
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err1 != nil || err2 != nil || uid == 0 {
		return 0, fmt.Errorf("refusing to start mihomo with invalid/root UID for user %q", runAsUser)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
		},
	}
	return int(uid), nil
}

// LookupUserUID resolves a Linux username to its UID (0 if unavailable).
func LookupUserUID(username string) int {
	if username == "" {
		return 0
	}
	u, err := user.Lookup(username)
	if err != nil {
		return 0
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return 0
	}
	return uid
}
