package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dclash-tui/internal/sysproxy/execx"
)

func TestProfileWriteAndRemove(t *testing.T) {
	dir := t.TempDir()
	fake := execx.NewFakeRunner()
	mgr := NewManager(fake, Options{
		ProfileProxyFile: filepath.Join(dir, "etc/profile.d/dclash-proxy.sh"),
		YumConfFile:      filepath.Join(dir, "etc/yum.conf"),
		BackupDir:        filepath.Join(dir, "var/lib/dclash/backups"),
	})

	if err := mgr.ApplyProfile(context.Background(), true, 7890, []string{"localhost", "10.0.0.0/8", ".local"}); err != nil {
		t.Fatalf("ApplyProfile enable failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "etc/profile.d/dclash-proxy.sh"))
	if err != nil {
		t.Fatalf("read profile script: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		"export http_proxy='http://127.0.0.1:7890'",
		"export https_proxy='http://127.0.0.1:7890'",
		"export HTTP_PROXY='http://127.0.0.1:7890'",
		"export HTTPS_PROXY='http://127.0.0.1:7890'",
		"export all_proxy='socks5://127.0.0.1:7890'",
		"export ALL_PROXY='socks5://127.0.0.1:7890'",
		"export no_proxy='localhost,10.0.0.0/8,.local'",
		"export NO_PROXY='localhost,10.0.0.0/8,.local'",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("profile script missing %q:\n%s", want, text)
		}
	}

	if err := mgr.ApplyProfile(context.Background(), false, 7890, nil); err != nil {
		t.Fatalf("ApplyProfile disable failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "etc/profile.d/dclash-proxy.sh")); !os.IsNotExist(err) {
		t.Fatalf("expected profile file removed, stat err=%v", err)
	}
}

func TestShellExportsSafeQuoting(t *testing.T) {
	mgr := NewManager(execx.NewFakeRunner(), Options{})

	badInputs := [][]string{
		{"localhost;rm -rf /"},
		{"foo$HOME"},
		{"bad`id`"},
		{"bad'quote"},
		{"bad\"quote"},
		{"has space"},
	}
	for _, list := range badInputs {
		if _, err := mgr.RenderShellOn(7890, list); err == nil {
			t.Fatalf("RenderShellOn(%v) = nil, want validation error", list)
		}
	}

	out, err := mgr.RenderShellOn(7890, []string{"localhost", "127.0.0.1", "harbor.internal.com"})
	if err != nil {
		t.Fatalf("RenderShellOn valid failed: %v", err)
	}
	if !strings.Contains(out, "export no_proxy='localhost,127.0.0.1,harbor.internal.com'") {
		t.Fatalf("unexpected RenderShellOn output:\n%s", out)
	}

	off := mgr.RenderShellOff()
	if !strings.Contains(off, "unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY all_proxy ALL_PROXY no_proxy NO_PROXY") {
		t.Fatalf("unexpected RenderShellOff output:\n%s", off)
	}
}

func TestYumManagerDirtyFileAndConflict(t *testing.T) {
	dir := t.TempDir()
	yumPath := filepath.Join(dir, "yum.conf")
	backupDir := filepath.Join(dir, "backups")

	// Dirty CRLF, comments inside [main], another [myrepo] section, no trailing newline.
	dirty := "[main]\r\ncachedir=/var/cache/yum\r\n# keep this comment\r\nkeepcache=0\r\n[myrepo]\r\nname=Internal\r\nbaseurl=http://10.0.0.2/repo"
	if err := os.WriteFile(yumPath, []byte(dirty), 0o644); err != nil {
		t.Fatalf("write dirty yum.conf: %v", err)
	}

	mgr := NewManager(execx.NewFakeRunner(), Options{
		YumConfFile: yumPath,
		BackupDir:   backupDir,
	})

	if err := mgr.ApplyYum(context.Background(), true, 7890); err != nil {
		t.Fatalf("ApplyYum enable failed: %v", err)
	}
	// Verify backup created.
	if _, err := os.Stat(filepath.Join(backupDir, "yum.conf.orig")); err != nil {
		t.Fatalf("expected yum.conf.orig backup: %v", err)
	}

	gotBytes, _ := os.ReadFile(yumPath)
	got := string(gotBytes)
	mainIdx := strings.Index(got, "[main]")
	markerIdx := strings.Index(got, YumMarkerBegin)
	repoIdx := strings.Index(got, "[myrepo]")
	if !(mainIdx >= 0 && markerIdx > mainIdx && repoIdx > markerIdx) {
		t.Fatalf("marker not inserted inside [main] before [myrepo]:\n%s", got)
	}
	if !strings.Contains(got, "proxy=http://127.0.0.1:7890") || !strings.Contains(got, "baseurl=http://10.0.0.2/repo") {
		t.Fatalf("unexpected yum.conf after enable:\n%s", got)
	}

	// Re-apply with updated port should replace in-place without duplicating markers.
	if err := mgr.ApplyYum(context.Background(), true, 7899); err != nil {
		t.Fatalf("ApplyYum update port failed: %v", err)
	}
	gotBytes2, _ := os.ReadFile(yumPath)
	got2 := string(gotBytes2)
	if strings.Count(got2, YumMarkerBegin) != 1 || !strings.Contains(got2, "proxy=http://127.0.0.1:7899") {
		t.Fatalf("expected single updated marker block:\n%s", got2)
	}

	// Disable should remove marker block cleanly while preserving original content.
	if err := mgr.ApplyYum(context.Background(), false, 7899); err != nil {
		t.Fatalf("ApplyYum disable failed: %v", err)
	}
	gotBytes3, _ := os.ReadFile(yumPath)
	got3 := string(gotBytes3)
	if strings.Contains(got3, YumMarkerBegin) || strings.Contains(got3, "proxy=http://127.0.0.1:7899") {
		t.Fatalf("marker block not removed:\n%s", got3)
	}
	if !strings.Contains(got3, "# keep this comment") || !strings.Contains(got3, "baseurl=http://10.0.0.2/repo") {
		t.Fatalf("original yum.conf content damaged:\n%s", got3)
	}

	// Conflict detection: manual proxy= outside markers.
	conflictConf := "[main]\ncachedir=/var/cache/yum\nproxy=http://corp-proxy:3128\n"
	if err := os.WriteFile(yumPath, []byte(conflictConf), 0o644); err != nil {
		t.Fatalf("write conflict yum.conf: %v", err)
	}
	st, err := mgr.InspectYum()
	if err != nil {
		t.Fatalf("InspectYum failed: %v", err)
	}
	if !st.ExternalProxyConflict {
		t.Fatalf("expected ExternalProxyConflict=true, got %+v", st)
	}
}

func TestGitManagerOwnershipProtection(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("git", "/usr/bin/git")
	mgr := NewManager(fake, Options{})

	// Disabling when NOT owned must NOT touch git config.
	owned, err := mgr.ApplyGit(context.Background(), false, 7890, false)
	if err != nil {
		t.Fatalf("ApplyGit disable unowned failed: %v", err)
	}
	if owned {
		t.Fatalf("expected owned=false")
	}
	if len(fake.Calls()) != 0 {
		t.Fatalf("expected zero git calls when unowned, got %v", fake.Calls())
	}

	// Enabling sets system http.proxy & https.proxy and returns owned=true.
	owned, err = mgr.ApplyGit(context.Background(), true, 7890, false)
	if err != nil {
		t.Fatalf("ApplyGit enable failed: %v", err)
	}
	if !owned {
		t.Fatalf("expected owned=true after enable")
	}
	if !fake.Saw("git", "config", "--system", "http.proxy", "http://127.0.0.1:7890") ||
		!fake.Saw("git", "config", "--system", "https.proxy", "http://127.0.0.1:7890") {
		t.Fatalf("missing expected git config --system calls: %v", fake.Calls())
	}

	// Disabling when owned unsets both.
	fake.Reset()
	fake.AllowLookPath("git", "/usr/bin/git")
	owned, err = mgr.ApplyGit(context.Background(), false, 7890, true)
	if err != nil {
		t.Fatalf("ApplyGit disable owned failed: %v", err)
	}
	if owned {
		t.Fatalf("expected owned=false after disable")
	}
	if !fake.Saw("git", "config", "--system", "--unset-all", "http.proxy") ||
		!fake.Saw("git", "config", "--system", "--unset-all", "https.proxy") {
		t.Fatalf("missing unset calls: %v", fake.Calls())
	}
}

func TestYumInlineCommentsUnbalancedMarkersAndPermPreserved(t *testing.T) {
	dir := t.TempDir()
	yumPath := filepath.Join(dir, "yum.conf")
	backupDir := filepath.Join(dir, "backups")

	// Inline comments on section headers + strict 0600 permissions (e.g. contains proxy_password).
	conf := "[main] # primary section\ncachedir=/var/cache/yum\n[myrepo] # internal repo\nname=Corp\n"
	if err := os.WriteFile(yumPath, []byte(conf), 0o600); err != nil {
		t.Fatalf("write yum.conf: %v", err)
	}
	mgr := NewManager(execx.NewFakeRunner(), Options{YumConfFile: yumPath, BackupDir: backupDir})
	if err := mgr.ApplyYum(context.Background(), true, 7890); err != nil {
		t.Fatalf("ApplyYum with inline comments failed: %v", err)
	}
	got, _ := os.ReadFile(yumPath)
	s := string(got)
	if !(strings.Index(s, "[main]") < strings.Index(s, YumMarkerBegin) && strings.Index(s, YumMarkerBegin) < strings.Index(s, "[myrepo]")) {
		t.Fatalf("marker inserted outside [main] when headers have inline comments:\n%s", s)
	}
	info, _ := os.Stat(yumPath)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("yum.conf mode changed from 0600 to %o", info.Mode().Perm())
	}

	// Unbalanced marker (Begin without End) must return an error instead of deleting tail of file.
	broken := "[main]\n" + YumMarkerBegin + "\nproxy=http://127.0.0.1:7890\n[important-repo]\nbaseurl=http://10.0.0.1\n"
	_ = os.WriteFile(yumPath, []byte(broken), 0o644)
	if err := mgr.ApplyYum(context.Background(), false, 7890); err == nil {
		t.Fatalf("expected error on unbalanced yum marker block")
	}
	afterBroken, _ := os.ReadFile(yumPath)
	if !strings.Contains(string(afterBroken), "[important-repo]") {
		t.Fatalf("unbalanced marker wiped rest of yum.conf")
	}
}

func TestGitRefusesToClobberPreExistingUserProxy(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("git", "/usr/bin/git")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "http://corp-proxy:3128\n"}}, "git", "config", "--system", "--get", "http.proxy")

	mgr := NewManager(fake, Options{})
	owned, err := mgr.ApplyGit(context.Background(), true, 7890, false)
	if err == nil {
		t.Fatalf("expected error refusing to overwrite pre-existing git system proxy")
	}
	if owned {
		t.Fatalf("owned must remain false when refusing clobber")
	}
	if fake.Saw("git", "config", "--system", "http.proxy", "http://127.0.0.1:7890") {
		t.Fatalf("must not overwrite pre-existing user git proxy")
	}
}
