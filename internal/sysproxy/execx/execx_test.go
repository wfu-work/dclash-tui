package execx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicWriteCallsRestoreconWhenAvailable(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dclash-proxy.conf")

	fake := NewFakeRunner()
	fake.AllowLookPath("restorecon", "/sbin/restorecon")

	if err := AtomicWriteFile(target, []byte("hello=1\n"), 0o644, fake, true); err != nil {
		t.Fatalf("AtomicWriteFile failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(got) != "hello=1\n" {
		t.Fatalf("got %q, want %q", string(got), "hello=1\n")
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("perm = %o, want 0644", info.Mode().Perm())
	}
	if !fake.Saw("restorecon", "-F", target) {
		t.Fatalf("expected restorecon -F %s call, calls=%v", target, fake.Calls())
	}

	// Without restorecon in PATH, should succeed silently.
	fake2 := NewFakeRunner()
	target2 := filepath.Join(dir, "dclash-proxy-2.conf")
	if err := AtomicWriteFile(target2, []byte("ok\n"), 0o640, fake2, true); err != nil {
		t.Fatalf("AtomicWriteFile without restorecon failed: %v", err)
	}
	if len(fake2.Calls()) != 0 {
		t.Fatalf("expected 0 runner calls when restorecon absent, got %v", fake2.Calls())
	}
}

func TestBackupOncePreservesOriginal(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "yum.conf")
	bak := filepath.Join(dir, "backups", "yum.conf.orig")

	if err := os.WriteFile(src, []byte("orig-v1\n"), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}
	if err := BackupOnce(src, bak, 0o600); err != nil {
		t.Fatalf("BackupOnce first call failed: %v", err)
	}
	if err := os.WriteFile(src, []byte("modified-v2\n"), 0o644); err != nil {
		t.Fatalf("modify src: %v", err)
	}
	if err := BackupOnce(src, bak, 0o600); err != nil {
		t.Fatalf("BackupOnce second call failed: %v", err)
	}
	got, err := os.ReadFile(bak)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(got) != "orig-v1\n" {
		t.Fatalf("backup overwritten: got %q, want %q", string(got), "orig-v1\n")
	}
}

func TestChownUserGroupHelper(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "config.yaml")
	_ = os.WriteFile(f, []byte("ok\n"), 0o640)
	// Non-root chown is a graceful no-op or resolves user/group; verify helper exists and handles unknown user safely when not root.
	if err := ChownFile(f, "dclash", "dclash"); err != nil {
		t.Fatalf("ChownFile non-root returned unexpected error: %v", err)
	}
}
