package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dclash-tui/internal/sysproxy/execx"
)

func TestDockerApplyWritesDropInAndReloadsWithoutRestart(t *testing.T) {
	dir := t.TempDir()
	dropIn := filepath.Join(dir, "etc/systemd/system/docker.service.d/dclash-proxy.conf")
	daemonJSON := filepath.Join(dir, "etc/docker/daemon.json")

	fake := execx.NewFakeRunner()
	fake.AllowLookPath("docker", "/usr/bin/docker")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "active\n"}}, "systemctl", "is-active", "docker")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "Environment=\n"}}, "systemctl", "show", "-p", "Environment", "docker")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "abc\ndef\n"}}, "docker", "ps", "-q")

	mgr := NewManager(fake, Options{DropInPath: dropIn, DaemonJSONPath: daemonJSON})
	st, err := mgr.Apply(context.Background(), true, 7890, []string{"localhost", "127.0.0.1", "harbor.internal.com"})
	if err != nil {
		t.Fatalf("Apply enable failed: %v", err)
	}

	raw, err := os.ReadFile(dropIn)
	if err != nil {
		t.Fatalf("read drop-in: %v", err)
	}
	content := string(raw)
	for _, want := range []string{
		"[Service]",
		`Environment="HTTP_PROXY=http://127.0.0.1:7890"`,
		`Environment="HTTPS_PROXY=http://127.0.0.1:7890"`,
		`Environment="NO_PROXY=localhost,127.0.0.1,harbor.internal.com"`,
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("drop-in missing %q:\n%s", want, content)
		}
	}

	if !fake.Saw("systemctl", "daemon-reload") {
		t.Fatalf("expected systemctl daemon-reload, calls=%v", fake.Calls())
	}
	if fake.Saw("systemctl", "restart", "docker") {
		t.Fatalf("Apply must NOT restart docker automatically!")
	}
	if !st.RestartRequired {
		t.Fatalf("expected RestartRequired=true when daemon env has not reloaded yet, got %+v", st)
	}
	if !st.DropInExists || !st.Enabled || st.RunningContainers != 2 {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestDockerInspectContainersAndLiveRestore(t *testing.T) {
	dir := t.TempDir()
	dropIn := filepath.Join(dir, "dclash-proxy.conf")
	daemonJSON := filepath.Join(dir, "daemon.json")

	if err := os.WriteFile(daemonJSON, []byte(`{"live-restore": true, "log-level": "warn"}`), 0o644); err != nil {
		t.Fatalf("write daemon.json: %v", err)
	}

	fake := execx.NewFakeRunner()
	fake.AllowLookPath("docker", "/usr/bin/docker")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "active\n"}}, "systemctl", "is-active", "docker")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "c1\nc2\nc3\n"}}, "docker", "ps", "-q")

	mgr := NewManager(fake, Options{DropInPath: dropIn, DaemonJSONPath: daemonJSON})
	st, err := mgr.Inspect(context.Background())
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if st.RunningContainers != 3 || !st.LiveRestore || !st.Installed || !st.ServiceActive {
		t.Fatalf("unexpected inspect status: %+v", st)
	}

	// Malformed JSON should return LiveRestore=false without erroring.
	if err := os.WriteFile(daemonJSON, []byte(`{invalid json`), 0o644); err != nil {
		t.Fatalf("write invalid daemon.json: %v", err)
	}
	st2, err := mgr.Inspect(context.Background())
	if err != nil {
		t.Fatalf("Inspect malformed daemon.json failed: %v", err)
	}
	if st2.LiveRestore {
		t.Fatalf("expected LiveRestore=false for malformed daemon.json")
	}
}

func TestDockerRestartVerifiesLoadedEnvironment(t *testing.T) {
	dir := t.TempDir()
	dropIn := filepath.Join(dir, "dclash-proxy.conf")
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("docker", "/usr/bin/docker")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "active\n"}}, "systemctl", "is-active", "docker")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{
		Stdout: "Environment=HTTP_PROXY=http://127.0.0.1:7890 HTTPS_PROXY=http://127.0.0.1:7890 NO_PROXY=localhost,127.0.0.1\n",
	}}, "systemctl", "show", "-p", "Environment", "docker")

	mgr := NewManager(fake, Options{DropInPath: dropIn, DaemonJSONPath: filepath.Join(dir, "daemon.json")})
	if _, err := mgr.Apply(context.Background(), true, 7890, []string{"localhost", "127.0.0.1"}); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	st, err := mgr.Restart(context.Background())
	if err != nil {
		t.Fatalf("Restart failed: %v", err)
	}
	if !fake.Saw("systemctl", "restart", "docker") {
		t.Fatalf("expected systemctl restart docker, calls=%v", fake.Calls())
	}
	if st.RestartRequired || !st.EffectiveInDaemon {
		t.Fatalf("expected RestartRequired=false and EffectiveInDaemon=true after restart, got %+v", st)
	}
}

func TestDockerDisableRemovesDropInAndNotInstalledGraceful(t *testing.T) {
	dir := t.TempDir()
	dropIn := filepath.Join(dir, "dclash-proxy.conf")

	// When docker is not installed.
	fakeNone := execx.NewFakeRunner()
	fakeNone.StubPrefix(execx.FakeResponse{Err: errors.New("not found")}, "systemctl", "cat", "docker.service")
	mgrNone := NewManager(fakeNone, Options{DropInPath: dropIn, DaemonJSONPath: filepath.Join(dir, "daemon.json")})
	stNone, err := mgrNone.Inspect(context.Background())
	if err != nil {
		t.Fatalf("Inspect when docker absent failed: %v", err)
	}
	if stNone.Installed {
		t.Fatalf("expected Installed=false, got %+v", stNone)
	}

	// Enable then disable removes only drop-in + daemon-reload.
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("docker", "/usr/bin/docker")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "active\n"}}, "systemctl", "is-active", "docker")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "Environment=HTTP_PROXY=http://127.0.0.1:7890\n"}}, "systemctl", "show", "-p", "Environment", "docker")

	mgr := NewManager(fake, Options{DropInPath: dropIn, DaemonJSONPath: filepath.Join(dir, "daemon.json")})
	if _, err := mgr.Apply(context.Background(), true, 7890, []string{"localhost"}); err != nil {
		t.Fatalf("Apply enable failed: %v", err)
	}
	fake.Reset()
	fake.AllowLookPath("docker", "/usr/bin/docker")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	st, err := mgr.Apply(context.Background(), false, 7890, nil)
	if err != nil {
		t.Fatalf("Apply disable failed: %v", err)
	}
	if _, err := os.Stat(dropIn); !os.IsNotExist(err) {
		t.Fatalf("expected drop-in removed, err=%v", err)
	}
	if !fake.Saw("systemctl", "daemon-reload") {
		t.Fatalf("expected daemon-reload on disable")
	}
	if !st.RestartRequired {
		t.Fatalf("expected RestartRequired=true while dockerd still has old HTTP_PROXY loaded")
	}
}
