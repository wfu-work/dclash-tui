package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dclash-tui/internal/config"
	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/internal/sysproxy/shell"
	"dclash-tui/internal/sysproxy/tproxy"
)

func TestRenderSystemdUnitHasCleanupNetSafety(t *testing.T) {
	mgr := NewManager(config.PathsWithRoot(t.TempDir()), execx.NewFakeRunner())
	unit := mgr.RenderSystemdUnit("/usr/local/bin/dclash")
	for _, want := range []string{
		"ExecStart=/usr/local/bin/dclash daemon run",
		"ExecStopPost=/usr/local/bin/dclash daemon cleanup-net",
		"Restart=on-failure",
		"After=network-online.target",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("systemd unit missing %q:\n%s", want, unit)
		}
	}
}

func TestInstallStandbyAndIdempotentReinstall(t *testing.T) {
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("groupadd", "/sbin/groupadd")
	fake.AllowLookPath("useradd", "/sbin/useradd")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fake.AllowLookPath("restorecon", "/sbin/restorecon")

	mgr := NewManager(paths, fake)
	if err := mgr.Install(context.Background(), InstallOptions{BinaryPath: "/usr/local/bin/dclash"}); err != nil {
		t.Fatalf("Install failed: %v", err)
	}

	if !fake.Saw("groupadd", "-f", "dclash-ops") {
		t.Fatalf("missing groupadd dclash-ops: %v", fake.Calls())
	}
	if !fake.SawPrefix("useradd", "-r", "-s", "/sbin/nologin") {
		t.Fatalf("missing useradd dclash: %v", fake.Calls())
	}
	if !fake.Saw("systemctl", "daemon-reload") || !fake.Saw("systemctl", "enable", "--now", "dclashd") {
		t.Fatalf("missing systemd enable calls: %v", fake.Calls())
	}

	for _, p := range []string{paths.ConfigFile, paths.OverrideFile, paths.SystemdUnit, paths.ProfileHelperFile} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected installed file %s: %v", p, err)
		}
	}

	// Customize config.yaml and re-run Install -> must NOT overwrite existing user config!
	customCfg := "# user custom\nschema_version: 1\nmode: global\n"
	if err := os.WriteFile(paths.ConfigFile, []byte(customCfg), 0o640); err != nil {
		t.Fatalf("write custom config: %v", err)
	}
	if err := mgr.Install(context.Background(), InstallOptions{BinaryPath: "/usr/local/bin/dclash"}); err != nil {
		t.Fatalf("re-Install failed: %v", err)
	}
	gotCfg, _ := os.ReadFile(paths.ConfigFile)
	if string(gotCfg) != customCfg {
		t.Fatalf("re-Install overwrote existing config.yaml: %q", string(gotCfg))
	}
}

func TestUninstallCleansAllIntegrations(t *testing.T) {
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fake.AllowLookPath("groupadd", "/sbin/groupadd")
	fake.AllowLookPath("useradd", "/sbin/useradd")

	mgr := NewManager(paths, fake)
	if err := mgr.Install(context.Background(), InstallOptions{BinaryPath: "/usr/local/bin/dclash"}); err != nil {
		t.Fatalf("Install: %v", err)
	}

	// Seed profile, yum marker, and docker drop-in.
	_ = os.MkdirAll(filepath.Dir(paths.ProfileProxyFile), 0o755)
	_ = os.WriteFile(paths.ProfileProxyFile, []byte("export http_proxy='http://127.0.0.1:7890'\n"), 0o644)
	_ = os.MkdirAll(filepath.Dir(paths.YumConfFile), 0o755)
	_ = os.WriteFile(paths.YumConfFile, []byte("[main]\nkeepcache=0\n"+shell.YumMarkerBegin+"\nproxy=http://127.0.0.1:7890\n"+shell.YumMarkerEnd+"\n"), 0o644)
	_ = os.MkdirAll(filepath.Dir(paths.DockerDropInFile), 0o755)
	_ = os.WriteFile(paths.DockerDropInFile, []byte("[Service]\nEnvironment=\"HTTP_PROXY=http://127.0.0.1:7890\"\n"), 0o644)

	fake.Reset()
	if err := mgr.Uninstall(context.Background(), UninstallOptions{Purge: false}); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if !fake.Saw("iptables", "-t", "nat", "-X", tproxy.ChainOut) {
		t.Fatalf("expected tproxy teardown during uninstall")
	}
	if !fake.Saw("systemctl", "disable", "--now", "dclashd") {
		t.Fatalf("expected systemctl disable --now dclashd")
	}
	for _, removed := range []string{paths.ProfileProxyFile, paths.DockerDropInFile, paths.SystemdUnit} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed on uninstall", removed)
		}
	}
	yumAfter, _ := os.ReadFile(paths.YumConfFile)
	if strings.Contains(string(yumAfter), shell.YumMarkerBegin) {
		t.Fatalf("yum marker not cleaned on uninstall:\n%s", string(yumAfter))
	}
	// Without --purge, config dir stays intact.
	if _, err := os.Stat(paths.ConfigFile); err != nil {
		t.Fatalf("expected config preserved without --purge")
	}

	// With --purge, /etc/dclash and /var/lib/dclash are removed.
	if err := mgr.Uninstall(context.Background(), UninstallOptions{Purge: true}); err != nil {
		t.Fatalf("Uninstall --purge failed: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(paths.ConfigFile)); !os.IsNotExist(err) {
		t.Fatalf("expected /etc/dclash purged")
	}
	if _, err := os.Stat(filepath.Dir(paths.StateFile)); !os.IsNotExist(err) {
		t.Fatalf("expected /var/lib/dclash purged")
	}
}

func TestOperatorGrantRevokeList(t *testing.T) {
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	_ = os.MkdirAll(filepath.Dir(paths.GroupFile), 0o755)
	_ = os.WriteFile(paths.GroupFile, []byte("root:x:0:\ndclash-ops:x:992:alice,bob\n"), 0o644)

	fake := execx.NewFakeRunner()
	fake.AllowLookPath("usermod", "/sbin/usermod")
	fake.AllowLookPath("gpasswd", "/usr/bin/gpasswd")
	mgr := NewManager(paths, fake)

	ops, err := mgr.ListOperators()
	if err != nil || len(ops) != 2 || ops[0] != "alice" || ops[1] != "bob" {
		t.Fatalf("ListOperators = %v, err=%v", ops, err)
	}
	if err := mgr.GrantOperator(context.Background(), "charlie"); err != nil {
		t.Fatalf("GrantOperator: %v", err)
	}
	if !fake.Saw("usermod", "-aG", "dclash-ops", "charlie") {
		t.Fatalf("missing usermod call: %v", fake.Calls())
	}
	if err := mgr.RevokeOperator(context.Background(), "bob"); err != nil {
		t.Fatalf("RevokeOperator: %v", err)
	}
	if !fake.Saw("gpasswd", "-d", "bob", "dclash-ops") {
		t.Fatalf("missing gpasswd call: %v", fake.Calls())
	}
	if err := mgr.GrantOperator(context.Background(), "bad;user"); err == nil {
		t.Fatalf("expected invalid username rejected")
	}
}

func TestInstallChecksUseraddFailure(t *testing.T) {
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("useradd", "/sbin/useradd")
	// Exit code 1 (not exit code 9 "already exists") must fail install rather than silently continuing!
	fake.StubPrefix(execx.FakeResponse{
		Result: execx.CmdResult{ExitCode: 1, Stderr: "cannot lock /etc/passwd"},
		Err:    os.ErrPermission,
	}, "useradd")

	mgr := NewManager(paths, fake)
	if err := mgr.Install(context.Background(), InstallOptions{}); err == nil {
		t.Fatalf("expected Install to fail when useradd fails with non-EEXIST exit code")
	}
}
