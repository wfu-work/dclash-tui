package execx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"
)

// AtomicWriteFile writes data to a temporary file in the same directory, syncs,
// sets perm, renames into place, and optionally calls `restorecon -F` when SELinux
// tools are present on the host.
func AtomicWriteFile(path string, data []byte, perm os.FileMode, runner Runner, restoreSELinux bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".dclash-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false

	if restoreSELinux && runner != nil {
		if _, err := runner.LookPath("restorecon"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = runner.Run(ctx, "restorecon", "-F", path)
		}
	}
	return nil
}

// BackupOnce copies srcPath to backupPath only if backupPath does not yet exist.
func BackupOnce(srcPath, backupPath string, perm os.FileMode) error {
	if _, err := os.Stat(backupPath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	return AtomicWriteFile(backupPath, data, perm, nil, false)
}

// ChownFile sets ownership of path to userName:groupName when running as root.
// Passing "" for userName or groupName leaves that ID unchanged (-1).
// When running as a non-root user (e.g. local tests), it is a safe no-op.
func ChownFile(path, userName, groupName string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	uid, gid := -1, -1
	if userName != "" {
		u, err := user.Lookup(userName)
		if err != nil {
			return fmt.Errorf("lookup user %q: %w", userName, err)
		}
		v, err := strconv.Atoi(u.Uid)
		if err != nil {
			return err
		}
		uid = v
	}
	if groupName != "" {
		g, err := user.LookupGroup(groupName)
		if err != nil {
			return fmt.Errorf("lookup group %q: %w", groupName, err)
		}
		v, err := strconv.Atoi(g.Gid)
		if err != nil {
			return err
		}
		gid = v
	}
	return os.Chown(path, uid, gid)
}
