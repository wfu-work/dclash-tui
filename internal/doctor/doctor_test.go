package doctor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/mihomo"
	"dclash-tui/internal/sysproxy/docker"
	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/internal/sysproxy/shell"
	"dclash-tui/internal/sysproxy/tproxy"
	"dclash-tui/pkg/ipc"
)

func TestDoctorSystemAndIntegrationChecks(t *testing.T) {
	root := t.TempDir()
	paths := config.PathsWithRoot(root)

	// Loopback-only resolv.conf
	_ = os.MkdirAll(filepath.Dir(paths.ResolvConfFile), 0o755)
	_ = os.WriteFile(paths.ResolvConfFile, []byte("nameserver 127.0.0.1\n"), 0o644)

	// Conflicting external proxy= in yum.conf
	_ = os.MkdirAll(filepath.Dir(paths.YumConfFile), 0o755)
	_ = os.WriteFile(paths.YumConfFile, []byte("[main]\nproxy=http://old:3128\n"), 0o644)

	// Docker drop-in exists on disk while dockerd has empty Environment -> RestartRequired=true
	_ = os.MkdirAll(filepath.Dir(paths.DockerDropInFile), 0o755)
	_ = os.WriteFile(paths.DockerDropInFile, []byte("[Service]\nEnvironment=\"HTTP_PROXY=http://127.0.0.1:7890\"\n"), 0o644)

	// Only geoip present, geosite missing
	_ = os.MkdirAll(paths.MihomoDir, 0o755)
	_ = os.WriteFile(filepath.Join(paths.MihomoDir, "geoip.metadb"), []byte("geoip"), 0o644)

	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	fake.AllowLookPath("ip", "/sbin/ip")
	fake.AllowLookPath("docker", "/usr/bin/docker")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "3.10.0-1160.el7.x86_64\n"}}, "uname", "-r")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "active\n"}}, "systemctl", "is-active", "docker")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "Environment=\n"}}, "systemctl", "show", "-p", "Environment", "docker")
	fake.StubPrefix(execx.FakeResponse{Err: errors.New("missing jump")}, "iptables", "-t", "nat", "-C", "OUTPUT", "-p", "tcp", "-j", tproxy.ChainOut)

	cfg := config.DefaultConfig()
	cfg.TProxy.Enabled = true
	cfg.TProxy.Engine = config.EngineRedirect
	st := config.DefaultState()
	st.TProxyState = "active"

	r := New(Deps{
		Config:       cfg,
		State:        st,
		Paths:        paths,
		Runner:       fake,
		ShellMgr:     shell.NewManager(fake, shell.Options{ProfileProxyFile: paths.ProfileProxyFile, YumConfFile: paths.YumConfFile, BackupDir: paths.BackupsDir}),
		DockerMgr:    docker.NewManager(fake, docker.Options{DropInPath: paths.DockerDropInFile, DaemonJSONPath: paths.DockerDaemonJSON}),
		TProxyEng:    tproxy.NewEngine(fake, paths.SSHDConfigFile),
		KernelMgr:    mihomo.NewKernelManager(paths.KernelsDir, fake),
		GeoMgr:       mihomo.NewGeoDataManager(paths.MihomoDir),
		ResolvPath:   paths.ResolvConfFile,
		ProbeTargets: []ProbeTarget{}, // Skip real internet calls in unit test
	})

	rep := r.Run(context.Background())
	if rep.WarnCount == 0 && rep.FailCount == 0 {
		t.Fatalf("expected warnings/failures for loopback DNS, yum conflict, docker restart, missing geosite, drifted tproxy: %+v", rep)
	}

	findCheck := func(substr string) *ipc.DoctorCheck {
		for i := range rep.Checks {
			if strings.Contains(strings.ToLower(rep.Checks[i].Name), strings.ToLower(substr)) {
				return &rep.Checks[i]
			}
		}
		return nil
	}

	for _, want := range []struct {
		name   string
		status string
	}{
		{"resolv.conf", "WARN"},
		{"yum", "WARN"},
		{"docker", "WARN"},
		{"geodata", "WARN"},
		{"tproxy", "FAIL"},
	} {
		chk := findCheck(want.name)
		if chk == nil {
			t.Fatalf("missing doctor check matching %q in %+v", want.name, rep.Checks)
		}
		if chk.Status != want.status {
			t.Fatalf("check %q status = %q, want %q (detail=%q)", chk.Name, chk.Status, want.status, chk.Detail)
		}
		if strings.TrimSpace(chk.Remediation) == "" {
			t.Fatalf("check %q missing remediation hint", chk.Name)
		}
	}
}

func TestDoctorConnectivityProbes(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()

	// Local HTTP proxy forwarding to okSrv.
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	r := New(Deps{
		Config:       config.DefaultConfig(),
		State:        config.DefaultState(),
		Paths:        config.PathsWithRoot(t.TempDir()),
		Runner:       execx.NewFakeRunner(),
		ProxyURL:     proxySrv.URL,
		ProbeTimeout: 500 * time.Millisecond,
		ProbeTargets: []ProbeTarget{
			{Name: "github", URL: okSrv.URL, UseProxy: true},
			{Name: "docker_hub", URL: okSrv.URL, UseProxy: true},
			{Name: "direct_cn", URL: okSrv.URL, UseProxy: false},
			{Name: "unreachable", URL: "http://127.0.0.1:1", UseProxy: false},
		},
	})

	rep := r.Run(context.Background())
	byName := make(map[string]ipc.DoctorCheck)
	for _, c := range rep.Checks {
		if c.Category == "Connectivity" {
			byName[c.Name] = c
		}
	}
	for _, okName := range []string{"github", "docker_hub", "direct_cn"} {
		chk, ok := byName[okName]
		if !ok || chk.Status != "OK" {
			t.Fatalf("probe %s = %+v, want OK", okName, chk)
		}
	}
	if bad, ok := byName["unreachable"]; !ok || bad.Status == "OK" {
		t.Fatalf("unreachable probe = %+v, want WARN/FAIL", bad)
	}
}

func TestDoctorStandbyControllerIsWarnNotFail(t *testing.T) {
	paths := config.PathsWithRoot(t.TempDir())
	fake := execx.NewFakeRunner()
	r := New(Deps{
		Config:       config.DefaultConfig(),
		State:        config.DefaultState(),
		Paths:        paths,
		Runner:       fake,
		KernelMgr:    mihomo.NewKernelManager(paths.KernelsDir, fake),
		MihomoAPI:    mihomo.NewAPIClient("http://127.0.0.1:1", "sec"),
		ProbeTargets: []ProbeTarget{},
	})
	rep := r.Run(context.Background())
	for _, c := range rep.Checks {
		if strings.Contains(c.Name, "Controller") && c.Status == "FAIL" {
			t.Fatalf("Controller API in STANDBY should report WARN, not FAIL: %+v", c)
		}
	}
}
